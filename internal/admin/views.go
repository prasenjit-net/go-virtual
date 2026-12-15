package admin

import (
	"sort"
	"strings"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
)

// The views combine catalog reads into the shapes an agent needs. They
// hold no rules.

// SpecSummary is one spec in an overview.
type SpecSummary struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	BasePath           string            `json:"basePath"`
	Enabled            bool              `json:"enabled"`
	Tracing            bool              `json:"tracing"`
	UseExampleFallback bool              `json:"useExampleFallback"`
	BackendURI         string            `json:"backendUri,omitempty"`
	ModePolicy         models.ModePolicy `json:"modePolicy"`
	OperationCount     int               `json:"operationCount"`
	ResponseCount      int               `json:"responseCount"`
	OrphanCount        int               `json:"orphanCount,omitempty"`
	Rev                int64             `json:"rev"`
}

// NamedRef is the ID, name and enabled flag of a record.
type NamedRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// Overview is the whole configuration at a glance.
type Overview struct {
	ReadOnly          bool          `json:"readOnly"`
	AIConfigured      bool          `json:"aiConfigured"`
	Specs             []SpecSummary `json:"specs"`
	Scripts           []NamedRef    `json:"scripts"`
	AIScenarios       []NamedRef    `json:"aiScenarios"`
	Tags              []string      `json:"tags"`
	IntegrityProblems []string      `json:"integrityProblems,omitempty"`
}

// Overview returns every spec with its counts, the scripts, AI scenarios
// and tags, and records skipped at load.
func (s *Service) Overview() Overview {
	view := s.cat.View()
	out := Overview{
		ReadOnly:     s.cat.ReadOnly(),
		AIConfigured: s.AIConfigured(),
		Specs:        []SpecSummary{},
		Scripts:      []NamedRef{},
		AIScenarios:  []NamedRef{},
		Tags:         []string{},
	}
	for _, spec := range view.Specs() {
		out.Specs = append(out.Specs, specSummary(view, spec))
	}
	for _, sc := range view.Scripts() {
		out.Scripts = append(out.Scripts, NamedRef{ID: sc.ID, Name: sc.Name, Enabled: sc.Enabled})
	}
	for _, sc := range view.AIScenarios() {
		out.AIScenarios = append(out.AIScenarios, NamedRef{ID: sc.ID, Name: sc.Name, Enabled: sc.Enabled})
	}
	for _, tag := range view.Tags() {
		out.Tags = append(out.Tags, tag.Name)
	}
	for _, p := range s.cat.LoadProblems() {
		out.IntegrityProblems = append(out.IntegrityProblems, p.String())
	}
	return out
}

func specSummary(view catalog.Reader, spec *models.Spec) SpecSummary {
	ops := view.Operations(spec.ID)
	responses := 0
	for _, op := range ops {
		responses += len(view.Responses(op.ID))
	}
	return SpecSummary{
		ID:                 spec.ID,
		Name:               spec.Name,
		BasePath:           spec.BasePath,
		Enabled:            spec.Enabled,
		Tracing:            spec.Tracing,
		UseExampleFallback: spec.UseExampleFallback,
		BackendURI:         spec.BackendURI,
		ModePolicy:         spec.EffectiveModePolicy(),
		OperationCount:     len(ops),
		ResponseCount:      responses,
		OrphanCount:        len(spec.OrphanedOperations),
		Rev:                spec.Rev,
	}
}

// OperationRef is one operation in a spec view.
type OperationRef struct {
	ID            string `json:"id"`
	Method        string `json:"method"`
	Path          string `json:"path"`
	FullPath      string `json:"fullPath"`
	OperationID   string `json:"operationId,omitempty"`
	Summary       string `json:"summary,omitempty"`
	ResponseCount int    `json:"responseCount"`
}

// SpecView is one spec with its operations and spec-scope pipeline.
type SpecView struct {
	SpecSummary
	Description      string                     `json:"description,omitempty"`
	Version          string                     `json:"version,omitempty"`
	EnabledTags      []string                   `json:"enabledTags"`
	SignatureHeaders []string                   `json:"signatureHeaders,omitempty"`
	Operations       []OperationRef             `json:"operations"`
	Orphans          []models.OrphanedOperation `json:"orphanedOperations,omitempty"`
	Pipeline         []models.PipelineStep      `json:"pipeline"`
	StateMachines    []NamedRef                 `json:"stateMachines"`
	Content          string                     `json:"content,omitempty"`
}

// SpecView returns spec id. withContent adds the OpenAPI document.
func (s *Service) SpecView(id string, withContent bool) (*SpecView, error) {
	view := s.cat.View()
	spec, ok := view.Spec(id)
	if !ok {
		return nil, NotFound("Spec not found")
	}
	out := &SpecView{
		SpecSummary:      specSummary(view, spec),
		Description:      spec.Description,
		Version:          spec.Version,
		EnabledTags:      nonNil(spec.EnabledTags),
		SignatureHeaders: spec.SignatureHeaders,
		Operations:       []OperationRef{},
		Orphans:          spec.OrphanedOperations,
		Pipeline:         PipelineSteps(view, models.SpecScope(id)),
		StateMachines:    []NamedRef{},
	}
	for _, op := range view.Operations(id) {
		out.Operations = append(out.Operations, OperationRef{
			ID: op.ID, Method: op.Method, Path: op.Path, FullPath: op.FullPath,
			OperationID: op.OperationID, Summary: op.Summary,
			ResponseCount: len(view.Responses(op.ID)),
		})
	}
	sort.SliceStable(out.Operations, func(i, j int) bool {
		a, b := out.Operations[i], out.Operations[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Method < b.Method
	})
	for _, m := range view.StateMachines(id) {
		out.StateMachines = append(out.StateMachines, NamedRef{ID: m.ID, Name: m.Name, Enabled: m.Enabled})
	}
	if withContent {
		out.Content = spec.Content
	}
	return out, nil
}

// Param is one declared request parameter.
type Param struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Required    bool   `json:"required,omitempty"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
}

// BodyField is one field of the request body, by gjson path.
type BodyField struct {
	Path        string `json:"path"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
}

