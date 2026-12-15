package mcp

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prasenjit/go-virtual/internal/logging"
)

// MaxRequestBytes caps an MCP request body: a spec's content travels in
// one, so it is larger than the SDK's default.
const MaxRequestBytes = 16 << 20

// HTTPOptions guards the endpoint.
type HTTPOptions struct {
	// Token is the bearer token every request must send. Required.
	Token string
	// AllowedOrigins are browser origins let in besides the server's own.
	AllowedOrigins []string
}

// Handler serves srv over Streamable HTTP, stateless, behind the token and
// Origin checks.
func Handler(srv *sdk.Server, opts HTTPOptions) http.Handler {
	inner := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, &sdk.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: MaxRequestBytes,
	})
	allowed := map[string]bool{}
	for _, o := range opts.AllowedOrigins {
		allowed[strings.TrimRight(o, "/")] = true
	}
	token := []byte(opts.Token)
	logger := logging.Logger("mcp.http")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !allowed[origin] && !sameOrigin(origin, r.Host) {
			// DNS rebinding and cross-site pages: the MCP spec requires
			// servers to check Origin.
			logger.Warn("Refused an MCP request from another origin", "event", "mcp_origin_refused", "origin", origin)
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(token) == 0 || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), token) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="go-virtual MCP"`)
			http.Error(w, "missing or wrong bearer token", http.StatusUnauthorized)
			return
		}
		inner.ServeHTTP(w, r)
	})
}

// sameOrigin reports whether origin names host, the server's own address.
func sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, host)
}
