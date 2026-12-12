//go:build !unit

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// storageOptions describes how to open the config catalog.
type storageOptions struct {
	Type         string
	Path         string
	Mongo        config.MongoConfig
	Headless     bool // read-only: the data is served as it is, never written
	AllowInvalid bool // skip invalid stored records instead of refusing to start
	Setup        bool // run one-time MongoDB setup (indexes)
}

// openCatalog opens the backend for opts.Type and loads the catalog from it.
func openCatalog(ctx context.Context, opts storageOptions, log *slog.Logger) (*catalog.Catalog, error) {
	var backend storage.Backend
	switch opts.Type {
	case config.StorageTypeMongo:
		mb, err := storage.OpenMongoBackend(ctx, opts.Mongo)
		if err != nil {
			return nil, explainOpenError(fmt.Errorf("failed to initialize mongo storage: %w", err))
		}
		if opts.Setup {
			runMongoSetup(ctx, mb, log)
		}
		backend = mb
	case config.StorageTypeFile:
		fb, err := storage.OpenFileBackend(opts.Path, storage.FileOptions{ReadOnly: opts.Headless})
		if err != nil {
			return nil, explainOpenError(fmt.Errorf("failed to initialize file storage: %w", err))
		}
		backend = fb
	default:
		backend = storage.NewMemoryBackend()
	}

	cat, err := catalog.Open(ctx, backend, catalog.Options{ReadOnly: opts.Headless, AllowInvalid: opts.AllowInvalid})
	if err != nil {
		_ = backend.Close()
		var le *catalog.LoadError
		if errors.As(err, &le) {
			return nil, fmt.Errorf("%w\nFix or remove these records, or set storage.allowInvalidOnLoad: true to start without them", err)
		}
		return nil, err
	}
	for _, p := range cat.LoadProblems() {
		log.Warn("Skipped invalid stored record", "event", "storage_record_skipped", "record", p.Ref.String(), "error", p.Error)
	}
	caps := cat.Capabilities()
	log.Info("Config storage ready", "event", "storage_ready", "storage_type", opts.Type,
		"read_only", cat.ReadOnly(), "atomic_commit", caps.AtomicCommit, "persistent", caps.Persistent)
	return cat, nil
}

// explainOpenError adds what to do about errors an operator can fix.
func explainOpenError(err error) error {
	if errors.Is(err, storage.ErrOldLayout) {
		return fmt.Errorf("%w\nData stored by earlier versions is not migrated; start from an empty data folder or database", err)
	}
	return err
}

// syncRoutes reloads the engine's routes whenever specs or operation
// settings change, locally or on another instance, and applies changes made
// by other instances for as long as ctx lives.
func syncRoutes(ctx context.Context, cat *catalog.Catalog, engine *proxy.Engine, log *slog.Logger) {
	notify := make(chan struct{}, 1)
	cat.OnChange(func(cs catalog.ChangeSet) {
		if !cs.Touches(models.KindSpec, models.KindOperationSettings) {
			return
		}
		select {
		case notify <- struct{}{}:
		default:
		}
	})
	engine.StartRouteSync(ctx, notify)
	go func() {
		if err := cat.Run(ctx); err != nil && ctx.Err() == nil {
			log.Error("Cross-instance config sync stopped", "event", "config_sync_failed", "error", err)
		}
	}()
}
