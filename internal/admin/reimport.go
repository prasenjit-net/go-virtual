package admin

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/specdiff"
)

// A re-import replaces a spec's content. Operations are matched old to new
// (specdiff): configuration stays with an operation that stays, moves with
// one that was renamed, and is orphaned or deleted with one that was
// removed, all in one change.

// Removed-operation policies for a re-import.
const (
	RemovedOrphan = "orphan" // keep their configuration on an orphan (default)
	RemovedDelete = "delete" // delete their configuration
)

// ReimportInput is the body of the re-import preview and apply requests.
type ReimportInput struct {
	Content string `json:"content"`
	specdiff.Overrides
	// Rev is the spec revision the preview was made from (or If-Match).
	Rev int64 `json:"rev,omitempty"`
	// PlanHash, when set, must equal the hash of the plan the server
	// computes now; otherwise nothing is applied and the response is a 409
	// with the current preview.
	PlanHash      string `json:"planHash,omitempty"`
	RemovedPolicy string `json:"removedPolicy,omitempty"`
	// UpdateInfo takes the version from the new document, and the title and
	// description when the user has not changed them. Default true.
	UpdateInfo *bool `json:"updateInfo,omitempty"`
	// RewritePathParams renames path parameter references in the
	// configuration of operations whose path params were renamed (the
	// staleParamRef warnings), in the same change.
	RewritePathParams bool `json:"rewritePathParams,omitempty"`
}

// Attached counts what is attached to an operation.
type Attached struct {
	Responses          int `json:"responses"`
	ScriptBindings     int `json:"scriptBindings"`     // on the operation and its responses
	CollectionMappings int `json:"collectionMappings"` // on the operation and its responses
	ValidationRules    int `json:"validationRules"`
	// StateMachineBindings counts bindings on the operation and its
	// responses.
	StateMachineBindings int  `json:"stateMachineBindings"`
	SignatureConfig      bool `json:"signatureConfig"`
	RecordedResponses    int  `json:"recordedResponses"`
}

func (a Attached) empty() bool { return a == Attached{} }

// ReimportEntry is a plan entry with what is attached to its old operation.
type ReimportEntry struct {
	specdiff.Entry
	Attached *Attached `json:"attached,omitempty"`
}

// ReimportInfo compares the old and new documents' info sections.
type ReimportInfo struct {
	OldTitle     string `json:"oldTitle"`
	NewTitle     string `json:"newTitle"`
	OldVersion   string `json:"oldVersion"`
	NewVersion   string `json:"newVersion"`
	TitleChanged bool   `json:"titleChanged"`
}

// ReimportPreview is the preview response, and the body of a 409 when the
// plan changed.
type ReimportPreview struct {
	SpecID      string               `json:"specId"`
	Rev         int64                `json:"rev"`
	PlanHash    string               `json:"planHash"`
	Info        ReimportInfo         `json:"info"`
	Summary     specdiff.Summary     `json:"summary"`
	Operations  []ReimportEntry      `json:"operations"`
	Ambiguous   []specdiff.Ambiguity `json:"ambiguous"`
	KeptOrphans []specdiff.Ref       `json:"keptOrphans"`
	// Lost counts the configuration a removedPolicy of "delete" would delete.
	Lost Attached `json:"lost"`
	// Warnings list what the change may break. They never block it.
	Warnings []specdiff.Warning `json:"warnings"`

	plan      *specdiff.Plan
	newSpec   *models.Spec // parsed from the new content: title, version, description
	oldParsed *models.Spec // parsed from the current content, nil if it no longer parses
}

// PlanChangedError means the plan the client reviewed (its PlanHash) is no
// longer the plan. Nothing was applied; Preview is the plan now.
type PlanChangedError struct {
	Preview *ReimportPreview
}

func (e *PlanChangedError) Error() string { return "the plan changed since it was previewed" }

// checkReimportInput checks in and fills in its default policy.
func checkReimportInput(in *ReimportInput) error {
	if strings.TrimSpace(in.Content) == "" {
		return Invalid("content is required")
	}
	switch in.RemovedPolicy {
	case "":
		in.RemovedPolicy = RemovedOrphan
	case RemovedOrphan, RemovedDelete:
	default:
		return Invalid(`removedPolicy must be "orphan" or "delete"`)
	}
	return nil
}

