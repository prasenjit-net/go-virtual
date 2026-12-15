package mcp

import (
	"context"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

var scopes = []any{"spec", "operation", "response"}

type noInput struct{}

type getSpecInput struct {
	SpecID         string `json:"specId" jsonschema:"the spec's ID, from get_overview"`
	IncludeContent bool   `json:"includeContent,omitempty" jsonschema:"also return the OpenAPI document (can be large)"`
}

type getOperationInput struct {
	OperationID string `json:"operationId,omitempty" jsonschema:"the operation's ID, from get_spec. Or give specId, method and path instead."`
	SpecID      string `json:"specId,omitempty" jsonschema:"with method and path: find the operation in this spec"`
	Method      string `json:"method,omitempty" jsonschema:"HTTP method, e.g. GET"`
	Path        string `json:"path,omitempty" jsonschema:"the OpenAPI path pattern (/pets/{id}) or the full path with the base path"`
}

type getPipelineInput struct {
	Scope    string `json:"scope" jsonschema:"spec, operation or response"`
	TargetID string `json:"targetId" jsonschema:"the spec, operation or response config ID"`
}

type listTracesInput struct {
	SpecID      string `json:"specId,omitempty" jsonschema:"only this spec's traces"`
	OperationID string `json:"operationId,omitempty" jsonschema:"only this operation's traces"`
	Limit       int    `json:"limit,omitempty" jsonschema:"most traces to return, newest first (default 20, at most 200)"`
}

type getTraceInput struct {
	TraceID string `json:"traceId" jsonschema:"a trace ID from list_traces or send_test_request"`
}

// traceSummary is one line of list_traces.
type traceSummary struct {
	ID            string    `json:"id"`
	Timestamp     time.Time `json:"timestamp"`
	Method        string    `json:"method"`
	Path          string    `json:"path"`
	Status        int       `json:"status"`
	SpecName      string    `json:"specName,omitempty"`
	OperationID   string    `json:"operationId,omitempty"`
	MatchedConfig string    `json:"matchedConfig,omitempty"`
	Mode          string    `json:"mode,omitempty"`
	Source        string    `json:"responseSource,omitempty"`
	DurationMs    float64   `json:"durationMs"`
	SchemaIssues  int       `json:"schemaIssues,omitempty"`
}

func (s *server) addReadTools() {
	addTool(s, toolSpec{
		name:        "get_overview",
		title:       "Overview",
		readOnly:    true,
		description: "Every spec (base path, enabled, mode policy, counts), the scripts, AI scenarios and tags, and whether the server is read-only or has AI configured. Call this first.",
	}, func(context.Context, noInput) (any, error) {
		return s.admin.Overview(), nil
	})

	addTool(s, toolSpec{
		name:        "get_spec",
		title:       "Get spec",
		readOnly:    true,
		description: "One spec: settings, mode policy, its operations (IDs, method, path, full path with base path, response count), orphaned operations, spec-scope pipeline and state machines.",
	}, func(_ context.Context, in getSpecInput) (any, error) {
		return s.admin.SpecView(in.SpecID, in.IncludeContent)
	})

	addTool(s, toolSpec{
		name:        "get_operation",
		title:       "Get operation",
		readOnly:    true,
		description: "Everything needed to configure one operation: its parameters and body fields, the responses its OpenAPI document declares (with examples), its response configs in match order, and the effective pipeline (spec steps, operation steps, each response's own steps). Read this before changing an operation.",
	}, func(_ context.Context, in getOperationInput) (any, error) {
		id, err := s.resolveOperation(in)
		if err != nil {
			return nil, err
		}
		return s.admin.OperationView(id)
	})

	addTool(s, toolSpec{
		name:        "get_pipeline",
		title:       "Get pipeline",
		readOnly:    true,
		description: "The pipeline steps of one scope (script bindings, validation rules, collection mappings, state machine bindings) in the order they run.",
		schema:      inputSchema[getPipelineInput](map[string][]any{"scope": scopes}),
	}, func(_ context.Context, in getPipelineInput) (any, error) {
		scope, err := parseScope(in.Scope, in.TargetID)
		if err != nil {
			return nil, err
		}
		view := s.admin.View()
		if err := admin.CheckTarget(view, scope, ""); err != nil {
			return nil, err
		}
		return pipelineView(view, scope), nil
	})

	addTool(s, toolSpec{
		name:        "list_traces",
		title:       "List traces",
		readOnly:    true,
		description: "Recent traced requests, newest first, one line each. Only specs with tracing on are recorded; send_test_request returns its own trace either way.",
	}, func(_ context.Context, in listTracesInput) (any, error) {
		if s.opts.Tracing == nil {
			return nil, admin.Invalid("tracing is not available on this server")
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 20
		}
		limit = min(limit, 200)
		traces := s.opts.Tracing.GetTraces(&models.TraceFilter{SpecID: in.SpecID, OperationID: in.OperationID, Limit: limit})
		out := make([]traceSummary, 0, len(traces))
		for _, t := range traces {
			sum := traceSummary{
				ID: t.ID, Timestamp: t.Timestamp, Method: t.Request.Method, Path: t.Request.Path,
				Status: t.Response.StatusCode, SpecName: t.SpecName, OperationID: t.OperationID,
				MatchedConfig: t.MatchedConfig, Mode: t.Mode, Source: t.ResponseSource,
				DurationMs: float64(t.Duration) / 1e6,
			}
			if t.SchemaCheck != nil {
				sum.SchemaIssues = len(t.SchemaCheck.Issues)
			}
			out = append(out, sum)
		}
		return map[string]any{"traces": out}, nil
	})

	addTool(s, toolSpec{
		name:        "get_trace",
		title:       "Get trace",
		readOnly:    true,
		description: "One trace in full: request, response, matched response config, mode, every pipeline step's input and output, and the schema check.",
	}, func(_ context.Context, in getTraceInput) (any, error) {
		if s.opts.Tracing == nil {
			return nil, admin.Invalid("tracing is not available on this server")
		}
		t := s.opts.Tracing.GetTrace(in.TraceID)
		if t == nil {
			return nil, admin.NotFound("Trace not found (only the newest traces are kept)")
		}
		return t, nil
	})
}

// resolveOperation finds the operation in.OperationID names, or the one
// with in.Method and in.Path in spec in.SpecID.
func (s *server) resolveOperation(in getOperationInput) (string, error) {
	if in.OperationID != "" {
		return in.OperationID, nil
	}
	if in.SpecID == "" || in.Method == "" || in.Path == "" {
		return "", admin.Invalid("give operationId, or specId with method and path")
	}
	view := s.admin.View()
	if _, ok := view.Spec(in.SpecID); !ok {
		return "", admin.NotFound("Spec not found")
	}
	var paths []string
	for _, op := range view.Operations(in.SpecID) {
		if strings.EqualFold(op.Method, in.Method) && (op.Path == in.Path || op.FullPath == in.Path) {
			return op.ID, nil
		}
		paths = append(paths, op.Method+" "+op.Path)
	}
	return "", admin.NotFound("No operation " + strings.ToUpper(in.Method) + " " + in.Path + " in this spec; it has: " + strings.Join(paths, ", "))
}

// parseScope makes a models.Scope from a scope name and target ID.
// stepView is a pipeline step with its ID at the top, as reorder_pipeline
// and delete_config take it.
type stepView struct {
	ID string `json:"id"`
	models.PipelineStep
}

// pipelineView lists scope's steps in the order they run.
func pipelineView(view catalog.Reader, scope models.Scope) map[string]any {
	steps := []stepView{}
	for _, st := range admin.PipelineSteps(view, scope) {
		steps = append(steps, stepView{ID: admin.StepID(st), PipelineStep: st})
	}
	return map[string]any{"scope": scope.Kind(), "targetId": scope.TargetID(), "steps": steps}
}

func parseScope(name, target string) (models.Scope, error) {
	if target == "" {
		return models.Scope{}, admin.Invalid("targetId is required")
	}
	switch name {
	case "spec":
		return models.SpecScope(target), nil
	case "operation":
		return models.OperationScope(target), nil
	case "response":
		return models.ResponseScope(target), nil
	}
	return models.Scope{}, admin.Invalid(`scope must be "spec", "operation" or "response"`)
}
