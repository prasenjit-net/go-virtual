package api

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/specdiff"
)

// Removed-operation policies for a re-import.
const (
	removedOrphan = "orphan" // keep their configuration on an orphan (default)
	removedDelete = "delete" // delete their configuration
)

// reimportInput is the body of the re-import preview and apply requests.
type reimportInput struct {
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

// attached counts what is attached to an operation.
type attached struct {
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

func (a attached) empty() bool { return a == attached{} }

// reimportEntry is a plan entry with what is attached to its old operation.
type reimportEntry struct {
	specdiff.Entry
	Attached *attached `json:"attached,omitempty"`
}

type reimportInfo struct {
	OldTitle     string `json:"oldTitle"`
	NewTitle     string `json:"newTitle"`
	OldVersion   string `json:"oldVersion"`
	NewVersion   string `json:"newVersion"`
	TitleChanged bool   `json:"titleChanged"`
}

// reimportPreview is the preview response, and the body of a 409 when the
// plan changed.
type reimportPreview struct {
	SpecID      string               `json:"specId"`
	Rev         int64                `json:"rev"`
	PlanHash    string               `json:"planHash"`
	Info        reimportInfo         `json:"info"`
	Summary     specdiff.Summary     `json:"summary"`
	Operations  []reimportEntry      `json:"operations"`
	Ambiguous   []specdiff.Ambiguity `json:"ambiguous"`
	KeptOrphans []specdiff.Ref       `json:"keptOrphans"`
	// Lost counts the configuration a removedPolicy of "delete" would delete.
	Lost attached `json:"lost"`
	// Warnings list what the change may break. They never block it.
	Warnings []specdiff.Warning `json:"warnings"`

	plan      *specdiff.Plan
	newSpec   *models.Spec // parsed from the new content: title, version, description
	oldParsed *models.Spec // parsed from the current content, nil if it no longer parses
}

// errPlanChanged is returned inside the apply transaction when the plan the
// client reviewed is no longer the plan.
var errPlanChanged = errors.New("the plan changed since it was previewed")

// bindReimport reads and checks a re-import request body.
func bindReimport(c *gin.Context) (reimportInput, bool) {
	var in reimportInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return in, false
	}
	if strings.TrimSpace(in.Content) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "content is required"})
		return in, false
	}
	switch in.RemovedPolicy {
	case "":
		in.RemovedPolicy = removedOrphan
	case removedOrphan, removedDelete:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": `removedPolicy must be "orphan" or "delete"`})
		return in, false
	}
	return in, true
}

