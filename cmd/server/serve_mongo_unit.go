//go:build unit

package main

import (
	"errors"

	"github.com/prasenjit/go-virtual/internal/config"
	gvstore "github.com/prasenjit/go-virtual/internal/store"
)

func newMongoGlobalStoreBackend(_ config.MongoConfig) (gvstore.GlobalStoreBackend, error) {
	return nil, errors.New("MongoDB global store not available in unit build")
}

func newMongoCollectionBackend(_ config.MongoConfig) (gvstore.CollectionBackend, error) {
	return nil, errors.New("MongoDB collection backend not available in unit build")
}

func newMongoStateBackend(_ config.MongoConfig) (gvstore.StateBackend, func(), error) {
	return nil, nil, errors.New("MongoDB state machine store not available in unit build")
}
