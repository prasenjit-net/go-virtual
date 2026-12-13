//go:build !unit

package storage_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/storage/storagetest"
)

// These tests need a MongoDB server: set MONGO_URI to run them. Each test
// uses a database of its own and drops it afterwards. Tests that need change
// streams skip themselves on a standalone server.

func mongoURI(t *testing.T) string {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI not set")
	}
	return uri
}

// testDB returns a config for a fresh database and a client for inspecting it.
func testDB(t *testing.T, mode config.MongoSyncMode) (config.MongoConfig, *mongo.Database) {
	t.Helper()
	uri := mongoURI(t)
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	cfg := config.MongoConfig{
		URI:                   uri,
		Database:              "gvtest_" + hex.EncodeToString(buf),
		CollectionPrefix:      "gv_",
		ConnectTimeoutSeconds: 5,
		StartupRetrySeconds:   -1,
		Sync:                  config.MongoSyncConfig{Mode: mode, PollIntervalSeconds: 1},
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	db := client.Database(cfg.Database)
	t.Cleanup(func() {
		_ = db.Drop(context.Background())
		_ = client.Disconnect(context.Background())
	})
	return cfg, db
}

func openMongo(t *testing.T, cfg config.MongoConfig) *storage.MongoBackend {
	t.Helper()
	b, err := storage.OpenMongoBackend(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OpenMongoBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func isReplicaSet(t *testing.T, db *mongo.Database) bool {
	var hello struct {
		SetName string `bson:"setName"`
	}
	if err := db.RunCommand(context.Background(), bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		t.Fatal(err)
	}
	return hello.SetName != ""
}

func TestMongoBackendConformance(t *testing.T) {
	mongoURI(t)
	storagetest.RunBackend(t, func(t *testing.T) (storage.Backend, func() storage.Backend) {
		cfg, _ := testDB(t, config.MongoSyncModeOff)
		return openMongo(t, cfg), func() storage.Backend { return openMongo(t, cfg) }
	})
}

func TestMongoBackendCapabilities(t *testing.T) {
	cfg, db := testDB(t, config.MongoSyncModeOff)
	b := openMongo(t, cfg)
	caps := b.Capabilities()
	if !caps.Persistent || caps.ReadOnly {
		t.Errorf("capabilities %+v", caps)
	}
	if caps.AtomicCommit != isReplicaSet(t, db) {
		t.Errorf("AtomicCommit = %v on a server whose replica-set status is %v", caps.AtomicCommit, !caps.AtomicCommit)
	}
}

func TestMongoBackendDocumentShape(t *testing.T) {
	cfg, db := testDB(t, config.MongoSyncModeOff)
	b := openMongo(t, cfg)
	plain := jsonRec(models.KindSpec, "s1", 1, map[string]any{"name": "Pets", "n": 3})
	odd := storage.Record{Kind: models.KindResponse, ID: "r1", Rev: 1, Data: []byte(`{"id":"r1","v":1.0,"$x":"y"}`)}
	if err := b.Commit(bg, []storage.Mutation{storage.PutMutation(plain, 0), storage.PutMutation(odd, 0)}); err != nil {
		t.Fatal(err)
	}
	col := db.Collection("gv_" + storage.MongoConfigCollection)

	var meta bson.M
	if err := col.FindOne(bg, bson.D{{Key: "_id", Value: "meta"}}).Decode(&meta); err != nil {
		t.Fatalf("meta: %v", err)
	}
	if meta["kind"] != "_meta" || meta["schemaVersion"] != int32(storage.MongoSchemaVersion) {
		t.Errorf("meta = %v", meta)
	}

	var doc bson.Raw
	if err := col.FindOne(bg, bson.D{{Key: "_id", Value: "spec/s1"}}).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc.Lookup("kind").StringValue() != "spec" || doc.Lookup("rev").Int64() != 1 {
		t.Errorf("spec doc = %s", doc)
	}
	if doc.Lookup("data").Type != bson.TypeEmbeddedDocument || doc.Lookup("data", "name").StringValue() != "Pets" {
		t.Errorf("spec data not stored as a document: %s", doc)
	}
	if err := col.FindOne(bg, bson.D{{Key: "_id", Value: "response/r1"}}).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc.Lookup("data").Type != bson.TypeString {
		t.Errorf("odd data not stored as text: %s", doc)
	}

	recs, err := b.Load(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || string(recs[1].Data) != string(odd.Data) {
		t.Errorf("load = %v", recs)
	}
}

func TestMongoBackendRefusesOldLayout(t *testing.T) {
	cfg, db := testDB(t, config.MongoSyncModeOff)
	if _, err := db.Collection("gv_specs").InsertOne(bg, bson.D{{Key: "_id", Value: "x"}, {Key: "data", Value: "{}"}}); err != nil {
		t.Fatal(err)
	}
	_, err := storage.OpenMongoBackend(bg, cfg)
	if !errors.Is(err, storage.ErrOldLayout) || !strings.Contains(err.Error(), "gv_specs") {
		t.Fatalf("err = %v, want ErrOldLayout naming gv_specs", err)
	}

	// A different prefix is a different layout and is not affected.
	cfg.CollectionPrefix = "other_"
	openMongo(t, cfg)
}

func TestMongoBackendRefusesUnknownLayouts(t *testing.T) {
	t.Run("no meta", func(t *testing.T) {
		cfg, db := testDB(t, config.MongoSyncModeOff)
		if _, err := db.Collection("gv_config").InsertOne(bg, bson.D{{Key: "_id", Value: "spec/x"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := storage.OpenMongoBackend(bg, cfg); err == nil || !strings.Contains(err.Error(), "no meta document") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("newer schema", func(t *testing.T) {
		cfg, db := testDB(t, config.MongoSyncModeOff)
		if _, err := db.Collection("gv_config").InsertOne(bg, bson.D{{Key: "_id", Value: "meta"}, {Key: "kind", Value: "_meta"}, {Key: "schemaVersion", Value: 99}}); err != nil {
			t.Fatal(err)
		}
		if _, err := storage.OpenMongoBackend(bg, cfg); err == nil || !strings.Contains(err.Error(), "schema version 99") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMongoBackendUnreadableDocuments(t *testing.T) {
	cfg, db := testDB(t, config.MongoSyncModeOff)
	b := openMongo(t, cfg)
	col := db.Collection("gv_config")
	_, err := col.InsertMany(bg, []any{
		bson.D{{Key: "_id", Value: "operation/x"}, {Key: "kind", Value: "operation"}, {Key: "rev", Value: int64(1)}, {Key: "data", Value: "{}"}},
		bson.D{{Key: "_id", Value: "spec/y"}, {Key: "kind", Value: "spec"}, {Key: "rev", Value: int64(1)}, {Key: "data", Value: int32(5)}},
		bson.D{{Key: "_id", Value: "spec/z"}, {Key: "kind", Value: "tag"}, {Key: "rev", Value: int64(1)}, {Key: "data", Value: "{}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.Load(bg)
	if err == nil {
		t.Fatal("Load succeeded")
	}
	for _, want := range []string{"3 unreadable", "operation/x", "spec/y", "spec/z"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestMongoBackendConcurrentWriters(t *testing.T) {
	cfg, _ := testDB(t, config.MongoSyncModeOff)
	a, b := openMongo(t, cfg), openMongo(t, cfg)
	if err := a.Commit(bg, []storage.Mutation{storage.PutMutation(jsonRec(models.KindTag, "t", 1, map[string]any{}), 0)}); err != nil {
		t.Fatal(err)
	}
	// Both instances read rev 1 and try to write rev 2: exactly one wins.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, be := range []*storage.MongoBackend{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := jsonRec(models.KindTag, "t", 2, map[string]any{"by": i})
			errs[i] = be.Commit(bg, []storage.Mutation{
				storage.PutMutation(r, 1),
				storage.PutMutation(jsonRec(models.KindScript, "s"+string(rune('a'+i)), 1, map[string]any{}), 0),
			})
		}()
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, storage.ErrConflict):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d commits won: %v", wins, errs)
	}
	recs, err := a.Load(bg)
	if err != nil {
		t.Fatal(err)
	}
	if a.Capabilities().AtomicCommit && len(recs) != 2 {
		t.Errorf("the losing commit left records behind: %v", recs)
	}
}

// watcher runs Watch in the background and collects what it reports.
type watcher struct {
	mu      sync.Mutex
	changes []storage.Change
	done    chan error
	cancel  context.CancelFunc
}

func startWatch(t *testing.T, b *storage.MongoBackend) *watcher {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &watcher{done: make(chan error, 1), cancel: cancel}
	go func() {
		w.done <- b.Watch(ctx, func(ch storage.Change) {
			w.mu.Lock()
			w.changes = append(w.changes, ch)
			w.mu.Unlock()
		})
	}()
	t.Cleanup(func() { w.stop(t) })
	return w
}

func (w *watcher) stop(t *testing.T) {
	w.cancel()
	select {
	case err := <-w.done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Watch returned %v", err)
		}
		w.done <- nil
	case <-time.After(10 * time.Second):
		t.Error("Watch did not return after cancel")
	}
}

// seen returns "put kind/id@rev" and "delete kind/id" entries in order.
func (w *watcher) seen() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, ch := range w.changes {
		for _, p := range ch.Put {
			out = append(out, "put "+p.Ref().String()+"@"+strconv.FormatInt(p.Rev, 10))
		}
		for _, d := range ch.Delete {
			out = append(out, "delete "+d.String())
		}
	}
	return out
}

func (w *watcher) waitFor(t *testing.T, want ...string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Join(w.seen(), ", ") == strings.Join(want, ", ") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("watch saw [%s], want [%s]", strings.Join(w.seen(), ", "), strings.Join(want, ", "))
}

func testWatch(t *testing.T, mode config.MongoSyncMode) {
	cfg, db := testDB(t, mode)
	if mode == config.MongoSyncModeChangeStream && !isReplicaSet(t, db) {
		t.Skip("change streams need a replica set")
	}
	a, other := openMongo(t, cfg), openMongo(t, cfg)
	if _, err := a.Load(bg); err != nil {
		t.Fatal(err)
	}

	// Committed after Load but before Watch starts: must not be lost.
	tag := jsonRec(models.KindTag, "early", 1, map[string]any{})
	if err := other.Commit(bg, []storage.Mutation{storage.PutMutation(tag, 0)}); err != nil {
		t.Fatal(err)
	}
	w := startWatch(t, a)
	w.waitFor(t, "put tag/early@1")

	// This process's own commits are not reported back.
	if err := a.Commit(bg, []storage.Mutation{storage.PutMutation(jsonRec(models.KindTag, "mine", 1, map[string]any{}), 0)}); err != nil {
		t.Fatal(err)
	}

	spec := jsonRec(models.KindSpec, "s", 1, map[string]any{"name": "x"})
	if err := other.Commit(bg, []storage.Mutation{storage.PutMutation(spec, 0)}); err != nil {
		t.Fatal(err)
	}
	spec2 := jsonRec(models.KindSpec, "s", 2, map[string]any{"name": "y"})
	if err := other.Commit(bg, []storage.Mutation{storage.PutMutation(spec2, 1)}); err != nil {
		t.Fatal(err)
	}
	if err := other.Commit(bg, []storage.Mutation{storage.DeleteMutation(tag.Ref(), 1)}); err != nil {
		t.Fatal(err)
	}

	want := []string{"put tag/early@1"}
	if mode == config.MongoSyncModePolling {
		// Polling sees the latest state of each record, not every step.
		w.waitFor(t, append(want, "put spec/s@2", "delete tag/early")...)
		return
	}
	w.waitFor(t, append(want, "put spec/s@1", "put spec/s@2", "delete tag/early")...)
}

func TestMongoBackendWatchPolling(t *testing.T)      { testWatch(t, config.MongoSyncModePolling) }
func TestMongoBackendWatchChangeStream(t *testing.T) { testWatch(t, config.MongoSyncModeChangeStream) }

func TestMongoBackendWatchAuto(t *testing.T) {
	cfg, _ := testDB(t, config.MongoSyncModeAuto)
	a, other := openMongo(t, cfg), openMongo(t, cfg)
	if _, err := a.Load(bg); err != nil {
		t.Fatal(err)
	}
	w := startWatch(t, a)
	time.Sleep(300 * time.Millisecond)
	if err := other.Commit(bg, []storage.Mutation{storage.PutMutation(jsonRec(models.KindTag, "t", 1, map[string]any{}), 0)}); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, "put tag/t@1")
}

func TestMongoBackendWatchOff(t *testing.T) {
	cfg, _ := testDB(t, config.MongoSyncModeOff)
	b := openMongo(t, cfg)
	if err := b.Watch(bg, func(storage.Change) {}); !errors.Is(err, storage.ErrWatchUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

func TestMongoBackendWatchStopsOnClose(t *testing.T) {
	cfg, _ := testDB(t, config.MongoSyncModeAuto)
	b, err := storage.OpenMongoBackend(bg, cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Watch(bg, func(storage.Change) {}) }()
	time.Sleep(300 * time.Millisecond)
	_ = b.Close()
	select {
	case err := <-done:
		if !errors.Is(err, storage.ErrClosed) {
			t.Errorf("Watch returned %v, want ErrClosed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not return after Close")
	}
}

func TestMongoBackendEnsureIndexes(t *testing.T) {
	cfg, db := testDB(t, config.MongoSyncModeOff)
	b := openMongo(t, cfg)
	if err := b.EnsureIndexes(bg); err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureIndexes(bg); err != nil {
		t.Fatalf("second run: %v", err)
	}
	specs, err := db.Collection("gv_config").Indexes().ListSpecifications(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 2 {
		t.Errorf("indexes = %v", specs)
	}
}