// planReimport computes the preview of replacing spec's content with
// content, reading the current configuration from r.
func (h *Handler) planReimport(r catalog.Reader, spec *models.Spec, in reimportInput) (*reimportPreview, error) {
	parsed, err := h.parser.Parse(in.Content, spec.BasePath)
	if err != nil {
		return nil, badRequestErr("Invalid OpenAPI spec: " + err.Error())
	}
	next, err := h.parser.ParseSpecOperations(in.Content, spec.ID, spec.BasePath)
	if err != nil {
		return nil, badRequestErr("Invalid OpenAPI spec: " + err.Error())
	}
	plan, err := specdiff.Compute(r.Operations(spec.ID), spec.OrphanedOperations, next, in.Overrides)
	if err != nil {
		return nil, badRequestErr(err.Error())
	}

	p := &reimportPreview{
		SpecID:      spec.ID,
		Rev:         spec.Rev,
		Summary:     plan.Summary,
		Ambiguous:   plan.Ambiguous,
		KeptOrphans: plan.KeptOrphans,
		Operations:  make([]reimportEntry, 0, len(plan.Operations)),
		plan:        plan,
		newSpec:     parsed.Spec,
	}
	if old, err := h.parser.Parse(spec.Content, spec.BasePath); err == nil {
		p.oldParsed = old.Spec
		p.Info.OldTitle, p.Info.OldVersion = old.Spec.Name, old.Spec.Version
	}
	p.Info.NewTitle, p.Info.NewVersion = parsed.Spec.Name, parsed.Spec.Version
	p.Info.TitleChanged = p.Info.OldTitle != p.Info.NewTitle

	counts := map[string]attached{}
	for _, e := range plan.Operations {
		re := reimportEntry{Entry: e}
		if e.Old != nil {
			a := countAttached(r, e.Old.ID)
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
	p.Warnings = plan.Warnings(h.warningInput(r, spec, in.Content, p))
	p.PlanHash = plan.Hash(struct {
		Attached map[string]attached `json:"attached"`
		Info     reimportInfo        `json:"info"`
		Warnings []specdiff.Warning  `json:"warnings"`
	}{counts, p.Info, p.Warnings})
	return p, nil
}

// warningInput gathers what specdiff needs to warn about a re-import.
func (h *Handler) warningInput(r catalog.Reader, spec *models.Spec, content string, p *reimportPreview) specdiff.WarningInput {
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
	in.OldResponses, _ = h.parser.DeclaredResponses(spec.Content)
	in.NewResponses, _ = h.parser.DeclaredResponses(content)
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

func countAttached(r catalog.Reader, opID string) attached {
	var a attached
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

// hasConfig reports whether any record is attached to an operation: what
// countAttached counts, or an operation settings record of any content.
func hasConfig(r catalog.Reader, opID string) bool {
	if !countAttached(r, opID).empty() {
		return true
	}
	_, ok := r.OperationSettings(opID)
	return ok
}

func addAttached(a, b attached) attached {
	a.Responses += b.Responses
	a.ScriptBindings += b.ScriptBindings
	a.CollectionMappings += b.CollectionMappings
	a.ValidationRules += b.ValidationRules
	a.StateMachineBindings += b.StateMachineBindings
	a.RecordedResponses += b.RecordedResponses
	a.SignatureConfig = a.SignatureConfig || b.SignatureConfig
	return a
}

// PreviewReimport shows what replacing a spec's content would do. It
// writes nothing.
func (h *Handler) PreviewReimport(c *gin.Context) {
	in, ok := bindReimport(c)
	if !ok {
		return
	}
	view := h.cat.View()
	spec, found := view.Spec(c.Param("id"))
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}
	p, err := h.planReimport(view, spec, in)
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, spec.Rev)
	c.JSON(http.StatusOK, p)
}

// Reimport replaces a spec's content, keeping the configuration of
// operations that stay, moving it with renamed ones, and orphaning or
// deleting it for removed ones, in one change.
func (h *Handler) Reimport(c *gin.Context) {
	in, ok := bindReimport(c)
	if !ok {
		return
	}
	rev, ok := clientRev(c, in.Rev)
	if !ok {
		return
	}
	updateInfo := in.UpdateInfo == nil || *in.UpdateInfo

	var stored *models.Spec
	var applied *reimportPreview
	rewritten := 0
	err := h.cat.Update(c.Request.Context(), func(tx *catalog.Tx) error {
		rewritten = 0
		spec, found := tx.Spec(c.Param("id"))
		if !found {
			return notFoundErr("Spec not found")
		}
		if err := tx.CheckRev(models.KindSpec, spec.ID, rev); err != nil {
			return err
		}
		p, err := h.planReimport(tx, spec, in)
		if err != nil {
			return err
		}
		applied = p
		if in.PlanHash != "" && in.PlanHash != p.PlanHash {
			return errPlanChanged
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
		if in.RemovedPolicy == removedDelete {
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
		spec.OrphanedOperations = slices.DeleteFunc(p.plan.Orphans(in.RemovedPolicy == removedOrphan, now),
			func(o models.OrphanedOperation) bool { return !hasConfig(tx, o.ID) })
		spec.UpdatedAt = now
		spec.Rev = rev
		if err := tx.ReplaceSpec(spec, p.plan.Moves()); err != nil {
			return err
		}
		stored = spec
		return nil
	})
	if errors.Is(err, errPlanChanged) {
		c.JSON(http.StatusConflict, gin.H{"error": errPlanChanged.Error(), "kind": "plan", "preview": applied})
		return
	}
	if err != nil {
		writeStoreError(c, err)
		return
	}
	setETag(c, stored.Rev)
	resp := specResponse(stored, len(h.cat.View().Operations(stored.ID)))
	resp["summary"] = applied.Summary
	resp["rewritten"] = rewritten
	c.JSON(http.StatusOK, resp)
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

// specOrphan finds an orphan of the spec named by the :id parameter.
func specOrphan(spec *models.Spec, orphanID string) (models.OrphanedOperation, bool) {
	for _, o := range spec.OrphanedOperations {
		if o.ID == orphanID {
			return o, true
		}
	}
	return models.OrphanedOperation{}, false
}

// GetOrphan returns an orphaned operation and everything attached to it.
func (h *Handler) GetOrphan(c *gin.Context) {
	view := h.cat.View()
	spec, found := view.Spec(c.Param("id"))
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "Spec not found"})
		return
	}
	o, found := specOrphan(spec, c.Param("orphanId"))
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "Orphaned operation not found"})
		return
	}
	scope := models.Scope{OperationID: o.ID}
	out := gin.H{
		"orphan":               o,
		"specId":               spec.ID,
		"rev":                  spec.Rev,
		"attached":             countAttached(view, o.ID),
		"responses":            view.Responses(o.ID),
		"scriptBindings":       view.Bindings(scope),
		"collectionMappings":   view.Mappings(scope),
		"validationRules":      view.Validations(scope),
		"stateMachineBindings": view.StateMachineBindings(scope),
	}
	if set, ok := view.OperationSettings(o.ID); ok {
		out["signatureConfig"] = set.SignatureConfig
	}
	setETag(c, spec.Rev)
	c.JSON(http.StatusOK, out)
}

