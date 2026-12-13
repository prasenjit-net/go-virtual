package catalog

import (
	"errors"
	"fmt"
	"strings"

	"github.com/prasenjit/go-virtual/internal/storage"
)

var (
	// ErrNotFound means the entity does not exist.
	ErrNotFound = errors.New("catalog: not found")
	// ErrInvalid means a write was rejected by a validation or reference rule.
	ErrInvalid = errors.New("catalog: invalid")
	// ErrConflict means the entity was changed by someone else since it was
	// read, or already exists. It is the same value as storage.ErrConflict.
	ErrConflict = storage.ErrConflict
	// ErrReadOnly means the catalog does not accept writes.
	ErrReadOnly = storage.ErrReadOnly
)

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

func notFound(ref storage.RecordRef) error {
	return fmt.Errorf("%w: %s", ErrNotFound, ref)
}

// Problem describes a stored record that could not be loaded.
type Problem struct {
	Ref   storage.RecordRef `json:"ref"`
	Error string            `json:"error"`
}

func (p Problem) String() string { return p.Ref.String() + ": " + p.Error }

// LoadError is returned by Open when stored records are invalid and
// Options.AllowInvalid is false.
type LoadError struct {
	Problems []Problem
}

func (e *LoadError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = "  " + p.String()
	}
	return fmt.Sprintf("catalog: %d stored record(s) are invalid:\n%s", len(e.Problems), strings.Join(lines, "\n"))
}

// RestoreError is returned by Restore when the snapshot is invalid. Nothing
// is applied.
type RestoreError struct {
	Problems []Problem
}

func (e *RestoreError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = "  " + p.String()
	}
	return fmt.Sprintf("catalog: snapshot has %d invalid record(s):\n%s", len(e.Problems), strings.Join(lines, "\n"))
}

func (e *RestoreError) Unwrap() error { return ErrInvalid }
