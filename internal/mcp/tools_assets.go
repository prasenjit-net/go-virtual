package mcp

import (
	"context"
	"fmt"

	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
)

// Scripts, state machines and AI scenarios, and get_config, which reads any
// single record.

// recordKinds are the kinds get_config and delete_config take, by the name
// tools use.
var recordKinds = map[string]models.Kind{
	"spec":               models.KindSpec,
	"response":           models.KindResponse,
	"script":             models.KindScript,
	"script_binding":     models.KindScriptBinding,
	"validation_rule":    models.KindValidationRule,
	"collection_mapping": models.KindCollectionMapping,
	"state_machine":      models.KindStateMachine,
	"state_binding":      models.KindStateMachineBinding,
	"ai_scenario":        models.KindAIScenario,
}

var recordKindNames = []any{"response", "script", "script_binding", "validation_rule", "collection_mapping", "state_machine", "state_binding", "ai_scenario"}

type getConfigInput struct {
	Kind string `json:"kind" jsonschema:"what to read"`
	ID   string `json:"id"`
}

type upsertScriptInput struct {
	ScriptID    string  `json:"scriptId,omitempty" jsonschema:"update this script; leave out to create one"`
	Rev         int64   `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 checks against the rev current when the update is read"`
	Name        *string `json:"name,omitempty" jsonschema:"create: required"`
	Description *string `json:"description,omitempty"`
	Source      *string `json:"source,omitempty" jsonschema:"Starlark defining def run(req): that returns a dict, e.g. def run(req): return {\"id\": req.path(\"id\"), \"page\": req.query(\"page\", \"1\")}. Also req.header(name, default) and req.body(path, default); log(...) writes to the test logs. See get_guide scripting"`
	Timeout     *int    `json:"timeout,omitempty" jsonschema:"milliseconds; 0 uses the server default"`
	Enabled     *bool   `json:"enabled,omitempty" jsonschema:"default true on create"`
}

type testRequest struct {
	Path   map[string]string `json:"path,omitempty" jsonschema:"path parameters, e.g. {\"id\":\"42\"}"`
	Query  map[string]string `json:"query,omitempty"`
	Header map[string]string `json:"header,omitempty"`
	Body   any               `json:"body,omitempty" jsonschema:"the request body: a JSON value, or a string"`
}

type testScriptInput struct {
	ScriptID string       `json:"scriptId,omitempty" jsonschema:"run this stored script; or give source"`
	Source   string       `json:"source,omitempty" jsonschema:"run this Starlark source without storing it"`
	Timeout  int          `json:"timeout,omitempty" jsonschema:"source only: milliseconds"`
	Request  *testRequest `json:"request,omitempty" jsonschema:"the request the script sees; default empty"`
	SpecID   string       `json:"specId,omitempty" jsonschema:"give the script this spec's state machines (state_machine.send/get), with instances that last only for the test"`
}

type upsertMachineInput struct {
	MachineID string               `json:"machineId,omitempty" jsonschema:"update this machine; leave out to create one"`
	SpecID    string               `json:"specId,omitempty" jsonschema:"create: the spec the machine belongs to"`
	Rev       int64                `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 checks against the rev current when the update is read"`
	Machine   *models.StateMachine `json:"machine" jsonschema:"the whole definition (it replaces the stored one on update): name, visibility (session or global), onMissingInstance (create or reject), initialState, states, attributes, transitions. id, specId and rev are ignored. Check it first with simulate_state_machine"`
	Enabled   *bool                `json:"enabled,omitempty" jsonschema:"default true on create; kept on update"`
}

type upsertScenarioInput struct {
	ScenarioID   string  `json:"scenarioId,omitempty" jsonschema:"update this scenario; leave out to create one"`
	Rev          int64   `json:"rev,omitempty" jsonschema:"update: the rev you read; 0 checks against the rev current when the update is read"`
	Name         *string `json:"name,omitempty" jsonschema:"unique, ignoring case. Clients pick the scenario with the X-Virtual-AI-Scenario request header"`
	Description  *string `json:"description,omitempty"`
	Instructions *string `json:"instructions,omitempty" jsonschema:"what the AI should generate, in words"`
	ResponseKind *string `json:"responseKind,omitempty" jsonschema:"success or error"`
	StatusCode   *int    `json:"statusCode,omitempty" jsonschema:"HTTP status to answer with; 0 lets the operation decide"`
	Count        *int    `json:"count,omitempty" jsonschema:"for list responses: how many items"`
	Enabled      *bool   `json:"enabled,omitempty" jsonschema:"default true on create"`
}

