package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prasenjit/go-virtual/internal/fsutil"
	"github.com/prasenjit/go-virtual/internal/models"
)

// FileSchemaVersion is the data folder layout version written to meta.json.
const FileSchemaVersion = 1

// ErrOldLayout is returned when a data folder or MongoDB database holds data
// in the layout used before schema version 1. That data is not migrated.
var ErrOldLayout = errors.New("storage: stored data uses the old, unsupported layout")

// FileOptions configures OpenFileBackend.
type FileOptions struct {
	// ReadOnly opens the folder without writing anything: no lock, no
	// meta.json, no journal replay or cleanup. Used in headless mode, where
	// the folder is baked into an image.
	ReadOnly bool
}

// FileBackend stores each record as a JSON file:
//
//	<dir>/meta.json                         {"schemaVersion": 1, ...}
//	<dir>/<kind>/<name>.json                {"id", "rev", "files", "data"}
//	<dir>/<kind>/<name>.r<rev><ext>         large text field, see below
//
// Large text fields are kept in readable side files: spec content
// (.openapi.yaml or .openapi.json), response bodies (.body) and script source
// (.star). Side file names include the revision, so a crash between writing
// a side file and its record never pairs an old record with new content.
//
// Every file is written atomically. A commit touching several records is
// first written to journal.json and replayed on the next start if the
// process dies midway. A lock on <dir>/.lock keeps a second process out.
type FileBackend struct {
	dir      string
	readOnly bool
	lock     *fsutil.DirLock

	mu     sync.Mutex
	revs   map[RecordRef]int64
	closed bool
	broken error // set when a multi-record commit failed midway
}

var _ Backend = (*FileBackend)(nil)

type fileMeta struct {
	SchemaVersion int       `json:"schemaVersion"`
	CreatedAt     time.Time `json:"createdAt"`
}

// fileRecord is the on-disk form of a record.
type fileRecord struct {
	ID    string            `json:"id"`
	Rev   int64             `json:"rev"`
	Files map[string]string `json:"files,omitempty"` // data field → side file name
	Data  json.RawMessage   `json:"data"`
}

// sideField describes the field of a kind kept in a side file.
type sideField struct {
	field string
	ext   func(value string) string
}

var sideFields = map[models.Kind]sideField{
	models.KindSpec: {field: "content", ext: func(v string) string {
		if strings.HasPrefix(strings.TrimSpace(v), "{") {
			return ".openapi.json"
		}
		return ".openapi.yaml"
	}},
	models.KindResponse: {field: "body", ext: func(string) string { return ".body" }},
	models.KindScript:   {field: "source", ext: func(string) string { return ".star" }},
}

// oldLayoutMarkers are entries that only the pre-version-1 layout created.
var oldLayoutMarkers = []string{
	"specs", "responses", "operations", "scripts",
	"tags.json", "validations.json", "ai-scenarios.json",
}

// OpenFileBackend opens (creating if needed) a data folder.
func OpenFileBackend(dir string, opts FileOptions) (*FileBackend, error) {
	b := &FileBackend{dir: dir, readOnly: opts.ReadOnly, revs: map[RecordRef]int64{}}
	if !b.readOnly {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		lock, err := fsutil.LockDir(dir)
		if err != nil {
			if errors.Is(err, fsutil.ErrLocked) {
				return nil, fmt.Errorf("storage: data folder %s is in use by another go-virtual process: %w", dir, err)
			}
			return nil, err
		}
		b.lock = lock
	}
	if err := b.open(); err != nil {
		_ = b.lock.Unlock()
		return nil, err
	}
	return b, nil
}

func (b *FileBackend) open() error {
	if err := b.checkMeta(); err != nil {
		return err
	}
	journal := b.journalPath()
	if _, err := os.Stat(journal); err == nil {
		if b.readOnly {
			return fmt.Errorf("storage: %s holds an unfinished commit; open the folder writable once to complete it", journal)
		}
		if err := b.replayJournal(); err != nil {
			return fmt.Errorf("storage: replay %s: %w", journal, err)
		}
	}
	recs, err := b.load()
	if err != nil {
		return err
	}
	for _, r := range recs {
		b.revs[r.Ref()] = r.Rev
	}
	if !b.readOnly {
		b.cleanup()
	}
	return nil
}

