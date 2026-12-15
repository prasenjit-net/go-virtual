package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// httpError is an error a handler raises inside a catalog transaction to end
// it with a specific status and message.
type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func notFoundErr(msg string) error { return admin.NotFound(msg) }

func badRequestErr(msg string) error { return admin.Invalid(msg) }

// writeStoreError writes the response for an error from a handler or the
// catalog:
//
//	httpError            its own status and message
//	admin.NotFoundError  404
//	admin.InvalidError   400, with the list in fieldErrors when it has one
//	catalog.ErrNotFound  404
//	catalog.ErrInvalid   400 with the validation message
//	catalog.ErrConflict  409, with the record and its current rev
//	catalog.ErrReadOnly  403
//	anything else        500
func writeStoreError(c *gin.Context, err error) {
	var he *httpError
	var nf *admin.NotFoundError
	var inv *admin.InvalidError
	var rc *storage.RevisionConflict
	switch {
	case errors.As(err, &he):
		c.JSON(he.status, gin.H{"error": he.msg})
	case errors.As(err, &nf):
		c.JSON(http.StatusNotFound, gin.H{"error": nf.Msg})
	case errors.As(err, &inv) && len(inv.Fields) > 0:
		c.JSON(http.StatusBadRequest, gin.H{"error": inv.Msg, "fieldErrors": inv.Fields})
	case errors.As(err, &inv):
		c.JSON(http.StatusBadRequest, gin.H{"error": inv.Msg})
	case errors.As(err, &rc):
		body := gin.H{"error": "changed by someone else: " + err.Error(), "kind": rc.Ref.Kind, "id": rc.Ref.ID}
		if rc.Found >= 0 {
			body["rev"] = rc.Found
		}
		c.JSON(http.StatusConflict, body)
	case errors.Is(err, catalog.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	case errors.Is(err, catalog.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, catalog.ErrInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, catalog.ErrReadOnly):
		c.JSON(http.StatusForbidden, gin.H{"error": "the configuration is read-only on this server"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

// update runs fn in a catalog transaction. On failure it writes the error
// response and returns false.
func (h *Handler) update(c *gin.Context, fn func(tx *catalog.Tx) error) bool {
	if err := h.cat.Update(c.Request.Context(), fn); err != nil {
		writeStoreError(c, err)
		return false
	}
	return true
}

// clientRev returns the revision a write is based on: the If-Match header
// when present, otherwise bodyRev. 0 means the client sent none, and the
// write is not checked (last write wins). A malformed If-Match writes a 400
// and returns ok == false.
func clientRev(c *gin.Context, bodyRev int64) (rev int64, ok bool) {
	header := strings.TrimSpace(c.GetHeader("If-Match"))
	if header == "" {
		return bodyRev, true
	}
	if header == "*" {
		return 0, true
	}
	v := strings.Trim(strings.TrimPrefix(header, "W/"), `"`)
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "If-Match must be a revision number, as returned in the ETag header or the rev field"})
		return 0, false
	}
	return n, true
}

// deleteRev returns the revision a delete is based on: If-Match, or the rev
// query parameter.
func deleteRev(c *gin.Context) (int64, bool) {
	var fromQuery int64
	if q := c.Query("rev"); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "rev must be a revision number"})
			return 0, false
		}
		fromQuery = n
	}
	return clientRev(c, fromQuery)
}

// setETag sends rev as the response's ETag, for clients that use If-Match.
func setETag(c *gin.Context, rev int64) {
	if rev > 0 {
		c.Header("ETag", strconv.Quote(strconv.FormatInt(rev, 10)))
	}
}

// scopeTarget is the spec, operation or response config that a script
// binding, collection mapping, validation rule or pipeline endpoint works on.
type scopeTarget struct {
	scope   models.Scope
	missing string // the 404 message when the target does not exist
}

func specTarget(id string) scopeTarget {
	return scopeTarget{models.SpecScope(id), "spec not found"}
}

func operationTarget(id string) scopeTarget {
	return scopeTarget{models.OperationScope(id), "operation not found"}
}

func responseTarget(id string) scopeTarget {
	return scopeTarget{models.ResponseScope(id), "response config not found"}
}

// check returns a handler error unless the target exists. When adding is
// not empty, it names what is being attached ("script bindings"), and the
// target must accept it: a collection response takes no attachments.
func (t scopeTarget) check(r catalog.Reader, adding string) error {
	id := t.scope.TargetID()
	switch t.scope.Kind() {
	case models.ScopeSpec:
		if _, ok := r.Spec(id); !ok {
			return notFoundErr(t.missing)
		}
	case models.ScopeOperation:
		if _, ok := r.Operation(id); !ok {
			return notFoundErr(t.missing)
		}
	case models.ScopeResponse:
		cfg, ok := r.Response(id)
		if !ok {
			return notFoundErr(t.missing)
		}
		if adding != "" && cfg.IsCollectionResponse() {
			return badRequestErr("response-level " + adding + " are not supported for a collection response")
		}
	default:
		return notFoundErr(t.missing)
	}
	return nil
}