func (s *server) addConfigReadTool() {
	addTool(s, toolSpec{
		name:        "get_config",
		title:       "Get config record",
		readOnly:    true,
		description: "Read one stored record in full by kind and ID: a response config, a script with its source, a pipeline step, a state machine definition or an AI scenario. Use get_spec for a spec.",
		schema:      inputSchema[getConfigInput](map[string][]any{"kind": recordKindNames}),
	}, func(_ context.Context, in getConfigInput) (any, error) {
		rec, ok := lookup(s.admin.View(), in.Kind, in.ID)
		if !ok {
			if _, known := recordKinds[in.Kind]; !known || in.Kind == "spec" {
				return nil, admin.Invalid(fmt.Sprintf("kind must be one of %v", recordKindNames))
			}
			return nil, admin.NotFound(in.Kind + " " + in.ID + " not found")
		}
		return rec, nil
	})
}

// lookup reads record (kind, id) from view.
func lookup(view catalog.Reader, kind, id string) (any, bool) {
	switch kind {
	case "response":
		return view.Response(id)
	case "script":
		return view.Script(id)
	case "script_binding":
		return view.Binding(id)
	case "validation_rule":
		return view.Validation(id)
	case "collection_mapping":
		return view.Mapping(id)
	case "state_machine":
		return view.StateMachine(id)
	case "state_binding":
		return view.StateMachineBinding(id)
	case "ai_scenario":
		return view.AIScenario(id)
	}
	return nil, false
}

