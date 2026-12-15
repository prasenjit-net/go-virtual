package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prasenjit/go-virtual/internal/catalog/catalogtest"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

var teapot = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })

func TestMountMCP(t *testing.T) {
	router := setupTestRouter(t)
	if router.Admin() == nil {
		t.Fatal("no admin service")
	}
	router.MountMCP(teapot)
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		r := httptest.NewRequest(method, "/_mcp", nil)
		r.Header.Set("Origin", "https://elsewhere.example")
		w := httptest.NewRecorder()
		router.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusTeapot {
			t.Errorf("%s /_mcp = %d", method, w.Code)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s /_mcp got mock CORS header %q", method, got)
		}
	}
}

func TestMountMCPHeadless(t *testing.T) {
	stor := catalogtest.NewStore(t)
	tracingSvc := tracing.NewService(100)
	router := NewRouter(RouterConfig{
		Catalog:        stor.Catalog(),
		StatsCollector: stats.NewCollector(),
		TracingService: tracingSvc,
		ProxyEngine:    proxy.NewEngine(stor.Catalog(), stats.NewCollector(), tracingSvc),
		Headless:       true,
	})
	router.MountMCP(teapot)
	w := httptest.NewRecorder()
	router.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/_mcp", nil))
	if w.Code == http.StatusTeapot {
		t.Fatal("headless router mounted /_mcp")
	}
}
