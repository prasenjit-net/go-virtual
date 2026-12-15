package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/store"
)

// RestoreOptions controls how the archive is applied to the live storage.
type RestoreOptions struct {
	// WipeFirst replaces everything with the archive's contents. false
	// merges: records in the archive are created or replaced, others stay.
	WipeFirst bool `json:"wipeFirst"`
}

// RestoreResult describes the outcome of a restore operation. Created and
// Updated count catalog records by kind, plus "storeEntries" and
// "collections".
type RestoreResult struct {
	Created    map[string]int `json:"created"`
	Updated    map[string]int `json:"updated"`
	WipedFirst bool           `json:"wipedFirst"`
	Errors     []RestoreError `json:"errors,omitempty"`
}

// RestoreError describes a problem with one entry of the archive.
type RestoreError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ApplyZIP restores an archive made by BuildZIP. cb may be nil (collections
// are skipped). See Apply.
func ApplyZIP(data []byte, opts RestoreOptions, cat *catalog.Catalog, gs store.GlobalStoreBackend, cb store.CollectionBackend) (*RestoreResult, error) {
	return Apply(data, opts, cat, Data{Store: gs, Collections: cb})
}

// Apply restores an archive made by Build.
//
// Nothing is changed unless the whole archive is usable: the manifest
// version and every checksum are verified, every record is decoded, and the
// catalog validates all of them (references, spec content, tags) in one
// transaction. Only then are the global store, the collections and the
// global machine instances restored; problems there are reported in Errors
// but do not undo the catalog.
func Apply(data []byte, opts RestoreOptions, cat *catalog.Catalog, d Data) (*RestoreResult, error) {
	gs, cb := d.Store, d.Collections
	files, err := readZIP(data)
	if err != nil {
		return nil, err
	}
	manifestBytes, ok := files[manifestFile]
	if !ok {
		return nil, fmt.Errorf("archive: %s not found", manifestFile)
	}
	manifest, err := ParseManifest(manifestBytes)
	if err != nil {
		return nil, err
	}
	if manifest.Version != ManifestVersion {
		return nil, fmt.Errorf("archive: unsupported version %q (expected %q); archives from older versions cannot be restored", manifest.Version, ManifestVersion)
	}
	if errs := verifyChecksums(files, manifest); len(errs) > 0 {
		return &RestoreResult{Errors: errs}, fmt.Errorf("archive: checksum verification failed (%d error(s))", len(errs))
	}
	if meta, ok := files[storage.MetaFileName]; ok {
		if err := storage.CheckMetaFile(meta); err != nil {
			return &RestoreResult{Errors: []RestoreError{{Path: storage.MetaFileName, Message: err.Error()}}}, fmt.Errorf("archive: %w", err)
		}
	}
	records, err := storage.DecodeRecordFiles(files)
	if err != nil {
		return &RestoreResult{Errors: []RestoreError{{Message: err.Error()}}}, fmt.Errorf("archive: %w", err)
	}

	result := &RestoreResult{
		Created:    map[string]int{},
		Updated:    map[string]int{},
		WipedFirst: opts.WipeFirst,
	}

	// ── Catalog: all records in one transaction ──────────────────────────────
	before, err := cat.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("archive: snapshot: %w", err)
	}
	existing := make(map[storage.RecordRef]bool, len(before.Records))
	for _, r := range before.Records {
		existing[r.Ref()] = true
	}
	if err := cat.Restore(context.Background(), &catalog.Snapshot{Records: records}, opts.WipeFirst); err != nil {
		var re *catalog.RestoreError
		if errors.As(err, &re) {
			for _, p := range re.Problems {
				result.Errors = append(result.Errors, RestoreError{Path: p.Ref.String(), Message: p.Error})
			}
			return result, fmt.Errorf("archive: %d invalid record(s); nothing was restored", len(re.Problems))
		}
		return result, fmt.Errorf("archive: restore: %w", err)
	}
	for _, r := range records {
		if existing[r.Ref()] {
			result.Updated[string(r.Kind)]++
		} else {
			result.Created[string(r.Kind)]++
		}
	}

	// ── Global Store ────────────────────────────────────────────────────────
	if opts.WipeFirst {
		if err := gs.Clear(); err != nil {
			result.Errors = append(result.Errors, RestoreError{Path: "store.json", Message: fmt.Sprintf("clear store: %v", err)})
		}
	}
	if storeBytes, ok := files["store.json"]; ok {
		var sf storeFileFormat
		if err := json.Unmarshal(storeBytes, &sf); err != nil {
			result.Errors = append(result.Errors, RestoreError{Path: "store.json", Message: err.Error()})
		} else {
			for _, k := range sortedKeys(sf.Entries) {
				if err := gs.Set(k, sf.Entries[k]); err != nil {
					result.Errors = append(result.Errors, RestoreError{Path: "store.json", Message: fmt.Sprintf("set key %s: %v", k, err)})
				} else {
					result.Created["storeEntries"]++
				}
			}
		}
	}

	// ── Collections ─────────────────────────────────────────────────────────
	if cb != nil {
		result.Errors = append(result.Errors, restoreCollections(files, opts.WipeFirst, cb, result)...)
	}

	// ── State machine instances ─────────────────────────────────────────────
	if d.States != nil {
		result.Errors = append(result.Errors, restoreStates(files, opts.WipeFirst, cat.View(), d.States, result)...)
	}
	return result, nil
}

