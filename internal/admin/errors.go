package admin

import (
	"errors"
	"strings"

	"github.com/prasenjit/go-virtual/internal/catalog"
)

// NotFoundError means the record a write or read names does not exist.
// Msg is shown to the caller as it is ("Spec not found").
type NotFoundError struct {
	Msg string
}

func (e *NotFoundError) Error() string { return e.Msg }

// InvalidError means the input was refused. Fields, when set, lists one
// problem per entry; Msg then joins them.
type InvalidError struct {
	Msg    string
	Fields []string
}

func (e *InvalidError) Error() string { return e.Msg }

// NotFound returns a *NotFoundError with msg.
func NotFound(msg string) error { return &NotFoundError{Msg: msg} }

// Invalid returns an *InvalidError with msg.
func Invalid(msg string) error { return &InvalidError{Msg: msg} }

// InvalidFields returns an *InvalidError listing one problem per field.
func InvalidFields(fields []string) error {
	return &InvalidError{Msg: strings.Join(fields, "; "), Fields: fields}
}

// asInvalid passes errors this package or the catalog already classify
// through unchanged, and makes any other error an *InvalidError.
func asInvalid(err error) error {
	if err == nil || isClassified(err) {
		return err
	}
	return Invalid(err.Error())
}

func isClassified(err error) bool {
	var nf *NotFoundError
	var inv *InvalidError
	return errors.As(err, &nf) || errors.As(err, &inv) ||
		errors.Is(err, catalog.ErrNotFound) || errors.Is(err, catalog.ErrInvalid) ||
		errors.Is(err, catalog.ErrConflict) || errors.Is(err, catalog.ErrReadOnly)
}