// SpecResponse is one response the OpenAPI document declares.
type SpecResponse struct {
	StatusCode  int    `json:"statusCode"`
	Description string `json:"description,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	BodyExample string `json:"bodyExample,omitempty"`
	SchemaHint  string `json:"schemaHint,omitempty"`
}

// EffectivePipeline is every pipeline step that can run for a request to
// an operation, in run order: spec scope, then operation scope, then the
// chosen response's own steps.
type EffectivePipeline struct {
	Spec      []models.PipelineStep            `json:"spec"`
	Operation []models.PipelineStep            `json:"operation"`
	Responses map[string][]models.PipelineStep `json:"responses,omitempty"`
}

// OperationView is everything needed to configure one operation.
type OperationView struct {
	ID              string                   `json:"id"`
	SpecID          string                   `json:"specId"`
	SpecName        string                   `json:"specName"`
	Method          string                   `json:"method"`
	Path            string                   `json:"path"`
	FullPath        string                   `json:"fullPath"`
	OperationID     string                   `json:"operationId,omitempty"`
	Summary         string                   `json:"summary,omitempty"`
	Description     string                   `json:"description,omitempty"`
	Parameters      []Param                  `json:"parameters"`
	HasRequestBody  bool                     `json:"hasRequestBody"`
	BodyFields      []BodyField              `json:"bodyFields,omitempty"`
	SpecResponses   []SpecResponse           `json:"specResponses"`
	Responses       []*models.ResponseConfig `json:"responses"`
	Pipeline        EffectivePipeline        `json:"pipeline"`
	SignatureConfig *models.SignatureConfig  `json:"signatureConfig,omitempty"`
	Rev             int64                    `json:"rev"`
}

// OperationView returns operation id with its inputs, the responses its
// spec declares, its response configs in match order and its effective
// pipeline.
func (s *Service) OperationView(id string) (*OperationView, error) {
	view := s.cat.View()
	op, ok := view.Operation(id)
	if !ok {
		return nil, NotFound("Operation not found")
	}
	spec, _ := view.Spec(op.SpecID)
	out := &OperationView{
		ID: op.ID, SpecID: op.SpecID, Method: op.Method, Path: op.Path, FullPath: op.FullPath,
		OperationID: op.OperationID, Summary: op.Summary, Description: op.Description,
		Parameters:      []Param{},
		HasRequestBody:  op.HasRequestBody,
		SpecResponses:   []SpecResponse{},
		Responses:       []*models.ResponseConfig{},
		SignatureConfig: op.SignatureConfig,
		Rev:             op.Rev,
		Pipeline: EffectivePipeline{
			Spec:      PipelineSteps(view, models.SpecScope(op.SpecID)),
			Operation: PipelineSteps(view, models.OperationScope(op.ID)),
		},
	}
	if spec != nil {
		out.SpecName = spec.Name
		s.addSpecDetail(out, spec.Content, op)
	}
	out.Responses = append(out.Responses, view.Responses(id)...)
	sort.SliceStable(out.Responses, func(i, j int) bool { return out.Responses[i].Priority < out.Responses[j].Priority })
	for _, cfg := range out.Responses {
		if steps := PipelineSteps(view, models.ResponseScope(cfg.ID)); len(steps) > 0 {
			if out.Pipeline.Responses == nil {
				out.Pipeline.Responses = map[string][]models.PipelineStep{}
			}
			out.Pipeline.Responses[cfg.ID] = steps
		}
	}
	return out, nil
}

// addSpecDetail fills what only the OpenAPI document knows. A document
// that does not load leaves those fields empty: the operation exists, so
// the catalog parsed it once.
func (s *Service) addSpecDetail(out *OperationView, content string, op *models.Operation) {
	if strings.TrimSpace(content) == "" {
		return
	}
	if in, err := s.parser.ExtractOperationInputs(content, op.Method, op.Path); err == nil {
		for _, list := range [][]parser.ParamDef{in.PathParams, in.QueryParams, in.HeaderParams} {
			for _, p := range list {
				out.Parameters = append(out.Parameters, Param{Name: p.Name, In: p.In, Required: p.Required, Type: p.Type, Description: p.Description})
			}
		}
		for _, f := range in.BodyFields {
			out.BodyFields = append(out.BodyFields, BodyField{Path: f.GjsonPath, Type: f.Type, Description: f.Description})
		}
		out.HasRequestBody = out.HasRequestBody || in.HasBody
	}
	if defs, err := s.parser.ExtractAllResponses(content, op.Method, op.Path); err == nil {
		sort.SliceStable(defs, func(i, j int) bool { return defs[i].StatusCode < defs[j].StatusCode })
		for _, d := range defs {
			out.SpecResponses = append(out.SpecResponses, SpecResponse{
				StatusCode: d.StatusCode, Description: d.Description, ContentType: d.ContentType,
				BodyExample: d.BodyExample, SchemaHint: d.SchemaHint,
			})
		}
	}
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