func readZIP(data []byte) (map[string][]byte, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("archive: open zip: %w", err)
	}
	files := make(map[string][]byte, len(r.File))
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("archive: open entry %s: %w", f.Name, err)
		}
		buf := new(bytes.Buffer)
		_, err = buf.ReadFrom(rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("archive: read entry %s: %w", f.Name, err)
		}
		files[f.Name] = buf.Bytes()
	}
	return files, nil
}

// verifyChecksums checks every file the manifest lists, and that the archive
// holds no file the manifest does not list: nothing can be added to an
// archive after it was made.
func verifyChecksums(files map[string][]byte, manifest *Manifest) []RestoreError {
	var errs []RestoreError
	for _, path := range sortedKeys(manifest.Checksums) {
		expected := manifest.Checksums[path]
		content, exists := files[path]
		if !exists {
			errs = append(errs, RestoreError{Path: path, Message: "file listed in checksums not found in archive"})
			continue
		}
		if got := sha256Hex(content); got != expected {
			errs = append(errs, RestoreError{Path: path, Message: fmt.Sprintf("checksum mismatch: got %s, want %s", got, expected)})
		}
	}
	for _, path := range sortedKeys(files) {
		if path == manifestFile {
			continue
		}
		if _, listed := manifest.Checksums[path]; !listed {
			errs = append(errs, RestoreError{Path: path, Message: "file not listed in the manifest's checksums"})
		}
	}
	return errs
}

func restoreCollections(files map[string][]byte, wipe bool, cb store.CollectionBackend, result *RestoreResult) []RestoreError {
	var errs []RestoreError
	if wipe {
		names, err := cb.ListCollections()
		if err != nil {
			return append(errs, RestoreError{Path: "collections/", Message: fmt.Sprintf("list collections: %v", err)})
		}
		for _, name := range names {
			if err := cb.DropCollection(name); err != nil {
				errs = append(errs, RestoreError{Path: "collections/" + name + ".json", Message: fmt.Sprintf("drop collection: %v", err)})
			}
		}
	}
	for _, path := range sortedKeys(files) {
		name, ok := strings.CutPrefix(path, "collections/")
		if !ok {
			continue
		}
		name, ok = strings.CutSuffix(name, ".json")
		if !ok || name == "" || strings.Contains(name, "/") {
			continue
		}
		var docs []map[string]any
		if err := json.Unmarshal(files[path], &docs); err != nil {
			errs = append(errs, RestoreError{Path: path, Message: err.Error()})
			continue
		}
		if err := cb.SeedClear(name); err != nil {
			errs = append(errs, RestoreError{Path: path, Message: fmt.Sprintf("clear collection %s: %v", name, err)})
			continue
		}
		for _, doc := range docs {
			if _, err := cb.SeedInsert(name, doc); err != nil {
				errs = append(errs, RestoreError{Path: path, Message: fmt.Sprintf("seed insert into %s: %v", name, err)})
			} else {
				result.Created["collections"]++
			}
		}
	}
	return errs
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