func (b *FileBackend) checkMeta() error {
	data, err := os.ReadFile(b.metaPath())
	if err == nil {
		var meta fileMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			return fmt.Errorf("storage: %s: %w", b.metaPath(), err)
		}
		if meta.SchemaVersion != FileSchemaVersion {
			return fmt.Errorf("storage: %s has schema version %d; this build supports %d", b.metaPath(), meta.SchemaVersion, FileSchemaVersion)
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var found []string
	for _, name := range oldLayoutMarkers {
		if _, err := os.Stat(filepath.Join(b.dir, name)); err == nil {
			found = append(found, name)
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("%w: %s contains %s. Delete these entries or use another storage.path",
			ErrOldLayout, b.dir, strings.Join(found, ", "))
	}
	if b.readOnly {
		return nil
	}
	meta, _ := json.MarshalIndent(fileMeta{SchemaVersion: FileSchemaVersion, CreatedAt: time.Now().UTC()}, "", "  ")
	return fsutil.WriteFileAtomic(b.metaPath(), meta, 0o644)
}

func (b *FileBackend) metaPath() string    { return filepath.Join(b.dir, "meta.json") }
func (b *FileBackend) journalPath() string { return filepath.Join(b.dir, "journal.json") }
func (b *FileBackend) kindDir(k models.Kind) string {
	return filepath.Join(b.dir, string(k))
}
func (b *FileBackend) recordPath(ref RecordRef) string {
	return filepath.Join(b.kindDir(ref.Kind), fileName(ref.ID)+".json")
}

// fileName maps an ID to a file name that is safe on every file system,
// including case-insensitive ones: a-z, 0-9, '-' and '_' are kept, every
// other byte becomes %XX with upper-case hex. Names that would be too long
// are replaced by '~' and a hash. The ID itself is stored inside the file.
func fileName(id string) string {
	var sb strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	if sb.Len() > 120 {
		sum := sha256.Sum256([]byte(id))
		return "~" + hex.EncodeToString(sum[:20])
	}
	return sb.String()
}

// isRecordFile reports whether name is a main record file. Record names never
// contain '.', while side files always do.
func isRecordFile(name string) bool {
	stem, ok := strings.CutSuffix(name, ".json")
	return ok && stem != "" && !strings.Contains(stem, ".")
}

func (b *FileBackend) Load(ctx context.Context) ([]Record, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrClosed
	}
	return b.load()
}

func (b *FileBackend) load() ([]Record, error) {
	var out []Record
	var problems []error
	for _, kind := range models.AllKinds {
		entries, err := os.ReadDir(b.kindDir(kind))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() || !isRecordFile(e.Name()) {
				continue
			}
			rec, err := b.readRecord(kind, e.Name())
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", filepath.Join(string(kind), e.Name()), err))
				continue
			}
			out = append(out, rec)
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("storage: %d unreadable file(s) in %s: %w", len(problems), b.dir, errors.Join(problems...))
	}
	SortRecords(out)
	return out, nil
}

func (b *FileBackend) readRecord(kind models.Kind, name string) (Record, error) {
	fr, err := readFileRecord(filepath.Join(b.kindDir(kind), name))
	if err != nil {
		return Record{}, err
	}
	if fileName(fr.ID)+".json" != name {
		return Record{}, fmt.Errorf("file name does not match record id %q", fr.ID)
	}
	data := fr.Data
	if len(fr.Files) > 0 {
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(data, &fields); err != nil {
			return Record{}, fmt.Errorf("data: %w", err)
		}
		for field, side := range fr.Files {
			content, err := os.ReadFile(filepath.Join(b.kindDir(kind), side))
			if err != nil {
				return Record{}, fmt.Errorf("side file for %q: %w", field, err)
			}
			raw, _ := json.Marshal(string(content))
			fields[field] = raw
		}
		if data, err = json.Marshal(fields); err != nil {
			return Record{}, err
		}
	}
	return Record{Kind: kind, ID: fr.ID, Rev: fr.Rev, Data: data}, nil
}

func readFileRecord(path string) (*fileRecord, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var fr fileRecord
	if err := json.Unmarshal(raw, &fr); err != nil {
		return nil, err
	}
	if fr.ID == "" || fr.Rev < 1 || !json.Valid(fr.Data) {
		return nil, errors.New("not a valid record file")
	}
	return &fr, nil
}

func (b *FileBackend) Commit(ctx context.Context, muts []Mutation) error {
	if err := ValidateMutations(muts); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.closed:
		return ErrClosed
	case b.readOnly:
		return ErrReadOnly
	case b.broken != nil:
		return fmt.Errorf("storage: file backend must be reopened after a failed commit: %w", b.broken)
	}
	if err := checkRevisions(muts, func(ref RecordRef) (int64, bool) {
		rev, ok := b.revs[ref]
		return rev, ok
	}); err != nil {
		return err
	}
	if len(muts) == 0 {
		return nil
	}

	if len(muts) == 1 {
		// One file: the atomic rename alone makes it all-or-nothing.
		if err := b.apply(muts[0]); err != nil {
			return err
		}
	} else {
		if err := b.writeJournal(muts); err != nil {
			return err
		}
		for _, m := range muts {
			if err := b.apply(m); err != nil {
				// Some mutations may be on disk already. The journal
				// completes them on the next open; until then this
				// backend's revisions are unreliable.
				b.broken = err
				return fmt.Errorf("storage: commit failed midway (completed on next start): %w", err)
			}
		}
		if err := fsutil.RemoveIfExists(b.journalPath()); err != nil {
			b.broken = err
			return err
		}
		_ = fsutil.SyncDir(b.dir)
	}
	for _, m := range muts {
		if m.Put != nil {
			b.revs[m.Put.Ref()] = m.Put.Rev
		} else {
			delete(b.revs, *m.Delete)
		}
	}
	return nil
}

