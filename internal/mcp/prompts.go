package mcp

import (
	"context"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Prompts are ready-made tasks a client can offer its user (Claude Code
// shows them as slash commands). Each walks the model through the tools in
// order and ends with test requests, as the server instructions ask.

type promptArg struct {
	name, description string
	required          bool
}

type prompt struct {
	name, title, description string
	args                     []promptArg
	text                     func(args map[string]string) string
}

var prompts = []prompt{
	{
		name:        "mock-from-examples",
		title:       "Mock a spec from its examples",
		description: "Turn a spec's documented examples and error responses into response configs, one per case, and check each with a test request.",
		args: []promptArg{
			{"specId", "the spec to mock (get_overview lists them); leave out to upload one first", false},
			{"cases", "extra cases to cover, in words, e.g. \"404 when id is 0, 401 without Authorization\"", false},
		},
		text: func(a map[string]string) string {
			return fmt.Sprintf(`Mock the spec %s with response configs.

1. get_overview, then get_spec. If there is no spec yet, ask me for the OpenAPI document and create_spec it.
2. For each operation, get_operation: it shows the parameters, the responses the document declares (with examples) and what is configured already.
3. For each operation, create with upsert_response:
   - a success response (priority 10) whose body is the document's example, with request values templated in where they belong ({{.Path.id}}, {{.Query.x}}, {{.Body.field}});
   - an error response for each declared 4xx that a request can trigger, at a lower priority number, with conditions that select it.
   Read get_guide templating and get_guide conditions before writing them.
4. Extra cases: %s
5. Fix every warning in the write results.
6. For every response config, call send_test_request with a request that should select it, and check the status, the body and trace.matchedConfigId.
7. Finish with a table: operation, response, conditions, the test request and its status.`, orDefault(a["specId"], "(ask me which one)"), orDefault(a["cases"], "none"))
		},
	},
	{
		name:        "proxy-and-record",
		title:       "Proxy to a backend and record",
		description: "Forward a spec's unmatched requests to a real backend, record the answers as response configs, and check it.",
		args: []promptArg{
			{"specId", "the spec", true},
			{"backendUri", "the real backend, e.g. http://localhost:9000", true},
		},
		text: func(a map[string]string) string {
			return fmt.Sprintf(`Put spec %s in front of the backend %s.

1. Read get_guide proxy-and-recording.
2. configure_spec with backendUri %s and proxy {"enabled": true}. Proxy mode only answers requests that no response config matches; keep existing configs unless I say otherwise.
3. If I want only some requests proxied, give proxy.conditions instead of proxying everything.
4. send_test_request with a few real requests. If the result says the request was not forwarded because this MCP server does not reach backends, tell me: requests from real clients are forwarded, and I can check by calling the server directly.
5. After real traffic, get_operation shows recorded responses (origin recorded). Tell me which operations have recordings and which still answer from examples.`, a["specId"], a["backendUri"], a["backendUri"])
		},
	},
	{
		name:        "crud-with-collections",
		title:       "Stateful CRUD with collections",
		description: "Make a resource's create, read, list, update and delete operations remember data per session, with collection mappings.",
		args: []promptArg{
			{"specId", "the spec", true},
			{"resource", "the resource, e.g. pets (its collection name)", true},
		},
		text: func(a map[string]string) string {
			r := a["resource"]
			return fmt.Sprintf(`Make the %[1]s operations of spec %[2]s stateful with a session collection named %[1]s.

1. Read get_guide collection-mappings. get_spec, and find the operations for %[1]s: create (POST), list (GET collection), read, update and delete (by id).
2. For each, upsert_collection_mapping at operation scope: insert with dataRules from the body; find-many; find-one, update and delete with a filterRule on _id from the path parameter. Use outputKey "%[3]s".
3. upsert_response for each: the success body built from .Collection.%[3]s (range over it for find-many), and a 404 at a lower priority number with condition collection %[3]s._status eq not_found for read, update and delete.
4. Test the whole flow with send_test_request using one session (the same "session" every time): create, read it back, list, update, read again, delete, read gives 404. Then show that another session does not see the data.
5. Report each request and its result.`, r, a["specId"], singular(r))
		},
	},
	{
		name:        "stateful-flow",
		title:       "Model a flow with a state machine",
		description: "Model a multi-step flow (an order, a payment, an approval) as a state machine that requests move through, with errors for steps out of order.",
		args: []promptArg{
			{"specId", "the spec", true},
			{"flow", "the flow in words, e.g. \"an order is created, paid, then shipped; it cannot ship before it is paid\"", true},
		},
		text: func(a map[string]string) string {
			return fmt.Sprintf(`Model this flow on spec %s with a state machine: %s

1. Read get_guide state-machines. get_spec, and pick the operations that start, move and read the flow.
2. Design the machine: states, transitions (event, from, to), and the attributes to keep. Check it with simulate_state_machine, including a step out of order, until every step does what the flow says. Show me the simulation.
3. upsert_state_machine, then upsert_state_binding on each operation: event mode with a literal event for operations that move the flow, query mode for reads; instanceKey from the path parameter that names the instance.
4. upsert_response on each: success bodies from .State.<outputKey> (state, attributes), and a 409 at a lower priority number with condition state <outputKey>._status eq rejected.
5. Test the flow with send_test_request in one session, in order and out of order, and report each status.`, a["specId"], a["flow"])
		},
	},
}

func (s *server) addPrompts() {
	for _, p := range prompts {
		p := p
		args := make([]*sdk.PromptArgument, len(p.args))
		for i, a := range p.args {
			args[i] = &sdk.PromptArgument{Name: a.name, Description: a.description, Required: a.required}
		}
		s.sdk.AddPrompt(&sdk.Prompt{Name: p.name, Title: p.title, Description: p.description, Arguments: args},
			func(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
				in := req.Params.Arguments
				for _, a := range p.args {
					if a.required && strings.TrimSpace(in[a.name]) == "" {
						return nil, fmt.Errorf("prompt %s needs %s", p.name, a.name)
					}
				}
				return &sdk.GetPromptResult{
					Description: p.description,
					Messages:    []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: p.text(in)}}},
				}, nil
			})
	}
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

// singular makes an output key from a resource name: pets → pet.
func singular(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if len(s) > 1 && strings.HasSuffix(s, "s") && !strings.HasSuffix(s, "ss") {
		return s[:len(s)-1]
	}
	if s == "" {
		return "item"
	}
	return s
}
