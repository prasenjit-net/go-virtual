//go:build !unit

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/storage"
	gvstore "github.com/prasenjit/go-virtual/internal/store"
)

func initMongoIndexes(uri, database string) {
	fmt.Println()
	fmt.Print("Creating MongoDB indexes... ")
	cfg := config.MongoConfig{
		URI:                   uri,
		Database:              database,
		CollectionPrefix:      config.DefaultMongoCollectionPrefix,
		ConnectTimeoutSeconds: config.DefaultMongoConnectTimeoutSeconds,
		StartupRetrySeconds:   -1, // single attempt — init is interactive, not a retry loop
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ms, err := storage.OpenMongoBackend(ctx, cfg)
	if err != nil {
		fmt.Printf("warning: could not connect to MongoDB (%v)\n", err)
		fmt.Println("  Run `go-virtual init` again once MongoDB is reachable, or create indexes manually.")
		return
	}
	defer ms.Close()
	err = ms.EnsureIndexes(ctx)
	if err == nil {
		err = gvstore.EnsureStateIndexes(ctx, cfg)
	}
	if err != nil {
		fmt.Printf("warning: index creation failed (%v)\n", err)
		fmt.Println("  The server works without the indexes.")
		fmt.Println("  Grant createIndex privilege and re-run `go-virtual init` to create them.")
		return
	}
	fmt.Println("done.")
}
