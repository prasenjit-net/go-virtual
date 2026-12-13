package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Setup restores the default scenarios that are missing and leaves the rest,
// including ones whose name differs only in case, as they are.
func TestSeedDefaultAIScenarios(t *testing.T) {
	ctx := context.Background()
	cat := catalogtest.NewCatalog(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	err := cat.Update(ctx, func(tx *catalog.Tx) error {
		for _, a := range tx.AIScenarios() {
			if err := tx.Delete(models.KindAIScenario, a.ID); err != nil {
				return err
			}
		}
		return tx.Insert(&models.AIScenario{ID: "mine", Name: "Success", Instructions: "keep me"})
	})
	if err != nil {
		t.Fatal(err)
	}

	seedDefaultAIScenarios(ctx, cat, log)
	seedDefaultAIScenarios(ctx, cat, log) // a second run adds nothing

	got := map[string]*models.AIScenario{}
	for _, a := range cat.View().AIScenarios() {
		got[a.Name] = a
	}
	if len(got) != 3 {
		t.Fatalf("scenarios = %v, want Success plus the two error defaults", got)
	}
	if mine := got["Success"]; mine == nil || mine.Instructions != "keep me" {
		t.Fatalf("the user's scenario changed: %+v", mine)
	}
	for _, name := range []string{models.DefaultAIScenarioClientError, models.DefaultAIScenarioServerError} {
		if got[name] == nil {
			t.Errorf("%s was not seeded", name)
		}
	}
}
