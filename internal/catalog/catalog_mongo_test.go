//go:build !unit

package catalog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// TestMongoInstancesStayInSync runs two catalogs, as two server instances
// would, on one MongoDB database. Set MONGO_URI to run it.
func TestMongoInstancesStayInSync(t *testing.T) {
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI not set")
	}
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	cfg := config.MongoConfig{
		URI: uri, Database: "gvtest_" + hex.EncodeToString(buf), CollectionPrefix: "gv_",
		ConnectTimeoutSeconds: 5, StartupRetrySeconds: -1,
		Sync: config.MongoSyncConfig{Mode: config.MongoSyncModeAuto, PollIntervalSeconds: 1},
	}
	t.Cleanup(func() {
		client, err := mongo.Connect(options.Client().ApplyURI(uri))
		if err == nil {
			_ = client.Database(cfg.Database).Drop(context.Background())
			_ = client.Disconnect(context.Background())
		}
	})

	// Both instances start at once on an empty database.
	cats := make([]*Catalog, 2)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range cats {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := storage.OpenMongoBackend(ctx, cfg)
			if err != nil {
				errs[i] = err
				return
			}
			t.Cleanup(func() { _ = b.Close() })
			cats[i], errs[i] = Open(ctx, b, Options{})
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
	}
	a, b := cats[0], cats[1]
	for _, c := range cats {
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- c.Run(runCtx) }()
		t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("Run: %v", err)
			}
		})
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	eventually("both instances to see the same seeded scenarios", func() bool {
		return len(a.View().AIScenarios()) == len(models.DefaultAIScenarios()) &&
			len(b.View().AIScenarios()) == len(models.DefaultAIScenarios())
	})

	addSpec(t, a, "pets")
	getPets := opID(t, a.View(), "pets", "GET", "/pets")
	update(t, a, func(tx *Tx) error {
		return tx.Insert(&models.ResponseConfig{ID: "r1", OperationID: getPets, Name: "ok", StatusCode: 200, Enabled: true})
	})
	eventually("b to see the spec, its operations and the response", func() bool {
		v := b.View()
		_, ok := v.Response("r1")
		return ok && len(v.Operations("pets")) == 3
	})

	// Both edit the spec from the same revision: the second writer conflicts.
	// View results are shared and read-only, so edit copies.
	va, _ := a.View().Spec("pets")
	vb, _ := b.View().Spec("pets")
	sa, sb := *va, *vb
	sa.Name, sb.Name = "from a", "from b"
	update(t, a, func(tx *Tx) error { return tx.Put(&sa) })
	err := b.Update(ctx, func(tx *Tx) error { return tx.Put(&sb) })
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("second writer: err = %v, want ErrConflict", err)
	}
	eventually("b to see a's edit", func() bool {
		s, _ := b.View().Spec("pets")
		return s.Name == "from a"
	})

	// A cascade on one instance removes everything on the other.
	update(t, b, func(tx *Tx) error { return tx.Delete(models.KindSpec, "pets") })
	eventually("a to see the cascade", func() bool {
		v := a.View()
		_, spec := v.Spec("pets")
		_, resp := v.Response("r1")
		return !spec && !resp && len(v.Operations("pets")) == 0
	})
}
