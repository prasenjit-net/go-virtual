//go:build !unit

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/tracing"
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

// A spec written through the catalog is served on later requests without
// anyone calling ReloadRoutes.
func TestSyncRoutesServesCatalogWrites(t *testing.T) {
	cat, err := openCatalog(context.Background(), storageOptions{Type: config.StorageTypeMemory}, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	store := catalog.NewLegacyStore(cat)
	engine := proxy.NewEngine(store, stats.NewCollector(), tracing.NewService(10))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	syncRoutes(ctx, cat, engine, quietLog)

	opID := catalogtest.AddOp(t, store, "s1", "GET", "/synced")
	if err := store.CreateResponseConfig(&models.ResponseConfig{ID: "r1", OperationID: opID, Name: "ok", StatusCode: 200, Body: `{"synced":true}`, Enabled: true}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/synced", nil))
		if w.Code == http.StatusOK && strings.Contains(w.Body.String(), "synced") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the spec written through the catalog was never served")
}
