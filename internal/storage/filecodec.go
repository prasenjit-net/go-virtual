package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

// The data folder layout (see FileBackend) is also the archive format, so
// the codec is shared: the file backend reads and writes it on disk, and
// archives zip and unzip the same files.

// FileEntry is one file of the data folder layout, at a slash-separated path
// relative to the folder.
type FileEntry struct {
	Path string
	Data []byte
}

// MetaFileName is the data folder's metadata file.
const MetaFileName = "meta.json"

// MetaFile returns the meta.json of a data folder in the current layout.
func MetaFile() FileEntry {
	data, _ := json.MarshalIndent(fileMeta{SchemaVersion: FileSchemaVersion, CreatedAt: time.Now().UTC()}, "", "  ")
	return FileEntry{Path: MetaFileName, Data: data}
}

// CheckMetaFile fails unless data is a meta.json of the current layout.
func CheckMetaFile(data []byte) error {
	var meta fileMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return fmt.Errorf("storage: %s: %w", MetaFileName, err)
	}
	if meta.SchemaVersion != FileSchemaVersion {
		return fmt.Errorf("storage: %s has schema version %d; this build supports %d", MetaFileName, meta.SchemaVersion, FileSchemaVersion)
	}
	return nil
}

// encodeRecord splits rec into its record file and, for kinds with large
// text fields, the side files holding those that are not empty.
func encodeRecord(rec Record) (fileRecord, []FileEntry, error) {
	fr := fileRecord{ID: rec.ID, Rev: rec.Rev, Data: rec.Data}
	sfs, ok := sideFields[rec.Kind]
	if !ok {
		return fr, nil, nil
	}
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(rec.Data, &fields) != nil {
		return fr, nil, nil
	}
	var sides []FileEntry
	for _, sf := range sfs {
		var value string
		raw, ok := fields[sf.field]
		if !ok || json.Unmarshal(raw, &value) != nil || value == "" {
			continue
		}
		side := fileName(rec.ID) + ".r" + strconv.FormatInt(rec.Rev, 10) + sf.ext(value)
		delete(fields, sf.field)
		if fr.Files == nil {
			fr.Files = map[string]string{}
		}
		fr.Files[sf.field] = side
		sides = append(sides, FileEntry{Path: side, Data: []byte(value)})
	}
	if len(sides) == 0 {
		return fr, nil, nil
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return fr, nil, err
	}
	fr.Data = data
	return fr, sides, nil
}

// decodeRecord rebuilds the record stored in the record file name of kind,
// reading side files through readSide.
func decodeRecord(kind models.Kind, name string, raw []byte, readSide func(name string) ([]byte, error)) (Record, error) {
	fr, err := parseFileRecord(raw)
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
			content, err := readSide(side)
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

func parseFileRecord(raw []byte) (*fileRecord, error) {
	var fr fileRecord
	if err := json.Unmarshal(raw, &fr); err != nil {
		return nil, err
	}
	if fr.ID == "" || fr.Rev < 1 || !json.Valid(fr.Data) {
		return nil, errors.New("not a valid record file")
	}
	return &fr, nil
}

// EncodeRecordFiles returns the files the data folder layout stores rec as:
// <kind>/<name>.json and, for spec content and previous content, response
// bodies and script source, side files next to it. A record without a revision is written at
// revision 1, as the layout requires one.
func EncodeRecordFiles(rec Record) ([]FileEntry, error) {
	if rec.Rev < 1 {
		rec.Rev = 1
	}
	fr, sides, err := encodeRecord(rec)
	if err != nil {
		return nil, fmt.Errorf("storage: encode %s: %w", rec.Ref(), err)
	}
	data, err := json.MarshalIndent(fr, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("storage: encode %s: %w", rec.Ref(), err)
	}
	dir := string(rec.Kind)
	out := []FileEntry{{Path: dir + "/" + fileName(rec.ID) + ".json", Data: data}}
	for _, side := range sides {
		out = append(out, FileEntry{Path: dir + "/" + side.Path, Data: side.Data})
	}
	return out, nil
}

// DecodeRecordFiles reads the records of a data folder given as its files,
// keyed by slash-separated path. Other files (meta.json, store.json,
// collections/…) are ignored. Every unreadable record file is reported.
func DecodeRecordFiles(files map[string][]byte) ([]Record, error) {
	kinds := map[string]models.Kind{}
	for _, k := range models.AllKinds {
		kinds[string(k)] = k
	}
	var out []Record
	var problems []error
	for p, raw := range files {
		dir, name := path.Split(p)
		kind, ok := kinds[strings.TrimSuffix(dir, "/")]
		if !ok || !isRecordFile(name) {
			continue
		}
		rec, err := decodeRecord(kind, name, raw, func(side string) ([]byte, error) {
			data, ok := files[dir+side]
			if !ok {
				return nil, fmt.Errorf("%s%s is missing", dir, side)
			}
			return data, nil
		})
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", p, err))
			continue
		}
		out = append(out, rec)
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("storage: %d unreadable record file(s): %w", len(problems), errors.Join(problems...))
	}
	SortRecords(out)
	return out, nil
}
