package mcp

import (
	"context"

	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/models"
)

type createSpecInput struct {
	Content     string `json:"content" jsonschema:"the OpenAPI 3 document, YAML or JSON"`
	BasePath    string `json:"basePath,omitempty" jsonschema:"path prefix the spec is served under, e.g. /petstore. Default: the document's first server URL path, else /"`
	Name        string `json:"name,omitempty" jsonschema:"display name; default: info.title"`
	Description string `json:"description,omitempty"`
}

// modeInput is one half of a mode policy.
type modeInput struct {
	Enabled          bool                  `json:"enabled" jsonschema:"turn this mode on"`
	DisableRecording bool                  `json:"disableRecording,omitempty" jsonschema:"proxy only: forward without saving the backend's responses as response configs"`
	Conditions       []models.Condition    `json:"conditions,omitempty" jsonschema:"use the mode only for requests that match all of these; empty means every request that no response config answers"`
	ConditionTree    *models.ConditionNode `json:"conditionTree,omitempty"`
}

func (m *modeInput) model() *models.ConditionalModeConfig {
	if m == nil {
		return nil
	}
	return &models.ConditionalModeConfig{Enabled: m.Enabled, DisableRecording: m.DisableRecording, Conditions: m.Conditions, ConditionTree: m.ConditionTree}
}

type configureSpecInput struct {
	SpecID             string     `json:"specId"`
	Rev                int64      `json:"rev,omitempty" jsonschema:"the spec's rev as you read it; a stale rev is refused. 0 skips the check"`
	Name               *string    `json:"name,omitempty"`
	Description        *string    `json:"description,omitempty"`
	BasePath           *string    `json:"basePath,omitempty" jsonschema:"path prefix; operation full paths follow"`
	Enabled            *bool      `json:"enabled,omitempty" jsonschema:"a disabled spec serves nothing"`
	Tracing            *bool      `json:"tracing,omitempty" jsonschema:"record every request to this spec in the trace list"`
	UseExampleFallback *bool      `json:"useExampleFallback,omitempty" jsonschema:"answer with the document's example when no response config matches"`
	SignatureHeaders   *[]string  `json:"signatureHeaders,omitempty" jsonschema:"headers included in recorded-response signatures"`
	EnabledTags        *[]string  `json:"enabledTags,omitempty" jsonschema:"only responses with these tags (plus default) are served; [] serves all"`
	BackendURI         *string    `json:"backendUri,omitempty" jsonschema:"real backend for proxy mode, e.g. http://localhost:9000. Clearing it turns proxy off"`
	Proxy              *modeInput `json:"proxy,omitempty" jsonschema:"replace the proxy half of the mode policy (needs backendUri)"`
	AI                 *modeInput `json:"ai,omitempty" jsonschema:"replace the AI half of the mode policy (needs an AI provider configured on the server)"`
}

type upsertResponseInput struct {
	ResponseID  string `json:"responseId,omitempty" jsonschema:"update this response config; leave out to create one"`
	OperationID string `json:"operationId,omitempty" jsonschema:"create: the operation the response belongs to"`
	Rev         int64  `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 skips the check"`

	Name          *string               `json:"name,omitempty"`
	Description   *string               `json:"description,omitempty"`
	Priority      *int                  `json:"priority,omitempty" jsonschema:"lower is tried first (0 first). The first enabled response whose conditions all match answers"`
	StatusCode    *int                  `json:"statusCode,omitempty" jsonschema:"HTTP status; default 200"`
	Conditions    *[]models.Condition   `json:"conditions,omitempty" jsonschema:"all must match (AND). [] removes them: the response then matches every request"`
	ConditionTree *models.ConditionNode `json:"conditionTree,omitempty"`
	ClearTree     bool                  `json:"clearConditionTree,omitempty" jsonschema:"update: remove the condition tree"`
	Headers       *map[string]string    `json:"headers,omitempty" jsonschema:"response headers; values are templates. Replaces all headers"`
	Body          *string               `json:"body,omitempty" jsonschema:"response body, a Go template: {{.Path.id}}, {{.Query.x}}, {{.Body.a.b}}, {{faker \"name.full\"}}, {{.Script.key.field}}. See get_guide templating"`
	Delay         *int                  `json:"delay,omitempty" jsonschema:"milliseconds to wait before answering"`
	Enabled       *bool                 `json:"enabled,omitempty" jsonschema:"default true on create"`
	Tag           *string               `json:"tag,omitempty" jsonschema:"an existing tag name; default 'default'"`

	Kind               string                           `json:"kind,omitempty" jsonschema:"create only: manual (default) or collection"`
	CollectionResponse *models.CollectionResponseConfig `json:"collectionResponse,omitempty"`
}

type cloneResponseInput struct {
	ResponseID string `json:"responseId"`
	Name       string `json:"name" jsonschema:"name of the copy"`
}

