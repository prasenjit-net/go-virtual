package mcp

import (
	"context"

	"github.com/prasenjit/go-virtual/internal/admin"
)

type sendTestRequestInput struct {
	Method     string            `json:"method,omitempty" jsonschema:"HTTP method; default GET"`
	Path       string            `json:"path" jsonschema:"the full path, base path included, e.g. /petstore/pets/1"`
	Query      map[string]string `json:"query,omitempty" jsonschema:"query parameters"`
	Headers    map[string]string `json:"headers,omitempty" jsonschema:"request headers"`
	Body       string            `json:"body,omitempty" jsonschema:"request body; Content-Type defaults to application/json"`
	Session    string            `json:"session,omitempty" jsonschema:"session ID to send in the session header, to continue a session; the result returns the session the server used"`
	AIScenario string            `json:"aiScenario,omitempty" jsonschema:"AI scenario name, sent as X-Virtual-AI-Scenario"`
}

func (s *server) addVerifyTools() {
	desc := "Send a request through the mock engine, as real traffic, and get the response with its trace: which response config matched (matchedConfigId), the mode and response source, every pipeline step's output, and schemaCheck (the request and response checked against the OpenAPI document). Pipelines really run: sessions, collections and state machines change. Use it after every configuration change."
	if s.opts.AllowProxyRequests {
		desc += " Requests that the mode policy proxies are forwarded to the spec's real backend."
	} else {
		desc += " Requests that the mode policy would proxy are not forwarded: they get 502 and a note."
	}
	addTool(s, toolSpec{
		name:      "send_test_request",
		title:     "Send test request",
		openWorld: s.opts.AllowProxyRequests,
		// It changes runtime state (sessions, collections, state machines)
		// but never configuration.
		destructive: false,
		description: desc,
	}, func(ctx context.Context, in sendTestRequestInput) (any, error) {
		return s.admin.SendTestRequest(ctx, admin.TestRequest{
			Method: in.Method, Path: in.Path, Query: in.Query, Headers: in.Headers, Body: in.Body,
			Session: in.Session, AIScenario: in.AIScenario, AllowProxy: s.opts.AllowProxyRequests,
		})
	})
}
