// Package mcp serves go-virtual's configuration to LLM agents over the
// Model Context Protocol (Streamable HTTP at /_mcp). Tools are shaped
// around tasks, not one per admin route, and call internal/admin, the same
// logic the admin REST API uses.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/logging"
	"github.com/prasenjit/go-virtual/internal/metrics"
	"github.com/prasenjit/go-virtual/internal/storage"
	"github.com/prasenjit/go-virtual/internal/tracing"
	"github.com/prasenjit/go-virtual/internal/version"
)

// Options configures the MCP server.
type Options struct {
	Admin   *admin.Service
	Tracing *tracing.Service
	// Docs is the docs folder (docs/*.html) the guides are made from. Nil
	// serves the MCP prefaces only.
	Docs fs.FS
	// ReadOnly registers only the read tools. A read-only catalog implies it.
	ReadOnly bool
	// AllowProxyRequests lets send_test_request reach real backends.
	AllowProxyRequests bool
}

// server holds what the tool handlers need.
type server struct {
	opts   Options
	admin  *admin.Service
	logger *slog.Logger
	sdk    *sdk.Server
}

// NewServer returns the MCP server with its tools, guides and prompts.
func NewServer(opts Options) *sdk.Server {
	readOnly := opts.ReadOnly || opts.Admin.Catalog().ReadOnly()
	s := &server{
		opts:   opts,
		admin:  opts.Admin,
		logger: logging.Logger("mcp"),
	}
	s.sdk = sdk.NewServer(&sdk.Implementation{
		Name:    "go-virtual",
		Title:   "go-virtual API virtualisation",
		Version: version.Get().Version,
	}, &sdk.ServerOptions{
		Instructions: instructions(readOnly),
		Capabilities: &sdk.ServerCapabilities{},
	})
	s.addReadTools()
	s.addConfigReadTool()
	s.addGuides()
	if !readOnly {
		s.addWriteTools()
		s.addPipelineTools()
		s.addAssetTools()
		s.addChangeTools()
		s.addPrompts()
	}
	s.addTestTools()
	s.addVerifyTools()
	return s.sdk
}

var (
	yes = true
	no  = false
)

// toolSpec is a tool's metadata.
type toolSpec struct {
	name        string
	title       string
	description string
	readOnly    bool
	destructive bool
	idempotent  bool
	openWorld   bool
	schema      *jsonschema.Schema
}

// addTool registers fn as a tool with logging, metrics and error text the
// model can act on.
func addTool[In any](s *server, t toolSpec, fn func(ctx context.Context, in In) (any, error)) {
	ann := &sdk.ToolAnnotations{
		Title:          t.title,
		ReadOnlyHint:   t.readOnly,
		IdempotentHint: t.idempotent || t.readOnly,
		OpenWorldHint:  &no,
	}
	if !t.readOnly {
		if t.destructive {
			ann.DestructiveHint = &yes
		} else {
			ann.DestructiveHint = &no
		}
	}
	if t.openWorld {
		ann.OpenWorldHint = &yes
	}
	schema := t.schema
	if schema == nil {
		schema = inputSchema[In](nil)
	}
	tool := &sdk.Tool{
		Name:        t.name,
		Title:       t.title,
		Description: t.description,
		Annotations: ann,
		InputSchema: schema,
	}
	sdk.AddTool(s.sdk, tool, func(ctx context.Context, _ *sdk.CallToolRequest, in In) (*sdk.CallToolResult, any, error) {
		start := time.Now()
		out, err := fn(ctx, in)
		result := "ok"
		if err != nil {
			result = errorClass(err)
		}
		metrics.MCPToolCallsTotal.WithLabelValues(t.name, result).Inc()
		metrics.MCPToolDurationSeconds.WithLabelValues(t.name).Observe(time.Since(start).Seconds())
		// Arguments are not logged: they can hold spec content and scripts.
		s.logger.Info("MCP tool call", "event", "mcp_tool", "tool", t.name,
			"result", result, "duration_ms", time.Since(start).Milliseconds())
		if err != nil {
			return nil, nil, errors.New(toolErrorText(err))
		}
		if res, ok := out.(*sdk.CallToolResult); ok {
			return res, nil, nil // plain text, such as a guide
		}
		return nil, out, nil
	})
}

