//go:build !unit

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/prasenjit/go-virtual/internal/archive"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/logging"
	gvstore "github.com/prasenjit/go-virtual/internal/store"
)

// resolveStorageSettings reads the storage type, the absolute data folder
// path and the MongoDB settings from the configuration.
func resolveStorageSettings() (storageType, storagePath string, mongoCfg config.MongoConfig) {
	storageType = viper.GetString("storage.type")
	storagePath = viper.GetString("storage.path")

	// Resolve relative storage path to absolute
	if storagePath != "" && !filepath.IsAbs(storagePath) {
		cwd, err := os.Getwd()
		if err == nil {
			storagePath = filepath.Join(cwd, storagePath)
		}
	}

	// Explicitly bind env vars for camelCase viper keys. Viper's AutomaticEnv
	// only replaces "." with "_"; it does NOT split camelCase. Without explicit
	// BindEnv, GOVIRTUAL_STORAGE_MONGO_STARTUP_RETRY_SECONDS would not be
	// recognised (viper would look for GOVIRTUAL_STORAGE_MONGO_STARTUPRETRYCONDS).
	_ = viper.BindEnv("storage.allowInvalidOnLoad", "GOVIRTUAL_STORAGE_ALLOW_INVALID_ON_LOAD")
	_ = viper.BindEnv("storage.mongo.collectionPrefix", "GOVIRTUAL_STORAGE_MONGO_COLLECTION_PREFIX")
	_ = viper.BindEnv("storage.mongo.connectTimeoutSeconds", "GOVIRTUAL_STORAGE_MONGO_CONNECT_TIMEOUT_SECONDS")
	_ = viper.BindEnv("storage.mongo.startupRetrySeconds", "GOVIRTUAL_STORAGE_MONGO_STARTUP_RETRY_SECONDS")
	_ = viper.BindEnv("storage.mongo.sync.pollIntervalSeconds", "GOVIRTUAL_STORAGE_MONGO_SYNC_POLL_INTERVAL_SECONDS")
	_ = viper.BindEnv("storage.mongo.sync.mode", "GOVIRTUAL_STORAGE_MONGO_SYNC_MODE")

	storageMongoURI := viper.GetString("storage.mongo.uri")
	storageMongoDatabase := viper.GetString("storage.mongo.database")
	storageMongoCollectionPrefix := viper.GetString("storage.mongo.collectionPrefix")
	storageMongoConnectTimeout := viper.GetInt("storage.mongo.connectTimeoutSeconds")
	storageMongoStartupRetry := viper.GetInt("storage.mongo.startupRetrySeconds")
	storageMongoSyncMode := config.MongoSyncMode(viper.GetString("storage.mongo.sync.mode"))
	storageMongoSyncPollInterval := viper.GetInt("storage.mongo.sync.pollIntervalSeconds")
	if storageMongoDatabase == "" {
		storageMongoDatabase = config.DefaultMongoDB
	}
	if storageMongoCollectionPrefix == "" {
		storageMongoCollectionPrefix = config.DefaultMongoCollectionPrefix
	}
	if storageMongoConnectTimeout <= 0 {
		storageMongoConnectTimeout = config.DefaultMongoConnectTimeoutSeconds
	}
	if storageMongoStartupRetry <= 0 {
		storageMongoStartupRetry = config.DefaultMongoStartupRetrySeconds
	}

	// Build a single reusable MongoConfig for this run (used by storage,
	// global store, and the sync watcher).
	mongoCfg = config.MongoConfig{
		URI:                   storageMongoURI,
		Database:              storageMongoDatabase,
		CollectionPrefix:      storageMongoCollectionPrefix,
		ConnectTimeoutSeconds: storageMongoConnectTimeout,
		StartupRetrySeconds:   storageMongoStartupRetry,
		Sync: config.MongoSyncConfig{
			Mode:                storageMongoSyncMode,
			PollIntervalSeconds: storageMongoSyncPollInterval,
		},
	}
	mongoCfg.Sync.Normalize()
	return storageType, storagePath, mongoCfg
}

var exportOut, exportLabel string

