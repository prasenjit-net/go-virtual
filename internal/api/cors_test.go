package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gorilla/websocket"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

// corsRouter builds a router with the UI mounted, so mock traffic reaches
// the proxy engine, and a spec at /m with GET and OPTIONS /items.
func corsRouter(t *testing.T, cfg config.CORSConfig, headless bool) *Router {
	t.Helper()
	store := catalogtest.NewStore(t)
	collector := stats.NewCollector()
	tracingSvc := tracing.NewService(100)
	engine := proxy.NewEngine(store.Catalog(), collector, tracingSvc)
	t.Cleanup(engine.Close)

	get := &models.Operation{Method: "GET", Path: "/items"}
	options := &models.Operation{Method: "OPTIONS", Path: "/items"}
	catalogtest.AddSpec(t, store, &models.Spec{ID: "m", Name: "Mock", BasePath: "/m", Enabled: true}, get, options)
	for _, rc := range []*models.ResponseConfig{
		{ID: "get", OperationID: get.ID, Name: "ok", StatusCode: 200, Enabled: true, Body: `[]`,
			Headers: map[string]string{"Content-Type": "application/json", "X-Total-Count": "0"}},
		{ID: "options", OperationID: options.ID, Name: "allow", StatusCode: 200, Enabled: true, Body: `mocked options`,
			Headers: map[string]string{"Allow": "GET, OPTIONS"}},
	} {
		if err := store.CreateResponseConfig(rc); err != nil {
			t.Fatal(err)
		}
	}

	r := NewRouter(RouterConfig{
		Catalog:        store.Catalog(),
		StatsCollector: collector,
		TracingService: tracingSvc,
		ProxyEngine:    engine,
		Headless:       headless,
		CORS:           cfg,
	})
	if !headless { // headless routes everything else to the engine itself
		r.ServeEmbeddedUI(fstest.MapFS{"index.html": {Data: []byte("<html></html>")}})
	}
	return r
}

func do(r *Router, method, target string, headers map[string]string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, req)
	return w
}

func corsHeaders(w *httptest.ResponseRecorder) map[string]string {
	out := map[string]string{}
	for k, v := range w.Header() {
		if strings.HasPrefix(k, "Access-Control-") {
			out[k] = strings.Join(v, ",")
		}
	}
	return out
}

const evil = "https://evil.example"

// ── Admin API ─────────────────────────────────────────────────────────────────

func TestAdminAPISendsNoCORSHeaders(t *testing.T) {
	r := corsRouter(t, config.DefaultCORS(), false)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/_api/specs"},
		{"OPTIONS", "/_api/specs"},
		{"GET", "/_ui/"},
		{"GET", "/_health"},
	} {
		w := do(r, tc.method, tc.path, map[string]string{
			"Origin":                         evil,
			"Access-Control-Request-Method":  "POST",
			"Access-Control-Request-Headers": "content-type",
		}, "")
		if h := corsHeaders(w); len(h) != 0 {
			t.Errorf("%s %s: CORS headers %v", tc.method, tc.path, h)
		}
	}
}

func TestAdminAPIRefusesCrossOriginWrites(t *testing.T) {
	r := corsRouter(t, config.DefaultCORS(), false)
	body := `{"name":"planted","content":"openapi: 3.0.3\ninfo: {title: x, version: '1'}\npaths: {}\n","basePath":"/planted"}`

	for name, headers := range map[string]map[string]string{
		// A modern browser says where the request is from.
		"sec-fetch-site": {"Sec-Fetch-Site": "cross-site", "Origin": evil, "Content-Type": "text/plain"},
		// An older one only sends Origin, which does not match Host.
		"origin only": {"Origin": evil, "Content-Type": "text/plain"},
		// A sibling subdomain is not the same origin either.
		"same-site": {"Sec-Fetch-Site": "same-site", "Origin": "https://other.example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, method := range []string{"POST", "PUT", "DELETE"} {
				target := "/_api/specs"
				if method != "POST" {
					target = "/_api/specs/m"
				}
				w := do(r, method, target, headers, body)
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "cross-origin request refused") {
					t.Errorf("%s: %d %s", method, w.Code, w.Body.String())
				}
			}
		})
	}
	if w := do(r, "GET", "/_api/specs", nil, ""); strings.Contains(w.Body.String(), "planted") {
		t.Fatal("a refused write created a spec")
	}
}