// planReimport computes the preview of replacing spec's content with
// content, reading the current configuration from r.
func (s *Service) planReimport(r catalog.Reader, spec *models.Spec, in ReimportInput) (*ReimportPreview, error) {
	parsed, err := s.parser.Parse(in.Content, spec.BasePath)
	if err != nil {
		return nil, Invalid("Invalid OpenAPI spec: " + err.Error())
	}
	next, err := s.parser.ParseSpecOperations(in.Content, spec.ID, spec.BasePath)
	if err != nil {
		return nil, Invalid("Invalid OpenAPI spec: " + err.Error())
	}
	plan, err := specdiff.Compute(r.Operations(spec.ID), spec.OrphanedOperations, next, in.Overrides)
	if err != nil {
		return nil, Invalid(err.Error())
	}

	p := &ReimportPreview{
		SpecID:      spec.ID,
		Rev:         spec.Rev,
		Summary:     plan.Summary,
		Ambiguous:   plan.Ambiguous,
		KeptOrphans: plan.KeptOrphans,
		Operations:  make([]ReimportEntry, 0, len(plan.Operations)),
		plan:        plan,
		newSpec:     parsed.Spec,
	}
	if old, err := s.parser.Parse(spec.Content, spec.BasePath); err == nil {
		p.oldParsed = old.Spec
		p.Info.OldTitle, p.Info.OldVersion = old.Spec.Name, old.Spec.Version
	}
	p.Info.NewTitle, p.Info.NewVersion = parsed.Spec.Name, parsed.Spec.Version
	p.Info.TitleChanged = p.Info.OldTitle != p.Info.NewTitle

	counts := map[string]Attached{}
	for _, e := range plan.Operations {
		re := ReimportEntry{Entry: e}
		if e.Old != nil {
			a := CountAttached(r, e.Old.ID)
			if !a.empty() {
				re.Attached = &a
				counts[e.Old.ID] = a
			}
			if e.Kind == specdiff.KindRemoved {
				p.Lost = addAttached(p.Lost, a)
			}
		}
		p.Operations = append(p.Operations, re)
	}
	p.Warnings = plan.Warnings(s.warningInput(r, spec, in.Content, p))
	p.PlanHash = plan.Hash(struct {
		Attached map[string]Attached `json:"attached"`
		Info     ReimportInfo        `json:"info"`
		Warnings []specdiff.Warning  `json:"warnings"`
	}{counts, p.Info, p.Warnings})
	return p, nil
}

// warningInput gathers what specdiff needs to warn about a re-import.
func (s *Service) warningInput(r catalog.Reader, spec *models.Spec, content string, p *ReimportPreview) specdiff.WarningInput {
	in := specdiff.WarningInput{
		Config: func(opID string) specdiff.Config { return operationConfig(r, opID) },
		Spec: specdiff.SpecConfig{
			ModePolicy:    spec.ModePolicy,
			Mappings:      r.Mappings(models.Scope{SpecID: spec.ID}),
			Validations:   r.Validations(models.Scope{SpecID: spec.ID}),
			StateBindings: r.StateMachineBindings(models.Scope{SpecID: spec.ID}),
		},
		NewServer:  p.newSpec.BackendURI,
		BackendURI: spec.BackendURI,
	}
	if p.oldParsed != nil {
		in.OldServer = p.oldParsed.BackendURI
	} else {
		in.OldServer = in.NewServer // nothing to compare with
	}
	// A failure leaves the map nil, which skips the status-code check.
	in.OldResponses, _ = s.parser.DeclaredResponses(spec.Content)
	in.NewResponses, _ = s.parser.DeclaredResponses(content)
	return in
}

