package admin

import (
	"context"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/storage"
)

// notFoundMessages names each kind in Delete's not-found error, as the
// admin API words it.
var notFoundMessages = map[models.Kind]string{
	models.KindSpec:                "Spec not found",
	models.KindResponse:            "Response config not found",
	models.KindScript:              "script not found",
	models.KindScriptBinding:       "script binding not found",
	models.KindCollectionMapping:   "collection mapping not found",
	models.KindValidationRule:      "validation rule not found",
	models.KindStateMachine:        "state machine not found",
	models.KindStateMachineBinding: "state machine binding not found",
	models.KindAIScenario:          "Scenario not found",
}

// Delete removes record (kind, id) at revision rev (0 = not checked),
// together with everything the catalog cascades from it, and returns every
// record removed, the named one first. Deleting a spec also clears its
// traces.
func (s *Service) Delete(ctx context.Context, kind models.Kind, id string, rev int64) ([]storage.RecordRef, error) {
	var removed []storage.RecordRef
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if err := tx.CheckRev(kind, id, rev); err != nil {
			if msg, ok := notFoundMessages[kind]; ok && isNotFound(err) {
				return NotFound(msg)
			}
			return err
		}
		if err := tx.Delete(kind, id); err != nil {
			return err
		}
		self := storage.RecordRef{Kind: kind, ID: id}
		removed = []storage.RecordRef{self}
		for _, r := range tx.Deleted() {
			if r != self {
				removed = append(removed, r)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if kind == models.KindSpec && s.tracing != nil {
		s.tracing.ClearTracesBySpec(id)
	}
	return removed, nil
}