var exportCmd = &cobra.Command{
	Use:   "export",
	Short: "Write the configuration, global store and collections to an archive ZIP",
	Long: `Export writes everything go-virtual stores (specs, responses, scripts,
bindings, mappings, validation rules, tags, AI scenarios, the global store and
collections) to a ZIP in the archive format.

The ZIP is a data folder: restore it from the Archives page, or unzip it into
an empty storage.path (for example /app/data in the Docker image) to serve it,
for instance in headless mode. Export only reads the storage, so it can run
next to a server using the same data folder or database.`,
	RunE: runExport,
}

func init() {
	exportCmd.Flags().StringVarP(&exportOut, "out", "o", "go-virtual-export.zip", "Archive file to write")
	exportCmd.Flags().StringVar(&exportLabel, "label", "", "Label stored in the archive's manifest (default: export-<time>)")
	rootCmd.AddCommand(exportCmd)
}

func runExport(cmd *cobra.Command, _ []string) error {
	logger, _ := logging.Setup(config.LoggingConfig{
		Level:  viper.GetString("logging.level"),
		Format: viper.GetString("logging.format"),
	})
	log := logger.With("component", "export")
	ctx := context.Background()

	storageType, storagePath, mongoCfg := resolveStorageSettings()
	if storageType != config.StorageTypeFile && storageType != config.StorageTypeMongo {
		return fmt.Errorf("storage.type is %q: there is nothing stored to export", storageType)
	}

	cat, err := openCatalog(ctx, storageOptions{
		Type:         storageType,
		Path:         storagePath,
		Mongo:        mongoCfg,
		Headless:     true, // read only
		AllowInvalid: viper.GetBool("storage.allowInvalidOnLoad"),
	}, log)
	if err != nil {
		return err
	}
	defer cat.Close()

	var gs gvstore.GlobalStoreBackend
	var cb gvstore.CollectionBackend
	var sb gvstore.StateBackend
	if storageType == config.StorageTypeMongo {
		if gs, err = newMongoGlobalStoreBackend(mongoCfg); err != nil {
			return fmt.Errorf("open global store: %w", err)
		}
		if cb, err = newMongoCollectionBackend(mongoCfg); err != nil {
			return fmt.Errorf("open collections: %w", err)
		}
		mb, closeStates, err := newMongoStateBackend(mongoCfg)
		if err != nil {
			return fmt.Errorf("open state machine instances: %w", err)
		}
		defer closeStates()
		sb = mb
	} else {
		storeFile := filepath.Join(storagePath, "store.json")
		if _, statErr := os.Stat(storeFile); statErr == nil {
			if gs, err = gvstore.NewGlobalStore(storeFile); err != nil {
				return fmt.Errorf("read %s: %w", storeFile, err)
			}
		} else {
			// No global store yet: export an empty one. NewGlobalStore
			// creates its file, so point it at a temporary folder.
			tmp, err := os.MkdirTemp("", "go-virtual-export-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(tmp)
			if gs, err = gvstore.NewGlobalStore(filepath.Join(tmp, "store.json")); err != nil {
				return err
			}
		}
		if _, statErr := os.Stat(filepath.Join(storagePath, "collections")); statErr == nil {
			if cb, err = gvstore.NewFileCollectionBackend(storagePath); err != nil {
				return fmt.Errorf("open collections: %w", err)
			}
		}
		if _, statErr := os.Stat(filepath.Join(storagePath, "states")); statErr == nil {
			if sb, err = gvstore.NewFileStateBackend(storagePath); err != nil {
				return fmt.Errorf("open state machine instances: %w", err)
			}
		}
	}

	label := exportLabel
	if label == "" {
		label = "export-" + time.Now().UTC().Format("20060102-150405")
	}
	data, manifest, err := archive.Build(label, cat, archive.Data{Store: gs, Collections: cb, States: sb})
	if err != nil {
		return err
	}
	if err := os.WriteFile(exportOut, data, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", exportOut, err)
	}
	c := manifest.Counts
	fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s (%d bytes): %d specs, %d responses, %d scripts, %d tags, %d store entries, %d collections, %d state machine instances\n",
		exportOut, len(data), c.Specs, c.Responses, c.Scripts, c.Tags, c.StoreEntries, c.Collections, c.StateInstances)
	return nil
}