// errorClass is the metrics label for err.
func errorClass(err error) string {
	var nf *admin.NotFoundError
	var inv *admin.InvalidError
	var ce *admin.CompileError
	var pc *admin.PlanChangedError
	switch {
	case errors.As(err, &nf), errors.Is(err, catalog.ErrNotFound):
		return "not_found"
	case errors.As(err, &inv), errors.As(err, &ce), errors.Is(err, catalog.ErrInvalid):
		return "invalid"
	case errors.As(err, &pc), errors.Is(err, catalog.ErrConflict):
		return "conflict"
	case errors.Is(err, catalog.ErrReadOnly):
		return "read_only"
	}
	return "error"
}

// toolErrorText says what went wrong and what to do next.
func toolErrorText(err error) string {
	var nf *admin.NotFoundError
	var inv *admin.InvalidError
	var ce *admin.CompileError
	var pc *admin.PlanChangedError
	var rc *storage.RevisionConflict
	switch {
	case errors.As(err, &nf):
		return nf.Msg + ". Look up IDs with get_overview, get_spec or get_operation."
	case errors.As(err, &ce):
		return "The script does not compile: " + ce.Msg + ". Nothing was stored; fix the source (test_script runs a draft)."
	case errors.As(err, &pc):
		p := pc.Preview
		return fmt.Sprintf("The plan changed since your preview; nothing was applied. The plan now: %+v, planHash %s, spec rev %d. Review it with preview_spec_update, then apply with that planHash and rev.", p.Summary, p.PlanHash, p.Rev)
	case errors.As(err, &inv) && inv.Problems != nil:
		return "Refused: " + inv.Msg + "\nProblems: " + problemsText(inv.Problems)
	case errors.As(err, &inv) && len(inv.Fields) > 0:
		return "Refused:\n- " + strings.Join(inv.Fields, "\n- ")
	case errors.As(err, &inv):
		return "Refused: " + inv.Msg
	case errors.As(err, &rc) && rc.Found >= 0 && rc.Expected > 0:
		return fmt.Sprintf("%s %s was changed since you read it (your rev %d, current rev %d). Read it again, then retry with rev %d.", rc.Ref.Kind, rc.Ref.ID, rc.Expected, rc.Found, rc.Found)
	case errors.As(err, &rc):
		return "Conflict: " + strings.TrimPrefix(rc.Error(), catalog.ErrConflict.Error()+": ") + ". Read the record again, then retry."
	case errors.Is(err, catalog.ErrConflict):
		return "Conflict: " + strings.TrimPrefix(err.Error(), catalog.ErrConflict.Error()+": ") + ". Read the record again, then retry."
	case errors.Is(err, catalog.ErrReadOnly):
		return "The configuration is read-only on this server; nothing was changed."
	case errors.Is(err, catalog.ErrNotFound):
		return strings.TrimPrefix(err.Error(), "catalog: ") + ". Look up IDs with get_overview, get_spec or get_operation."
	case errors.Is(err, catalog.ErrInvalid):
		return "Refused: " + strings.TrimPrefix(err.Error(), "catalog: invalid: ")
	}
	return err.Error()
}

// problemsText renders a structured problem list for the model.
func problemsText(problems any) string {
	b, err := json.Marshal(problems)
	if err != nil {
		return fmt.Sprint(problems)
	}
	return string(b)
}

// withWarnings is a write tool's result: the stored record and anything
// that looks wrong about it.
type withWarnings struct {
	Record   any      `json:"record"`
	Warnings []string `json:"warnings,omitempty"`
}
