package archive

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/version"
)

// storeFileFormat mirrors the layout written to data/store.json.
type storeFileFormat struct {
	UpdatedAt time.Time      `json:"updatedAt"`
	Entries   map[string]any `json:"entries"`
}

// Data is the runtime data an archive carries besides the catalog. Store is
// required; Collections and States may be nil, and are then left out of
// archives and restores.
type Data struct {
	Store       store.GlobalStoreBackend
	Collections store.CollectionBackend
	States      store.StateBackend
}

// BuildZIP creates an archive of the catalog, the global store and the
// collections. cb may be nil (collections skipped). See Build.
func BuildZIP(label string, cat *catalog.Catalog, gs store.GlobalStoreBackend, cb store.CollectionBackend) ([]byte, *Manifest, error) {
	return Build(label, cat, Data{Store: gs, Collections: cb})
}

// Build creates an archive of the catalog and the runtime data. The ZIP
// holds a data folder in the file backend's layout:
//
//	meta.json, <kind>/<name>.json and side files   every catalog record
//	store.json                                    the global store
//	collections/<name>.json                       each collection's documents
//	states/<hash>/<hash>.json                     each global machine instance
//	manifest.json                                 counts and checksums
//
// so unzipping it gives a folder the file backend (and headless mode) can
// serve. Instances of session machines are not archived.
func Build(label string, cat *catalog.Catalog, d Data) ([]byte, *Manifest, error) {
	gs, cb := d.Store, d.Collections
	snap, err := cat.Snapshot()
	if err != nil {
		return nil, nil, fmt.Errorf("archive: snapshot: %w", err)
	}

	checksums := make(map[string]string)
	counts := Counts{Records: map[models.Kind]int{}}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// addFile writes a named entry to the ZIP and records its SHA-256 checksum.
	addFile := func(name string, data []byte) error {
		w, err := zw.Create(name)
		if err != nil {
			return fmt.Errorf("archive: create zip entry %s: %w", name, err)
		}
		if _, err := w.Write(data); err != nil {
			return fmt.Errorf("archive: write zip entry %s: %w", name, err)
		}
		checksums[name] = sha256Hex(data)
		return nil
	}

	// ── Catalog records, in the data folder layout ──────────────────────────
	meta := storage.MetaFile()
	if err := addFile(meta.Path, meta.Data); err != nil {
		return nil, nil, err
	}
	for _, rec := range snap.Records {
		files, err := storage.EncodeRecordFiles(rec)
		if err != nil {
			return nil, nil, fmt.Errorf("archive: %w", err)
		}
		for _, f := range files {
			if err := addFile(f.Path, f.Data); err != nil {
				return nil, nil, err
			}
		}
		counts.Records[rec.Kind]++
	}
	counts.Specs = counts.Records[models.KindSpec]
	counts.Responses = counts.Records[models.KindResponse]
	counts.Scripts = counts.Records[models.KindScript]
	counts.Tags = counts.Records[models.KindTag]

	// ── Global Store ────────────────────────────────────────────────────────
	entries := gs.Snapshot()
	storeData, err := json.MarshalIndent(&storeFileFormat{UpdatedAt: time.Now().UTC(), Entries: entries}, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("archive: marshal store: %w", err)
	}
	if err := addFile("store.json", storeData); err != nil {
		return nil, nil, err
	}
	counts.StoreEntries = len(entries)

	// ── Collections ─────────────────────────────────────────────────────────
	if cb != nil {
		names, err := cb.ListCollections()
		if err != nil {
			return nil, nil, fmt.Errorf("archive: list collections: %w", err)
		}
		for _, name := range names {
			docs, err := cb.GetAll(name)
			if err != nil {
				return nil, nil, fmt.Errorf("archive: read collection %s: %w", name, err)
			}
			if docs == nil {
				docs = []map[string]any{}
			}
			data, err := json.MarshalIndent(docs, "", "  ")
			if err != nil {
				return nil, nil, fmt.Errorf("archive: marshal collection %s: %w", name, err)
			}
			if err := addFile("collections/"+name+".json", data); err != nil {
				return nil, nil, err
			}
		}
		counts.Collections = len(names)
	}

	// ── State machine instances (global machines only) ──────────────────────
	if d.States != nil {
		n, err := addStates(cat.View(), d.States, addFile)
		if err != nil {
			return nil, nil, err
		}
		counts.StateInstances = n
	}

	// ── Manifest (written last; not included in its own checksums) ───────────
	manifest := &Manifest{
		ID:         shortID(),
		Version:    ManifestVersion,
		AppVersion: version.Get().Version,
		Label:      label,
		ExportedAt: time.Now().UTC(),
		Counts:     counts,
		Checksums:  checksums,
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("archive: marshal manifest: %w", err)
	}
	mw, err := zw.Create(manifestFile)
	if err != nil {
		return nil, nil, fmt.Errorf("archive: create manifest entry: %w", err)
	}
	if _, err := mw.Write(manifestData); err != nil {
		return nil, nil, fmt.Errorf("archive: write manifest: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, nil, fmt.Errorf("archive: close zip: %w", err)
	}
	return buf.Bytes(), manifest, nil
}

// shortID returns a random 8-character hex string.
func shortID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