// ReattachOrphan moves an orphan's configuration onto an operation of the
// spec and removes the orphan. If the operation already has configuration,
// the orphan's is added to it; its operation settings are kept.
func (h *Handler) ReattachOrphan(c *gin.Context) {
	var in struct {
		OperationID string `json:"operationId"`
		Rev         int64  `json:"rev,omitempty"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if in.OperationID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "operationId is required"})
		return
	}
	rev, ok := clientRev(c, in.Rev)
	if !ok {
		return
	}
	stored, ok := h.changeOrphans(c, rev, func(tx *catalog.Tx, spec *models.Spec, o models.OrphanedOperation) (map[string]string, error) {
		target, found := tx.Operation(in.OperationID)
		if !found || target.SpecID != spec.ID {
			return nil, badRequestErr("operation " + in.OperationID + " is not an operation of this spec")
		}
		return map[string]string{o.ID: target.ID}, nil
	})
	if ok {
		c.JSON(http.StatusOK, specResponse(stored, len(h.cat.View().Operations(stored.ID))))
	}
}

// DeleteOrphan deletes an orphan's configuration and the orphan.
func (h *Handler) DeleteOrphan(c *gin.Context) {
	rev, ok := deleteRev(c)
	if !ok {
		return
	}
	stored, ok := h.changeOrphans(c, rev, func(tx *catalog.Tx, _ *models.Spec, o models.OrphanedOperation) (map[string]string, error) {
		return nil, tx.DeleteOperationConfig(o.ID)
	})
	if ok {
		c.JSON(http.StatusOK, specResponse(stored, len(h.cat.View().Operations(stored.ID))))
	}
}

// changeOrphans removes the orphan named by :orphanId from the spec named by
// :id, after fn has dealt with its configuration and returned the moves for
// Tx.ReplaceSpec, in one transaction checked against rev.
func (h *Handler) changeOrphans(c *gin.Context, rev int64, fn func(tx *catalog.Tx, spec *models.Spec, o models.OrphanedOperation) (map[string]string, error)) (*models.Spec, bool) {
	var stored *models.Spec
	ok := h.update(c, func(tx *catalog.Tx) error {
		spec, found := tx.Spec(c.Param("id"))
		if !found {
			return notFoundErr("Spec not found")
		}
		o, found := specOrphan(spec, c.Param("orphanId"))
		if !found {
			return notFoundErr("Orphaned operation not found")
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
	if ok {
		setETag(c, stored.Rev)
	}
	return stored, ok
}