func (s *server) addAssetTools() {
	addTool(s, toolSpec{
		name:  "upsert_script",
		title: "Create or update script",
		description: "Store a Starlark script (create with name and source; update with scriptId: only the fields you give change). The source must compile. " +
			"A script does nothing until a binding runs it: attach it with upsert_script_binding. Try it first with test_script.",
	}, func(ctx context.Context, in upsertScriptInput) (any, error) {
		if in.ScriptID == "" {
			return s.admin.CreateScript(ctx, models.ScriptInput{
				Name: deref(in.Name), Description: deref(in.Description), Source: deref(in.Source),
				Timeout: deref(in.Timeout), Enabled: in.Enabled == nil || *in.Enabled,
			})
		}
		cur, ok := s.admin.View().Script(in.ScriptID)
		if !ok {
			return nil, admin.NotFound("script not found")
		}
		u := models.ScriptInput{Name: cur.Name, Description: cur.Description, Source: cur.Source, Timeout: cur.Timeout, Enabled: cur.Enabled}
		set(&u.Name, in.Name)
		set(&u.Description, in.Description)
		set(&u.Source, in.Source)
		set(&u.Timeout, in.Timeout)
		set(&u.Enabled, in.Enabled)
		return s.admin.UpdateScript(ctx, in.ScriptID, revOr(in.Rev, cur.Rev), u)
	})

	addTool(s, toolSpec{
		name:  "upsert_state_machine",
		title: "Create or update state machine",
		description: "Store a state machine definition in a spec (create with specId; update with machineId, replacing the definition). It is linted first: a definition with errors is refused with every problem listed. " +
			"Requests drive it through state bindings (upsert_state_binding). Instances keep their state across an update. See get_guide state-machines.",
		schema: inputSchema[upsertMachineInput](map[string][]any{
			"machine.visibility":                       {models.StateMachineSession, models.StateMachineGlobal},
			"machine.onMissingInstance":                {models.OnMissingCreate, models.OnMissingReject},
			"machine.attributes.items.type":            {models.AttrString, models.AttrNumber, models.AttrBoolean},
			"machine.transitions.items.store.items.op": {models.StoreSet, models.StoreUnset, models.StoreIncrement},
		}),
	}, func(ctx context.Context, in upsertMachineInput) (any, error) {
		if in.Machine == nil {
			return nil, admin.Invalid("machine is required")
		}
		if in.MachineID == "" {
			if in.SpecID == "" {
				return nil, admin.Invalid("give specId to create a machine, or machineId to update one")
			}
			return s.admin.CreateStateMachine(ctx, in.SpecID, *in.Machine, in.Enabled)
		}
		cur, ok := s.admin.View().StateMachine(in.MachineID)
		if !ok {
			return nil, admin.NotFound("state machine not found")
		}
		return s.admin.UpdateStateMachine(ctx, in.MachineID, revOr(in.Rev, cur.Rev), *in.Machine, in.Enabled)
	})

	addTool(s, toolSpec{
		name:  "upsert_ai_scenario",
		title: "Create or update AI scenario",
		description: "A global, named instruction for AI mode (create with name; update with scenarioId: only the fields you give change). " +
			"A client picks one with the X-Virtual-AI-Scenario header; the spec must have AI mode on (configure_spec ai) and the server an AI provider.",
		schema: inputSchema[upsertScenarioInput](map[string][]any{"responseKind": {models.AIScenarioKindSuccess, models.AIScenarioKindError}}),
	}, func(ctx context.Context, in upsertScenarioInput) (any, error) {
		if in.ScenarioID == "" {
			return s.admin.CreateAIScenario(ctx, models.AIScenario{
				Name: deref(in.Name), Description: deref(in.Description), Instructions: deref(in.Instructions),
				ResponseKind: deref(in.ResponseKind), StatusCode: deref(in.StatusCode), Count: deref(in.Count),
				Enabled: in.Enabled == nil || *in.Enabled,
			})
		}
		cur, ok := s.admin.View().AIScenario(in.ScenarioID)
		if !ok {
			return nil, admin.NotFound("Scenario not found")
		}
		u := *cur
		set(&u.Name, in.Name)
		set(&u.Description, in.Description)
		set(&u.Instructions, in.Instructions)
		set(&u.ResponseKind, in.ResponseKind)
		set(&u.StatusCode, in.StatusCode)
		set(&u.Count, in.Count)
		set(&u.Enabled, in.Enabled)
		return s.admin.UpdateAIScenario(ctx, in.ScenarioID, revOr(in.Rev, cur.Rev), u)
	})
}

// addTestTools registers the tools that run drafts and store nothing; a
// read-only server has them too.
func (s *server) addTestTools() {
	addTool(s, toolSpec{
		name:        "test_script",
		title:       "Test script",
		readOnly:    true,
		description: "Run a stored script (scriptId) or draft source against a request you describe, and return what run(req) returned, its log() lines and any error. Store writes and state machine instances are thrown away afterwards.",
	}, func(ctx context.Context, in testScriptInput) (any, error) {
		if (in.ScriptID == "") == (in.Source == "") {
			return nil, admin.Invalid("give scriptId or source")
		}
		input := &scripting.ScriptInput{Path: map[string]string{}, Query: map[string]string{}, Header: map[string]string{}}
		if r := in.Request; r != nil {
			input.Body = r.Body
			for k, v := range r.Path {
				input.Path[k] = v
			}
			for k, v := range r.Query {
				input.Query[k] = v
			}
			for k, v := range r.Header {
				input.Header[k] = v
			}
		}
		return s.admin.TestScript(ctx, admin.ScriptTest{ScriptID: in.ScriptID, Source: in.Source, Timeout: in.Timeout, Input: input, SpecID: in.SpecID})
	})

	addTool(s, toolSpec{
		name:     "simulate_state_machine",
		title:    "Simulate state machine",
		readOnly: true,
		description: "Send a list of events (or waits, such as {\"wait\":\"30s\"}, for timed transitions) to a throwaway instance of a stored machine (machineId) or a draft (machine), with the same engine as real requests. " +
			"Returns each step's result and instance. Nothing is stored.",
	}, func(_ context.Context, in admin.SimulateInput) (any, error) {
		return s.admin.Simulate(in)
	})
}
