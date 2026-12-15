//go:build !unit

package store_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/store/statetest"
)

// TestMongoStateBackend needs a MongoDB server: set MONGO_URI to run it.
// Each subtest uses a database of its own and drops it afterwards.
func TestMongoStateBackend(t *testing.T) {
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI not set")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })

	statetest.Run(t, func(t *testing.T) store.StateBackend {
		buf := make([]byte, 6)
		_, _ = rand.Read(buf)
		db := client.Database("gvtest_" + hex.EncodeToString(buf))
		t.Cleanup(func() { _ = db.Drop(context.Background()) })
		b := store.NewMongoStateBackend(db, "gv_")
		if err := b.EnsureIndexes(context.Background()); err != nil {
			t.Fatal(err)
		}
		return b
	})
}
