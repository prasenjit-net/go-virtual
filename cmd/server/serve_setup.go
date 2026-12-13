package main

import (
	"context"
	"log/slog"
	"strings"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// seedDefaultAIScenarios creates the built-in AI scenarios (success,
// client_error, server_error) that are missing from the catalog, in one
// transaction. A scenario counts as present when one has its name, ignoring
// case; existing scenarios are left untouched so user edits are preserved.
func seedDefaultAIScenarios(ctx context.Context, cat *catalog.Catalog, log *slog.Logger) {
	existing := cat.View().AIScenarios()
	var missing []models.AIScenario
	for _, s := range models.DefaultAIScenarios() {
		present := false
		for _, e := range existing {
			if strings.EqualFold(e.Name, s.Name) {
				present = true
				break
			}
		}
		if !present {
			missing = append(missing, s)
		}
	}

	if len(missing) == 0 {
		log.Info("Setup: default AI scenarios already present",
			"event", "ai_scenario_seed_skipped")
		return
	}
	err := cat.Update(ctx, func(tx *catalog.Tx) error {
		for i := range missing {
			if err := tx.Insert(&missing[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		log.Warn("Setup: failed to create default AI scenarios",
			"event", "ai_scenario_seed_failed", "error", err)
		return
	}
	log.Info("Setup: seeded default AI scenarios",
		"event", "ai_scenario_seed_done", "created", len(missing))
}