// operationConfig reads the configuration attached to an operation, as
// copies the caller may change.
func operationConfig(r catalog.Reader, opID string) specdiff.Config {
	op := models.Scope{OperationID: opID}
	cfg := specdiff.Config{
		Responses:     r.Responses(opID),
		Mappings:      r.Mappings(op),
		Validations:   r.Validations(op),
		StateBindings: r.StateMachineBindings(op),
	}
	for _, resp := range cfg.Responses {
		scope := models.Scope{ResponseConfigID: resp.ID}
		cfg.Mappings = append(cfg.Mappings, r.Mappings(scope)...)
		cfg.StateBindings = append(cfg.StateBindings, r.StateMachineBindings(scope)...)
	}
	if set, ok := r.OperationSettings(opID); ok {
		cfg.Settings = set
	}
	return cfg
}

// CountAttached counts what is attached to operation opID.
func CountAttached(r catalog.Reader, opID string) Attached {
	var a Attached
	responses := r.Responses(opID)
	a.Responses = len(responses)
	op := models.Scope{OperationID: opID}
	a.ScriptBindings = len(r.Bindings(op))
	a.CollectionMappings = len(r.Mappings(op))
	a.ValidationRules = len(r.Validations(op))
	a.StateMachineBindings = len(r.StateMachineBindings(op))
	for _, resp := range responses {
		scope := models.Scope{ResponseConfigID: resp.ID}
		a.ScriptBindings += len(r.Bindings(scope))
		a.CollectionMappings += len(r.Mappings(scope))
		a.StateMachineBindings += len(r.StateMachineBindings(scope))
		if resp.Recorded {
			a.RecordedResponses++
		}
	}
	if set, ok := r.OperationSettings(opID); ok && set.SignatureConfig != nil {
		a.SignatureConfig = true
	}
	return a
}

// HasConfig reports whether any record is attached to an operation: what
// CountAttached counts, or an operation settings record of any content.
func HasConfig(r catalog.Reader, opID string) bool {
	if !CountAttached(r, opID).empty() {
		return true
	}
	_, ok := r.OperationSettings(opID)
	return ok
}

func addAttached(a, b Attached) Attached {
	a.Responses += b.Responses
	a.ScriptBindings += b.ScriptBindings
	a.CollectionMappings += b.CollectionMappings
	a.ValidationRules += b.ValidationRules
	a.StateMachineBindings += b.StateMachineBindings
	a.RecordedResponses += b.RecordedResponses
	a.SignatureConfig = a.SignatureConfig || b.SignatureConfig
	return a
}

// PreviewReimport shows what replacing spec specID's content would do. It
// writes nothing.
func (s *Service) PreviewReimport(specID string, in ReimportInput) (*ReimportPreview, error) {
	if err := checkReimportInput(&in); err != nil {
		return nil, err
	}
	view := s.cat.View()
	spec, found := view.Spec(specID)
	if !found {
		return nil, NotFound("Spec not found")
	}
	return s.planReimport(view, spec, in)
}

// ReimportResult is what a re-import did.
type ReimportResult struct {
	Spec    *models.Spec
	Summary specdiff.Summary
	// Rewritten counts the records whose path parameter references were
	// renamed (RewritePathParams).
	Rewritten int
}

// Reimport applies the plan PreviewReimport shows, checked against spec
// revision rev. When in.PlanHash is set and the plan has changed, it
// applies nothing and returns a *PlanChangedError.
func (s *Service) Reimport(ctx context.Context, specID string, rev int64, in ReimportInput) (*ReimportResult, error) {
	if err := checkReimportInput(&in); err != nil {
		return nil, err
	}
	updateInfo := in.UpdateInfo == nil || *in.UpdateInfo

	var stored *models.Spec
	var applied *ReimportPreview
	rewritten := 0
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		rewritten = 0
		spec, found := tx.Spec(specID)
		if !found {
			return NotFound("Spec not found")
		}
		if err := tx.CheckRev(models.KindSpec, spec.ID, rev); err != nil {
			return err
		}
		p, err := s.planReimport(tx, spec, in)
		if err != nil {
			return err
		}
		applied = p
		if in.PlanHash != "" && in.PlanHash != p.PlanHash {
			return &PlanChangedError{Preview: p}
		}

		if in.RewritePathParams {
			for _, e := range p.plan.Operations {
				if len(e.ParamRenames) == 0 {
					continue
				}
				for _, ent := range specdiff.RewritePathParams(operationConfig(tx, e.Old.ID), e.ParamRenames) {
					if err := tx.Put(ent); err != nil {
						return err
					}
					rewritten++
				}
			}
		}

		now := time.Now()
		if in.RemovedPolicy == RemovedDelete {
			for _, r := range p.plan.Removed() {
				if err := tx.DeleteOperationConfig(r.ID); err != nil {
					return err
				}
			}
		}
		if updateInfo {
			applyInfo(spec, p.oldParsed, p.newSpec)
		}
		if spec.Content != in.Content {
			spec.PreviousContent, spec.PreviousContentAt = spec.Content, &now
		}
		spec.Content = in.Content
		// An orphan is only worth keeping while something is attached to it.
		spec.OrphanedOperations = slices.DeleteFunc(p.plan.Orphans(in.RemovedPolicy == RemovedOrphan, now),
			func(o models.OrphanedOperation) bool { return !HasConfig(tx, o.ID) })
		spec.UpdatedAt = now
		spec.Rev = rev
		if err := tx.ReplaceSpec(spec, p.plan.Moves()); err != nil {
			return err
		}
		stored = spec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &ReimportResult{Spec: stored, Summary: applied.Summary, Rewritten: rewritten}, nil
}

