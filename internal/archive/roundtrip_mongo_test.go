//go:build !unit

package archive_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// openTestMongo opens a MongoDB backend on a fresh database, dropped when the
// test ends. It skips the test unless MONGO_URI is set.
func openTestMongo(t *testing.T) storage.Backend {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI not set")
	}
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	cfg := config.MongoConfig{
		URI:                   uri,
		Database:              "gvtest_" + hex.EncodeToString(buf),
		CollectionPrefix:      "gv_",
		ConnectTimeoutSeconds: 5,
		StartupRetrySeconds:   -1,
		Sync:                  config.MongoSyncConfig{Mode: config.MongoSyncModePolling, PollIntervalSeconds: 1},
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Database(cfg.Database).Drop(context.Background())
		_ = client.Disconnect(context.Background())
	})
	b, err := storage.OpenMongoBackend(context.Background(), cfg)
	if err != nil {
		t.Fatalf("OpenMongoBackend: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func TestRoundTripEveryKind_Mongo(t *testing.T) {
	roundTrip(t, openTestMongo(t), openTestMongo(t))
}