func (s *server) addWriteTools() {
	addTool(s, toolSpec{
		name:        "create_spec",
		title:       "Create spec",
		description: "Upload an OpenAPI 3 document as a new spec. Its operations are derived from the document. The new spec is enabled, untraced, and answers with the document's examples until you add response configs. Returns the spec with its operations.",
	}, func(ctx context.Context, in createSpecInput) (any, error) {
		spec, err := s.admin.CreateSpec(ctx, models.SpecInput{Content: in.Content, BasePath: in.BasePath, Name: in.Name, Description: in.Description})
		if err != nil {
			return nil, err
		}
		return s.specResult(spec.ID)
	})

	addTool(s, toolSpec{
		name:        "configure_spec",
		title:       "Configure spec",
		description: "Change a spec's settings in one call: name, basePath, enabled, tracing, example fallback, tags, backend URI and mode policy (proxy and AI halves, each replaced as a whole). Only the fields you give change. The document itself cannot be changed here.",
		idempotent:  true,
	}, func(ctx context.Context, in configureSpecInput) (any, error) {
		_, err := s.admin.ConfigureSpec(ctx, in.SpecID, in.Rev, admin.SpecConfig{
			SpecUpdate: models.SpecUpdate{
				Name: in.Name, Description: in.Description, BasePath: in.BasePath, Enabled: in.Enabled,
				Tracing: in.Tracing, UseExampleFallback: in.UseExampleFallback,
				SignatureHeaders: in.SignatureHeaders, BackendURI: in.BackendURI,
			},
			EnabledTags: in.EnabledTags,
			Proxy:       in.Proxy.model(),
			AI:          in.AI.model(),
		})
		if err != nil {
			return nil, err
		}
		return s.specResult(in.SpecID)
	})

	addTool(s, toolSpec{
		name:        "upsert_response",
		title:       "Create or update response",
		description: "Create a response config on an operation (give operationId), or update one (give responseId: only the fields you give change). Body and header values are Go templates. Returns the stored config and warnings about templates, conditions and priorities. Check the result with send_test_request.",
		schema:      inputSchema[upsertResponseInput](map[string][]any{"kind": {"manual", "collection"}}),
	}, func(ctx context.Context, in upsertResponseInput) (any, error) {
		var cfg *models.ResponseConfig
		var err error
		if in.ResponseID == "" {
			cfg, err = s.createResponse(ctx, in)
		} else {
			cfg, err = s.updateResponse(ctx, in)
		}
		if err != nil {
			return nil, err
		}
		return s.responseResult(cfg), nil
	})

	addTool(s, toolSpec{
		name:        "clone_response",
		title:       "Clone response",
		description: "Copy a response config, with its script bindings and collection mappings, as a new manual response. Signature conditions are dropped.",
	}, func(ctx context.Context, in cloneResponseInput) (any, error) {
		cfg, err := s.admin.CloneResponse(ctx, in.ResponseID, in.Name)
		if err != nil {
			return nil, err
		}
		return s.responseResult(cfg), nil
	})
}

func (s *server) createResponse(ctx context.Context, in upsertResponseInput) (*models.ResponseConfig, error) {
	if in.OperationID == "" {
		return nil, admin.Invalid("give operationId to create a response, or responseId to update one")
	}
	if in.ClearTree {
		return nil, admin.Invalid("clearConditionTree only applies to an update")
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	input := models.ResponseConfigInput{
		Name: deref(in.Name), Description: deref(in.Description), Tag: deref(in.Tag),
		Priority: deref(in.Priority), StatusCode: deref(in.StatusCode), Body: deref(in.Body),
		Delay: deref(in.Delay), Enabled: enabled, ConditionTree: in.ConditionTree,
		Kind: models.ResponseKind(in.Kind), CollectionResponse: in.CollectionResponse,
	}
	if in.Conditions != nil {
		input.Conditions = *in.Conditions
	}
	if in.Headers != nil {
		input.Headers = *in.Headers
	}
	return s.admin.CreateResponse(ctx, in.OperationID, input)
}

func (s *server) updateResponse(ctx context.Context, in upsertResponseInput) (*models.ResponseConfig, error) {
	if in.Kind != "" {
		return nil, admin.Invalid("kind is set when a response is created and cannot change")
	}
	if in.OperationID != "" {
		if cur, ok := s.admin.View().Response(in.ResponseID); ok && cur.OperationID != in.OperationID {
			return nil, admin.Invalid("a response cannot move to another operation; create a new one there instead")
		}
	}
	u := models.ResponseConfigUpdate{
		Name: in.Name, Description: in.Description, Tag: in.Tag, Priority: in.Priority,
		Conditions: in.Conditions, ConditionTree: in.ConditionTree, StatusCode: in.StatusCode,
		Headers: in.Headers, Body: in.Body, Delay: in.Delay, Enabled: in.Enabled,
		CollectionResponse: in.CollectionResponse,
	}
	if in.ClearTree {
		if in.ConditionTree != nil {
			return nil, admin.Invalid("give either conditionTree or clearConditionTree, not both")
		}
		return s.admin.UpdateResponseClearingTree(ctx, in.ResponseID, in.Rev, u)
	}
	return s.admin.UpdateResponse(ctx, in.ResponseID, in.Rev, u)
}

func (s *server) specResult(id string) (any, error) {
	v, err := s.admin.SpecView(id, false)
	if err != nil {
		return nil, err
	}
	view := s.admin.View()
	spec, _ := view.Spec(id)
	return withWarnings{Record: v, Warnings: s.admin.SpecWarnings(view, spec)}, nil
}

func (s *server) responseResult(cfg *models.ResponseConfig) withWarnings {
	view := s.admin.View()
	if cur, ok := view.Response(cfg.ID); ok {
		cfg = cur
	}
	return withWarnings{Record: cfg, Warnings: s.admin.ResponseWarnings(view, cfg)}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