// applyInfo takes the version from the new document, and its title and
// description unless the user changed them from the old document's.
func applyInfo(spec, old, next *models.Spec) {
	spec.Version = next.Version
	if old == nil {
		return
	}
	if spec.Name == old.Name && next.Name != "" {
		spec.Name = next.Name
	}
	if spec.Description == old.Description {
		spec.Description = next.Description
	}
}

// SpecOrphan finds orphan orphanID of spec.
func SpecOrphan(spec *models.Spec, orphanID string) (models.OrphanedOperation, bool) {
	for _, o := range spec.OrphanedOperations {
		if o.ID == orphanID {
			return o, true
		}
	}
	return models.OrphanedOperation{}, false
}

// ReattachOrphan moves orphan orphanID's configuration onto operation opID
// of the same spec and removes the orphan. If the operation already has
// configuration, the orphan's is added to it; its operation settings are
// kept.
func (s *Service) ReattachOrphan(ctx context.Context, specID, orphanID, opID string, rev int64) (*models.Spec, error) {
	if opID == "" {
		return nil, Invalid("operationId is required")
	}
	return s.changeOrphan(ctx, specID, orphanID, rev, func(tx *catalog.Tx, spec *models.Spec, o models.OrphanedOperation) (map[string]string, error) {
		target, found := tx.Operation(opID)
		if !found || target.SpecID != spec.ID {
			return nil, Invalid("operation " + opID + " is not an operation of this spec")
		}
		return map[string]string{o.ID: target.ID}, nil
	})
}

// DeleteOrphan deletes orphan orphanID's configuration and the orphan.
func (s *Service) DeleteOrphan(ctx context.Context, specID, orphanID string, rev int64) (*models.Spec, error) {
	return s.changeOrphan(ctx, specID, orphanID, rev, func(tx *catalog.Tx, _ *models.Spec, o models.OrphanedOperation) (map[string]string, error) {
		return nil, tx.DeleteOperationConfig(o.ID)
	})
}

// changeOrphan removes an orphan from its spec, after fn has dealt with its
// configuration and returned the moves for Tx.ReplaceSpec, in one
// transaction checked against rev.
func (s *Service) changeOrphan(ctx context.Context, specID, orphanID string, rev int64, fn func(tx *catalog.Tx, spec *models.Spec, o models.OrphanedOperation) (map[string]string, error)) (*models.Spec, error) {
	var stored *models.Spec
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		spec, found := tx.Spec(specID)
		if !found {
			return NotFound("Spec not found")
		}
		o, found := SpecOrphan(spec, orphanID)
		if !found {
			return NotFound("Orphaned operation not found")
		}
		moves, err := fn(tx, spec, o)
		if err != nil {
			return err
		}
		spec.OrphanedOperations = slices.DeleteFunc(spec.OrphanedOperations, func(x models.OrphanedOperation) bool { return x.ID == o.ID })
		spec.UpdatedAt = time.Now()
		spec.Rev = rev
		if err := tx.ReplaceSpec(spec, moves); err != nil {
			return err
		}
		stored = spec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}
