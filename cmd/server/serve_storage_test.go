//go:build !unit

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
)

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestOpenCatalogFileThenHeadless(t *testing.T) {
	dir := t.TempDir()
	cat, err := openCatalog(context.Background(), storageOptions{Type: config.StorageTypeFile, Path: dir}, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	store := catalog.NewLegacyStore(cat)
	catalogtest.AddSpec(t, store, &models.Spec{ID: "s1", Name: "Pets", Enabled: true}, &models.Operation{Method: "GET", Path: "/pets"})
	if err := cat.Close(); err != nil {
		t.Fatal(err)
	}

	// Headless serves the same data and refuses writes.
	ro, err := openCatalog(context.Background(), storageOptions{Type: config.StorageTypeFile, Path: dir, Headless: true}, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if !ro.ReadOnly() {
		t.Fatal("headless catalog is writable")
	}
	if _, ok := ro.View().Spec("s1"); !ok {
		t.Fatal("headless catalog does not have the stored spec")
	}
	err = ro.Update(context.Background(), func(tx *catalog.Tx) error { return tx.Delete(models.KindSpec, "s1") })
	if !errors.Is(err, catalog.ErrReadOnly) {
		t.Fatalf("write in headless mode: err = %v, want ErrReadOnly", err)
	}
}

func TestOpenCatalogRefusesOldLayout(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "specs"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := openCatalog(context.Background(), storageOptions{Type: config.StorageTypeFile, Path: dir}, quietLog)
	if err == nil || !strings.Contains(err.Error(), "not migrated") {
		t.Fatalf("err = %v, want the old-layout explanation", err)
	}
}

func TestOpenCatalogMemory(t *testing.T) {
	cat, err := openCatalog(context.Background(), storageOptions{Type: config.StorageTypeMemory}, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	if cat.Capabilities().Persistent {
		t.Fatal("memory storage reports itself persistent")
	}
	if len(cat.View().AIScenarios()) == 0 {
		t.Fatal("default AI scenarios not seeded")
	}
}
