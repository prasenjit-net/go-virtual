//go:build !unit

package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/storage"
	gvstore "github.com/prasenjit/go-virtual/internal/store"
)

func newMongoGlobalStoreBackend(cfg config.MongoConfig) (gvstore.GlobalStoreBackend, error) {
	return gvstore.NewMongoGlobalStoreFromConfig(cfg)
}

func newMongoCollectionBackend(cfg config.MongoConfig) (gvstore.CollectionBackend, error) {
	return gvstore.NewMongoCollectionBackendFromConfig(cfg)
}

func newMongoStateBackend(cfg config.MongoConfig) (gvstore.StateBackend, func(), error) {
	b, err := gvstore.NewMongoStateBackendFromConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	return b, func() { _ = b.Close() }, nil
}

// runMongoSetup creates the indexes of the config collection and of the
// state machine instances. Failure is not fatal: the server works without
// them.
func runMongoSetup(ctx context.Context, b *storage.MongoBackend, cfg config.MongoConfig, log *slog.Logger) {
	log.Info("Running MongoDB setup: ensuring indexes", "event", "mongo_setup_start")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := b.EnsureIndexes(ctx); err != nil {
		log.Warn("MongoDB index setup failed; the server starts anyway",
			"event", "mongo_setup_failed", "error", err)
		return
	}
	if err := gvstore.EnsureStateIndexes(ctx, cfg); err != nil {
		log.Warn("MongoDB state machine index setup failed; the server starts anyway",
			"event", "mongo_setup_failed", "error", err)
		return
	}
	log.Info("MongoDB indexes ready", "event", "mongo_setup_done")
}
