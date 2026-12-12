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

// runMongoSetup creates the config collection's index. Failure is not fatal:
// the server works without it.
func runMongoSetup(ctx context.Context, b *storage.MongoBackend, log *slog.Logger) {
	log.Info("Running MongoDB setup: ensuring indexes", "event", "mongo_setup_start")
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := b.EnsureIndexes(ctx); err != nil {
		log.Warn("MongoDB index setup failed; the server starts anyway",
			"event", "mongo_setup_failed", "error", err)
		return
	}
	log.Info("MongoDB indexes ready", "event", "mongo_setup_done")
}