func (b *FileBackend) writeJournal(muts []Mutation) error {
	data, err := json.Marshal(muts)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(b.journalPath(), data, 0o644)
}

func (b *FileBackend) replayJournal() error {
	data, err := os.ReadFile(b.journalPath())
	if err != nil {
		return err
	}
	var muts []Mutation
	if err := json.Unmarshal(data, &muts); err != nil {
		// A torn journal cannot exist (it is written atomically), so this
		// is a foreign or corrupted file.
		return fmt.Errorf("unreadable journal: %w", err)
	}
	for _, m := range muts {
		if err := b.apply(m); err != nil {
			return err
		}
	}
	if err := fsutil.RemoveIfExists(b.journalPath()); err != nil {
		return err
	}
	return fsutil.SyncDir(b.dir)
}

// apply writes one mutation. Puts and deletes are idempotent, so journal
// replay may apply a mutation twice.
func (b *FileBackend) apply(m Mutation) error {
	if m.Delete != nil {
		return b.applyDelete(*m.Delete)
	}
	return b.applyPut(*m.Put)
}

func (b *FileBackend) applyPut(rec Record) error {
	dir := b.kindDir(rec.Kind)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := b.recordPath(rec.Ref())
	old, _ := readFileRecord(path)

	fr := fileRecord{ID: rec.ID, Rev: rec.Rev, Data: rec.Data}
	if sf, ok := sideFields[rec.Kind]; ok {
		fields := map[string]json.RawMessage{}
		if json.Unmarshal(rec.Data, &fields) == nil {
			var value string
			if raw, ok := fields[sf.field]; ok && json.Unmarshal(raw, &value) == nil && value != "" {
				side := fileName(rec.ID) + ".r" + strconv.FormatInt(rec.Rev, 10) + sf.ext(value)
				if err := fsutil.WriteFileAtomic(filepath.Join(dir, side), []byte(value), 0o644); err != nil {
					return err
				}
				delete(fields, sf.field)
				data, err := json.Marshal(fields)
				if err != nil {
					return err
				}
				fr.Data = data
				fr.Files = map[string]string{sf.field: side}
			}
		}
	}
	data, err := json.MarshalIndent(fr, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(path, data, 0o644); err != nil {
		return err
	}
	if old != nil {
		for _, side := range old.Files {
			if !containsValue(fr.Files, side) {
				_ = fsutil.RemoveIfExists(filepath.Join(dir, side))
			}
		}
	}
	return nil
}

func (b *FileBackend) applyDelete(ref RecordRef) error {
	path := b.recordPath(ref)
	old, _ := readFileRecord(path)
	if err := fsutil.RemoveIfExists(path); err != nil {
		return err
	}
	if err := fsutil.SyncDir(b.kindDir(ref.Kind)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if old != nil {
		for _, side := range old.Files {
			_ = fsutil.RemoveIfExists(filepath.Join(b.kindDir(ref.Kind), side))
		}
	}
	return nil
}

func containsValue(m map[string]string, v string) bool {
	for _, x := range m {
		if x == v {
			return true
		}
	}
	return false
}

// cleanup removes files a crash can leave behind: temporary files, and side
// files no record refers to. It never touches record files.
func (b *FileBackend) cleanup() {
	for _, kind := range models.AllKinds {
		dir := b.kindDir(kind)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		referenced := map[string]bool{}
		for _, e := range entries {
			if !e.IsDir() && isRecordFile(e.Name()) {
				if fr, err := readFileRecord(filepath.Join(dir, e.Name())); err == nil {
					for _, side := range fr.Files {
						referenced[side] = true
					}
				}
			}
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || isRecordFile(name) || referenced[name] {
				continue
			}
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	if entries, err := os.ReadDir(b.dir); err == nil {
		for _, e := range entries {
			if fsutil.IsTempFile(e.Name()) {
				_ = os.Remove(filepath.Join(b.dir, e.Name()))
			}
		}
	}
}

func (b *FileBackend) Watch(ctx context.Context, fn func(Change)) error {
	return ErrWatchUnsupported
}

func (b *FileBackend) Capabilities() Capabilities {
	return Capabilities{AtomicCommit: true, Persistent: true, ReadOnly: b.readOnly}
}

func (b *FileBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	return b.lock.Unlock()
}
