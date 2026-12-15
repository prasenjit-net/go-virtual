package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/spf13/viper"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	gvstore "github.com/prasenjit/go-virtual/internal/store"
)

// stateSweepInterval is how often expired session instances are removed.
const stateSweepInterval = time.Minute

// newStateService opens the state machine instance store that matches the
// config storage: memory, the data folder, or MongoDB. A store that fails to
// open falls back to memory, as the collection store does. The returned
// function closes the store.
func newStateService(storageType string, storagePath string, mongoCfg config.MongoConfig,
	sessionTTL time.Duration, log *slog.Logger) (*statemachine.Service, func()) {
	var backend gvstore.StateBackend
	closeFn := func() {}
	switch storageType {
	case config.StorageTypeMongo:
		mb, closer, err := newMongoStateBackend(mongoCfg)
		if err != nil {
			log.Warn("Failed to open the MongoDB state machine store; instances are kept in memory",
				"event", "state_backend_init_failed", "error", err)
			backend = gvstore.NewMemoryStateBackend()
		} else {
			backend, closeFn = mb, closer
		}
	case config.StorageTypeFile:
		fb, err := gvstore.NewFileStateBackend(storagePath)
		if err != nil {
			log.Warn("Failed to open the file state machine store; instances are kept in memory",
				"event", "state_backend_init_failed", "path", storagePath, "error", err)
			backend = gvstore.NewMemoryStateBackend()
		} else {
			backend = fb
		}
	default:
		backend = gvstore.NewMemoryStateBackend()
	}
	svc := statemachine.NewService(backend, statemachine.ServiceOptions{
		SessionTTL:   sessionTTL,
		MaxInstances: viper.GetInt("stateMachines.maxInstancesPerScope"),
	})
	return svc, closeFn
}

// startStateMaintenance removes expired session instances every minute, and
// the instances of machines deleted here or by another server instance,
// until ctx ends. It returns a function that stops following the catalog.
func startStateMaintenance(ctx context.Context, cat *catalog.Catalog, svc *statemachine.Service, log *slog.Logger) func() {
	go func() {
		t := time.NewTicker(stateSweepInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if n, err := svc.Sweep(); err != nil {
					log.Warn("Removing expired state machine instances failed", "event", "state_sweep_failed", "error", err)
				} else if n > 0 {
					log.Debug("Removed expired state machine instances", "event", "state_sweep_done", "count", n)
				}
			}
		}
	}()
	return cat.OnChange(func(cs catalog.ChangeSet) {
		if !cs.Touches(models.KindStateMachine) {
			return
		}
		view := cat.View()
		for _, ref := range cs.Refs {
			if ref.Kind != models.KindStateMachine {
				continue
			}
			if _, ok := view.StateMachine(ref.ID); ok {
				continue
			}
			if err := svc.MachineDeleted(ref.ID); err != nil {
				log.Warn("Removing a deleted state machine's instances failed",
					"event", "state_machine_cleanup_failed", "machine_id", ref.ID, "error", err)
			}
		}
	})
}
