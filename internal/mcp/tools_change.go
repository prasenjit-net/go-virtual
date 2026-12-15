package mcp

import (
	"context"
	"fmt"

	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/specdiff"
)

// Deleting records, and changing a spec's document (re-import).

var deleteKindNames = []any{"spec", "response", "script", "script_binding", "validation_rule", "collection_mapping", "state_machine", "state_binding", "ai_scenario", "orphan"}

// kindNames are the tool names of the stored kinds, for delete results.
var kindNames = func() map[models.Kind]string {
	m := map[models.Kind]string{}
	for name, k := range recordKinds {
		m[k] = name
	}
	return m
}()

type deleteConfigInput struct {
	Kind   string `json:"kind" jsonschema:"what to delete"`
	ID     string `json:"id"`
	Rev    int64  `json:"rev,omitempty" jsonschema:"the rev you read; a stale rev is refused. 0 skips the check. For an orphan: the spec's rev"`
	SpecID string `json:"specId,omitempty" jsonschema:"orphan only: the spec that lists it"`
}

type removedRecord struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type specUpdateInput struct {
	SpecID        string            `json:"specId"`
	Content       string            `json:"content" jsonschema:"the new OpenAPI 3 document, YAML or JSON (the whole document)"`
	Renames       []specdiff.Rename `json:"renames,omitempty" jsonschema:"pair old and new operations by hand when the preview did not match them (see its ambiguous list)"`
	RejectRenames []string          `json:"rejectRenames,omitempty" jsonschema:"old operation IDs the preview paired wrongly: treat them as removed"`
	RemovedPolicy string            `json:"removedPolicy,omitempty" jsonschema:"what happens to the configuration of removed operations: orphan (default) keeps it on an orphan you can reattach or delete; delete removes it"`
}

type applySpecUpdateInput struct {
	specUpdateInput
	Rev               int64  `json:"rev" jsonschema:"the spec rev from preview_spec_update"`
	PlanHash          string `json:"planHash" jsonschema:"the planHash from preview_spec_update: if the plan has changed since, nothing is applied"`
	UpdateInfo        *bool  `json:"updateInfo,omitempty" jsonschema:"take the version, and the title and description unless changed by hand, from the new document. Default true"`
	RewritePathParams bool   `json:"rewritePathParams,omitempty" jsonschema:"rename path parameter references (in conditions, templates and rules) of operations whose path params were renamed, in the same change"`
}

func (in specUpdateInput) model() admin.ReimportInput {
	return admin.ReimportInput{
		Content:       in.Content,
		Overrides:     specdiff.Overrides{Renames: in.Renames, RejectRenames: in.RejectRenames},
		RemovedPolicy: in.RemovedPolicy,
	}
}

func (s *server) addChangeTools() {
	addTool(s, toolSpec{
		name:        "delete_config",
		title:       "Delete config",
		destructive: true,
		description: "Delete a record and everything that depends on it: a spec takes its responses, pipeline steps, state machines and settings; a response its response-scope steps; a script its bindings; a state machine its bindings and instances. " +
			"An orphan (an operation removed from the document whose configuration was kept) is deleted with its configuration. Returns every record removed.",
		schema: inputSchema[deleteConfigInput](map[string][]any{"kind": deleteKindNames}),
	}, func(ctx context.Context, in deleteConfigInput) (any, error) {
		if in.ID == "" {
			return nil, admin.Invalid("id is required")
		}
		if in.Kind == "orphan" {
			if in.SpecID == "" {
				return nil, admin.Invalid("specId is required to delete an orphan")
			}
			attached := admin.CountAttached(s.admin.View(), in.ID)
			spec, err := s.admin.DeleteOrphan(ctx, in.SpecID, in.ID, in.Rev)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"removed":  []removedRecord{{Kind: "orphan", ID: in.ID}},
				"attached": attached,
				"specRev":  spec.Rev,
			}, nil
		}
		kind, ok := recordKinds[in.Kind]
		if !ok {
			return nil, admin.Invalid(fmt.Sprintf("kind must be one of %v", deleteKindNames))
		}
		refs, err := s.admin.Delete(ctx, kind, in.ID, in.Rev)
		if err != nil {
			return nil, err
		}
		removed := make([]removedRecord, 0, len(refs))
		for _, r := range refs {
			name, ok := kindNames[r.Kind]
			if !ok {
				name = string(r.Kind)
			}
			removed = append(removed, removedRecord{Kind: name, ID: r.ID})
		}
		return map[string]any{"removed": removed}, nil
	})

	addTool(s, toolSpec{
		name:     "preview_spec_update",
		title:    "Preview spec document change",
		readOnly: true,
		description: "Show what replacing a spec's OpenAPI document would do, without changing anything: which operations stay, are renamed (their configuration moves with them), are added, or are removed (their configuration is orphaned or deleted), " +
			"what is attached to each, and warnings about configuration the change may break. Then call apply_spec_update with the same arguments plus rev and planHash.",
	}, func(_ context.Context, in specUpdateInput) (any, error) {
		return s.admin.PreviewReimport(in.SpecID, in.model())
	})

	addTool(s, toolSpec{
		name:  "apply_spec_update",
		title: "Apply spec document change",
		description: "Replace a spec's OpenAPI document as preview_spec_update showed, in one change: configuration stays with operations that stay, moves with renamed ones, and is orphaned (or deleted) for removed ones. " +
			"Give the rev and planHash from the preview; if either is stale nothing changes and you get the new plan.",
		destructive: true,
	}, func(ctx context.Context, in applySpecUpdateInput) (any, error) {
		if in.Rev == 0 {
			return nil, admin.Invalid("rev is required: run preview_spec_update and pass its rev and planHash")
		}
		ri := in.model()
		ri.PlanHash, ri.UpdateInfo, ri.RewritePathParams = in.PlanHash, in.UpdateInfo, in.RewritePathParams
		res, err := s.admin.Reimport(ctx, in.SpecID, in.Rev, ri)
		if err != nil {
			return nil, err
		}
		out, err := s.specResult(res.Spec.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"spec": out, "summary": res.Summary, "rewritten": res.Rewritten}, nil
	})
}
