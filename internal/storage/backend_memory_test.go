package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/storage/storagetest"
)

func TestMemoryBackendConformance(t *testing.T) {
	storagetest.RunBackend(t, func(t *testing.T) (storage.Backend, func() storage.Backend) {
		b := storage.NewMemoryBackend()
		t.Cleanup(func() { _ = b.Close() })
		return b, nil
	})
}

func TestMemoryBackendWatchUnsupported(t *testing.T) {
	b := storage.NewMemoryBackend()
	if err := b.Watch(context.Background(), func(storage.Change) {}); !errors.Is(err, storage.ErrWatchUnsupported) {
		t.Fatalf("Watch error = %v, want ErrWatchUnsupported", err)
	}
}
