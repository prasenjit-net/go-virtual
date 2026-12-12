package storagetest_test

import (
	"testing"

	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/storage/storagetest"
)

// The suite runs against the memory backend here as well, so the suite's
// own code is checked (and counted) in its package.
func TestSuiteOnMemoryBackend(t *testing.T) {
	storagetest.RunBackend(t, func(t *testing.T) (storage.Backend, func() storage.Backend) {
		b := storage.NewMemoryBackend()
		t.Cleanup(func() { _ = b.Close() })
		return b, nil
	})
}
