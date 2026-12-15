package api

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/logging"
)

// adminOrigins keeps the admin API to the page it is served from, plus the
// origins in cors.admin.allowedOrigins.
//
// Leaving out CORS headers only stops other sites from reading responses. A
// page can still send a "simple" cross-site POST (a form, or fetch with
// text/plain), and the handlers decode JSON whatever the Content-Type says,
// so writes from another origin are refused outright with
// http.CrossOriginProtection.
type adminOrigins struct {
	protection *http.CrossOriginProtection
	trusted    map[string]bool
}

// refuse answers a cross-origin write.
func refuse(w http.ResponseWriter, r *http.Request) {
	logging.Logger("api.cors").Warn("Refused a cross-origin admin API request",
		"event", "admin_cross_origin_refused",
		"method", r.Method,
		"path", r.URL.Path,
		"origin", r.Header.Get("Origin"),
		"sec_fetch_site", r.Header.Get("Sec-Fetch-Site"),
	)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":"cross-origin request refused: the admin API answers only the page it is served from; add the origin to cors.admin.allowedOrigins to allow it"}`))
}

func newAdminOrigins(cfg config.AdminCORSConfig) *adminOrigins {
	a := &adminOrigins{protection: http.NewCrossOriginProtection(), trusted: map[string]bool{}}
	for _, origin := range cfg.AllowedOrigins {
		// The configuration was validated at startup; an origin that is
		// still refused here is logged and left out.
		if err := a.protection.AddTrustedOrigin(origin); err != nil {
			logging.Logger("api.cors").Warn("Ignoring an admin API origin",
				"event", "admin_origin_invalid", "origin", origin, "error", err)
			continue
		}
		a.trusted[origin] = true
	}
	return a
}

// allowed reports whether r comes from the admin page itself, from a trusted
// origin, or from no browser page at all (curl, scripts). It applies to every
// method, so it can guard a WebSocket handshake, which is a GET that CORS
// does not cover.
func (a *adminOrigins) allowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if a.trusted[origin] {
		return true
	}
	// Browsers that send Sec-Fetch-Site say exactly where the request is
	// from, even behind a proxy that rewrites Host.
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
	default:
		return false
	}
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// handle answers preflights, adds CORS headers for trusted origins and
// refuses writes from any other origin.
func (a *adminOrigins) handle(c *gin.Context) {
	origin := c.GetHeader("Origin")
	if a.trusted[origin] {
		h := c.Writer.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Add("Vary", "Origin")
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		// Writes send their base revision in If-Match and get the new one
		// back in ETag.
		h.Set("Access-Control-Allow-Headers", "Content-Type, Accept, If-Match")
		h.Set("Access-Control-Expose-Headers", "ETag, Content-Disposition")
		h.Set("Access-Control-Max-Age", "86400")
	}
	if c.Request.Method == http.MethodOptions {
		// No admin route answers OPTIONS; an untrusted preflight gets no
		// CORS headers, so the browser stops there.
		c.AbortWithStatus(http.StatusNoContent)
		return
	}
	if err := a.protection.Check(c.Request); err != nil {
		refuse(c.Writer, c.Request)
		c.Abort()
		return
	}
	c.Next()
}

// mockCORS sends the configured CORS headers on mock and proxy traffic.
type mockCORS struct {
	cfg       config.MockCORSConfig
	anyOrigin bool
	origins   map[string]bool
	methods   string
	headers   string
	exposed   string
	maxAge    string
}

func newMockCORS(cfg config.MockCORSConfig) *mockCORS {
	m := &mockCORS{
		cfg:     cfg,
		origins: map[string]bool{},
		methods: strings.Join(cfg.AllowedMethods, ", "),
		headers: strings.Join(cfg.AllowedHeaders, ", "),
		exposed: strings.Join(cfg.ExposedHeaders, ", "),
	}
	for _, o := range cfg.AllowedOrigins {
		if o == "*" {
			m.anyOrigin = true
		}
		m.origins[o] = true
	}
	if cfg.MaxAgeSeconds > 0 {
		m.maxAge = strconv.Itoa(cfg.MaxAgeSeconds)
	}
	return m
}

func (m *mockCORS) handle(c *gin.Context) {
	if !m.cfg.Enabled {
		c.Next()
		return
	}
	origin := c.GetHeader("Origin")
	// Only a real preflight is answered here: any other OPTIONS request
	// goes to the mock, so an OPTIONS operation can be mocked.
	preflight := c.Request.Method == http.MethodOptions && origin != "" &&
		c.GetHeader("Access-Control-Request-Method") != ""

	h := c.Writer.Header()
	switch {
	case m.anyOrigin && !m.cfg.AllowCredentials:
		h.Set("Access-Control-Allow-Origin", "*")
	case origin != "" && (m.anyOrigin || m.origins[origin]):
		// Credentials rule out "*": name the origin instead.
		h.Set("Access-Control-Allow-Origin", origin)
		h.Add("Vary", "Origin")
	default:
		// Not an allowed origin: no CORS headers, and the browser keeps the
		// response from the page.
		if preflight {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
		return
	}
	if m.cfg.AllowCredentials {
		h.Set("Access-Control-Allow-Credentials", "true")
	}

	if !preflight {
		if m.exposed != "" {
			h.Set("Access-Control-Expose-Headers", m.exposed)
		}
		c.Next()
		return
	}
	if m.methods != "" {
		h.Set("Access-Control-Allow-Methods", m.methods)
	}
	switch {
	case m.headers != "":
		h.Set("Access-Control-Allow-Headers", m.headers)
	case c.GetHeader("Access-Control-Request-Headers") != "":
		h.Set("Access-Control-Allow-Headers", c.GetHeader("Access-Control-Request-Headers"))
		h.Add("Vary", "Access-Control-Request-Headers")
	}
	if m.maxAge != "" {
		h.Set("Access-Control-Max-Age", m.maxAge)
	}
	c.AbortWithStatus(http.StatusNoContent)
}

// originPolicy picks the CORS rules for each request: the admin API's, none
// for go-virtual's own pages, and the mock rules for everything else.
func originPolicy(admin *adminOrigins, mock *mockCORS, headless bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		switch {
		case headless && (underPath(path, "/_health") || underPath(path, "/_prometheus")):
			// Headless serves no admin API, UI or docs: their paths are
			// mock traffic there.
			c.Next()
		case headless:
			mock.handle(c)
		case underPath(path, "/_api"):
			admin.handle(c)
		case underPath(path, "/_ui"), underPath(path, "/_docs"), underPath(path, "/_health"), underPath(path, "/_prometheus"),
			underPath(path, "/_mcp"): // the MCP handler checks Origin and its token itself
			c.Next()
		default:
			mock.handle(c)
		}
	}
}

// underPath reports whether path is prefix or below it.
func underPath(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}
