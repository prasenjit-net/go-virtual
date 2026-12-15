package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

// ManifestVersion is the current archive format version. Version 2 holds a
// data folder in the file backend's layout; version 1 archives (one file per
// spec, response and script, without validations, mappings or AI scenarios)
// are not read.
const ManifestVersion = "2"

const manifestFile = "manifest.json"

// Counts summarises the number of items of each type in an archive.
type Counts struct {
	Specs        int `json:"specs"`
	Responses    int `json:"responses"`
	Scripts      int `json:"scripts"`
	Tags         int `json:"tags"`
	StoreEntries int `json:"storeEntries"`
	Collections  int `json:"collections"`
	// StateInstances counts the instances of global state machines.
	StateInstances int `json:"stateInstances,omitempty"`
	// Records counts the catalog records of every kind.
	Records map[models.Kind]int `json:"records,omitempty"`
}

// Manifest is written as manifest.json inside every archive ZIP.
// It does NOT include a checksum for itself.
type Manifest struct {
	ID         string            `json:"id"`
	Version    string            `json:"version"`
	AppVersion string            `json:"appVersion"`
	Label      string            `json:"label"`
	ExportedAt time.Time         `json:"exportedAt"`
	Counts     Counts            `json:"counts"`
	Checksums  map[string]string `json:"checksums"` // relative path → "sha256:<hex>"
}

// sha256Hex computes the SHA-256 hex digest of data.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ParseManifest decodes the manifest from JSON bytes.
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("archive: parse manifest: %w", err)
	}
	return &m, nil
}