func TestAdminAPIAllowsItsOwnPageAndNonBrowsers(t *testing.T) {
	r := corsRouter(t, config.DefaultCORS(), false)
	for name, headers := range map[string]map[string]string{
		"curl":                    nil,
		"same origin":             {"Sec-Fetch-Site": "same-origin", "Origin": "http://example.com"},
		"origin matches host":     {"Origin": "http://example.com"},
		"typed into the address":  {"Sec-Fetch-Site": "none"},
		"dev proxy rewrites host": {"Sec-Fetch-Site": "same-origin", "Origin": "http://localhost:5173"},
	} {
		t.Run(name, func(t *testing.T) {
			w := do(r, "PUT", "/_api/specs/m/tracing", headers, `{"enabled":true}`)
			if w.Code != http.StatusOK {
				t.Errorf("status %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestAdminAPITrustedOrigin(t *testing.T) {
	const ui = "https://ui.example.com"
	cfg := config.DefaultCORS()
	cfg.Admin.AllowedOrigins = []string{ui}
	r := corsRouter(t, cfg, false)

	w := do(r, "OPTIONS", "/_api/specs/m", map[string]string{
		"Origin": ui, "Access-Control-Request-Method": "PUT", "Access-Control-Request-Headers": "content-type,if-match",
	}, "")
	h := corsHeaders(w)
	if w.Code != http.StatusNoContent || h["Access-Control-Allow-Origin"] != ui || !strings.Contains(h["Access-Control-Allow-Headers"], "If-Match") {
		t.Fatalf("preflight: %d %v", w.Code, h)
	}

	w = do(r, "PUT", "/_api/specs/m/tracing", map[string]string{"Origin": ui, "Sec-Fetch-Site": "cross-site", "Content-Type": "application/json"}, `{"enabled":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("trusted write: %d %s", w.Code, w.Body.String())
	}
	if h := corsHeaders(w); h["Access-Control-Allow-Origin"] != ui || !strings.Contains(h["Access-Control-Expose-Headers"], "ETag") {
		t.Fatalf("trusted response headers: %v", h)
	}
	if w.Header().Get("Vary") != "Origin" {
		t.Errorf("Vary = %q", w.Header().Get("Vary"))
	}

	// Other origins are still refused.
	if w := do(r, "POST", "/_api/specs", map[string]string{"Origin": evil}, `{}`); w.Code != http.StatusForbidden {
		t.Fatalf("untrusted write: %d", w.Code)
	}
}

// Browsers do not apply CORS to WebSockets, and traces hold request headers
// and bodies.
func TestTraceStreamRefusesOtherOrigins(t *testing.T) {
	srv := httptest.NewServer(corsRouter(t, config.DefaultCORS(), false).Handler())
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_api/traces/stream"

	_, resp, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": {evil}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin: err %v, resp %v", err, resp)
	}
	conn, _, err := websocket.DefaultDialer.Dial(url, http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatalf("own origin: %v", err)
	}
	_ = conn.Close()
}

func TestAdminOriginsAllowed(t *testing.T) {
	a := newAdminOrigins(config.AdminCORSConfig{AllowedOrigins: []string{"https://ui.example.com"}})
	for _, tc := range []struct {
		site, origin string
		want         bool
	}{
		{"", "", true},
		{"same-origin", "http://localhost:5173", true},
		{"none", "", true},
		{"cross-site", evil, false},
		{"same-site", "https://a.example.com", false},
		{"cross-site", "https://ui.example.com", true},
		{"", "http://example.com", true},
		{"", evil, false},
		{"", "https://ui.example.com", true},
	} {
		req := httptest.NewRequest("GET", "/_api/traces/stream", nil)
		if tc.site != "" {
			req.Header.Set("Sec-Fetch-Site", tc.site)
		}
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if got := a.allowed(req); got != tc.want {
			t.Errorf("Sec-Fetch-Site %q, Origin %q: allowed = %v", tc.site, tc.origin, got)
		}
	}
}

// ── Mock traffic ──────────────────────────────────────────────────────────────

func TestMockCORSDefaultsAllowAnyOrigin(t *testing.T) {
	r := corsRouter(t, config.DefaultCORS(), false)

	w := do(r, "GET", "/m/items", map[string]string{"Origin": evil}, "")
	h := corsHeaders(w)
	if w.Code != http.StatusOK || h["Access-Control-Allow-Origin"] != "*" || h["Access-Control-Expose-Headers"] != "*" {
		t.Fatalf("GET: %d %v", w.Code, h)
	}

	// The preflight allows whatever headers the page asks for, such as the
	// session header.
	w = do(r, "OPTIONS", "/m/items", map[string]string{
		"Origin": evil, "Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "content-type,x-virtual-session-id",
	}, "")
	h = corsHeaders(w)
	if w.Code != http.StatusNoContent || h["Access-Control-Allow-Origin"] != "*" ||
		h["Access-Control-Allow-Headers"] != "content-type,x-virtual-session-id" ||
		!strings.Contains(h["Access-Control-Allow-Methods"], "POST") || h["Access-Control-Max-Age"] != "86400" {
		t.Fatalf("preflight: %d %v", w.Code, h)
	}
}

// An OPTIONS request that is not a preflight is an ordinary mock request.
func TestMockOptionsOperationIsServed(t *testing.T) {
	r := corsRouter(t, config.DefaultCORS(), false)
	w := do(r, "OPTIONS", "/m/items", nil, "")
	if w.Code != http.StatusOK || w.Body.String() != "mocked options" || w.Header().Get("Allow") != "GET, OPTIONS" {
		t.Fatalf("OPTIONS: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
}

func TestMockCORSOriginList(t *testing.T) {
	const app = "https://app.example.com"
	cfg := config.DefaultCORS()
	cfg.Mock.AllowedOrigins = []string{app}
	cfg.Mock.ExposedHeaders = []string{"X-Total-Count"}
	r := corsRouter(t, cfg, false)

	w := do(r, "GET", "/m/items", map[string]string{"Origin": app}, "")
	if h := corsHeaders(w); h["Access-Control-Allow-Origin"] != app || h["Access-Control-Expose-Headers"] != "X-Total-Count" || w.Header().Get("Vary") != "Origin" {
		t.Fatalf("listed origin: %v, Vary %q", h, w.Header().Get("Vary"))
	}
	w = do(r, "GET", "/m/items", map[string]string{"Origin": evil}, "")
	if h := corsHeaders(w); len(h) != 0 || w.Code != http.StatusOK {
		t.Fatalf("other origin: %d %v", w.Code, h)
	}
	w = do(r, "OPTIONS", "/m/items", map[string]string{"Origin": evil, "Access-Control-Request-Method": "GET"}, "")
	if h := corsHeaders(w); len(h) != 0 || w.Code != http.StatusNoContent {
		t.Fatalf("other origin's preflight: %d %v", w.Code, h)
	}
}

func TestMockCORSCredentialsEchoOrigin(t *testing.T) {
	cfg := config.DefaultCORS()
	cfg.Mock.AllowCredentials = true
	r := corsRouter(t, cfg, false)
	w := do(r, "GET", "/m/items", map[string]string{"Origin": evil}, "")
	if h := corsHeaders(w); h["Access-Control-Allow-Origin"] != evil || h["Access-Control-Allow-Credentials"] != "true" {
		t.Fatalf("credentials: %v", h)
	}
}

func TestMockCORSDisabled(t *testing.T) {
	cfg := config.DefaultCORS()
	cfg.Mock.Enabled = false
	r := corsRouter(t, cfg, false)
	if h := corsHeaders(do(r, "GET", "/m/items", map[string]string{"Origin": evil}, "")); len(h) != 0 {
		t.Fatalf("GET: %v", h)
	}
	// With CORS off, even a preflight goes to the mock.
	w := do(r, "OPTIONS", "/m/items", map[string]string{"Origin": evil, "Access-Control-Request-Method": "GET"}, "")
	if w.Body.String() != "mocked options" {
		t.Fatalf("preflight: %d %q", w.Code, w.Body.String())
	}
}

// Headless mode serves no admin API: /_api paths are mock traffic there.
func TestMockCORSHeadless(t *testing.T) {
	r := corsRouter(t, config.DefaultCORS(), true)
	if h := corsHeaders(do(r, "GET", "/_api/specs", map[string]string{"Origin": evil}, "")); h["Access-Control-Allow-Origin"] != "*" {
		t.Fatalf("/_api in headless: %v", h)
	}
	if h := corsHeaders(do(r, "GET", "/_health", map[string]string{"Origin": evil}, "")); len(h) != 0 {
		t.Fatalf("/_health in headless: %v", h)
	}
}
