package proxy

import (
	"context"
	"errors"
	"sync"

	"github.com/prasenjit/go-virtual/internal/models"
)

// errProxyBlocked is the error a test request gets instead of being
// forwarded to a backend.
var errProxyBlocked = errors.New("proxy disabled for test requests")

// ProxyBlockedReason is the ProxySkippedReason a captured trace carries
// when a test request was not forwarded.
const ProxyBlockedReason = "proxy disabled for MCP test requests (mcp.allowProxyRequests is off)"

type captureKey struct{}

// TraceCapture collects the trace of one request whatever the spec's
// tracing setting. A captured request on an untraced spec is not added to
// the trace list.
type TraceCapture struct {
	blockProxy bool

	mu        sync.Mutex
	trace     *models.Trace
	unmatched bool
}

// WithTraceCapture returns a context whose request the engine traces into
// the returned capture. With blockProxy, a request that would be forwarded
// to a backend is answered with 502 instead.
func WithTraceCapture(ctx context.Context, blockProxy bool) (context.Context, *TraceCapture) {
	c := &TraceCapture{blockProxy: blockProxy}
	return context.WithValue(ctx, captureKey{}, c), c
}

// Trace returns the captured trace, or nil when none was made.
func (c *TraceCapture) Trace() *models.Trace {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.trace
}

// Unmatched reports whether the request matched no operation.
func (c *TraceCapture) Unmatched() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unmatched
}

func (c *TraceCapture) set(tr *models.Trace, unmatched bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.trace = tr
	c.unmatched = unmatched
}

func captureFrom(ctx context.Context) *TraceCapture {
	c, _ := ctx.Value(captureKey{}).(*TraceCapture)
	return c
}

// traced reports whether a request to spec gets a trace: the spec is
// traced, or the request is captured.
func traced(ctx context.Context, spec *models.Spec) bool {
	return spec.Tracing || captureFrom(ctx) != nil
}

// proxyBlocked reports whether a request must not be forwarded.
func proxyBlocked(ctx context.Context) bool {
	c := captureFrom(ctx)
	return c != nil && c.blockProxy
}
