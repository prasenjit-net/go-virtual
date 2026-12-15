package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
)

// MaxTestResponseBody is how much of a test response's body is returned.
const MaxTestResponseBody = 64 << 10

// TestRequest is a request sent through the mock engine as real traffic.
type TestRequest struct {
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Query      map[string]string `json:"query,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body,omitempty"`
	Session    string            `json:"session,omitempty"`
	AIScenario string            `json:"aiScenario,omitempty"`
	// AllowProxy lets a request that would be proxied reach the backend.
	AllowProxy bool `json:"-"`
}

// TestResult is the response and how the engine produced it.
type TestResult struct {
	Status        int               `json:"status"`
	Headers       map[string]string `json:"headers"`
	Body          string            `json:"body"`
	BodyTruncated bool              `json:"bodyTruncated,omitempty"`
	Session       string            `json:"session,omitempty"`
	Matched       bool              `json:"matched"`
	Trace         *models.Trace     `json:"trace,omitempty"`
	Notes         []string          `json:"notes,omitempty"`
}

// SendTestRequest runs req through the proxy engine and returns the
// response with the request's trace, whatever the spec's tracing setting.
// It is real traffic: pipeline steps run, sessions, collections and state
// machines change, and stats count it.
func (s *Service) SendTestRequest(ctx context.Context, req TestRequest) (*TestResult, error) {
	if s.proxy == nil {
		return nil, Invalid("test requests are not available on this server")
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	path := strings.TrimSpace(req.Path)
	if !strings.HasPrefix(path, "/") {
		return nil, Invalid("path must start with /, and include the spec's base path")
	}
	if strings.HasPrefix(path, "/_") {
		return nil, Invalid("path is a go-virtual system path, not mock traffic")
	}
	target := path
	if len(req.Query) > 0 {
		q := url.Values{}
		for k, v := range req.Query {
			q.Set(k, v)
		}
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + q.Encode()
	}

	ctx, capture := proxy.WithTraceCapture(ctx, !req.AllowProxy)
	r := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(req.Body))
	for k, v := range req.Headers {
		r.Header.Set(k, v)
	}
	if req.Body != "" && r.Header.Get("Content-Type") == "" {
		r.Header.Set("Content-Type", "application/json")
	}
	sessionHeader := s.proxy.SessionHeaderName()
	if req.Session != "" && sessionHeader != "" {
		r.Header.Set(sessionHeader, req.Session)
	}
	if req.AIScenario != "" {
		r.Header.Set("X-Virtual-AI-Scenario", req.AIScenario)
	}

	w := httptest.NewRecorder()
	s.proxy.ServeHTTP(w, r)

	res := &TestResult{
		Status:  w.Code,
		Headers: map[string]string{},
		Body:    w.Body.String(),
		Matched: !capture.Unmatched(),
	}
	for k, v := range w.Header() {
		res.Headers[k] = strings.Join(v, ", ")
	}
	if sessionHeader != "" {
		res.Session = w.Header().Get(sessionHeader)
	}
	if len(res.Body) > MaxTestResponseBody {
		res.Body, res.BodyTruncated = res.Body[:MaxTestResponseBody], true
	}
	if tr := capture.Trace(); tr != nil {
		// The body and headers are already in the result.
		cp := *tr
		cp.Response.Body = ""
		cp.Response.Headers = nil
		res.Trace = &cp
	}
	res.Notes = s.testNotes(method, path, res)
	return res, nil
}

// testNotes explains results an agent often misreads.
func (s *Service) testNotes(method, path string, res *TestResult) []string {
	var notes []string
	view := s.cat.View()
	if !res.Matched {
		var enabled, disabled []string
		for _, spec := range view.Specs() {
			entry := spec.Name + " (basePath " + spec.BasePath + ")"
			if spec.Enabled {
				enabled = append(enabled, entry)
			} else if strings.HasPrefix(path, strings.TrimRight(spec.BasePath, "/")+"/") || path == spec.BasePath {
				disabled = append(disabled, entry)
			}
		}
		sort.Strings(enabled)
		note := "No operation matched " + method + " " + path + "."
		if len(enabled) > 0 {
			note += " Enabled specs: " + strings.Join(enabled, ", ") + ". The path must include the base path."
		} else {
			note += " No spec is enabled."
		}
		notes = append(notes, note)
		if len(disabled) > 0 {
			notes = append(notes, "These specs would match but are disabled: "+strings.Join(disabled, ", ")+". Enable one with configure_spec.")
		}
		return notes
	}
	if res.Trace != nil {
		switch {
		case res.Trace.ProxySkippedReason == proxy.ProxyBlockedReason:
			notes = append(notes, "The request would have been proxied to the spec's backend; test requests are not forwarded unless the server sets mcp.allowProxyRequests.")
		case res.Trace.MatchedConfigID == "" && res.Status == http.StatusNotFound:
			notes = append(notes, "The operation matched but none of its response configs did, and no fallback applied. Check each response's conditions against the request in the trace.")
		}
	}
	return notes
}
