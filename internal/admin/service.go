// Package admin holds the configuration writes that the admin REST API and
// the MCP server share. Methods take typed input and a revision (0 = not
// checked) and return models or the errors in errors.go; they know nothing
// about HTTP. The catalog does validation, references, cascades and
// revision checks; this package adds what the catalog does not: parsing
// spec content, defaults, mode policy rules and cross-checks that need
// other services.
package admin

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/ai"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/collectionresponse"
	"github.com/prasenjit/go-virtual/internal/parser"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/template"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

// Config holds the Service's dependencies. Only Catalog is required.
type Config struct {
	Catalog *catalog.Catalog
	// CollectionResponses checks collection responses against the spec.
	// Nil refuses collection responses.
	CollectionResponses *collectionresponse.Service
	// AI is the configured AI generator. Nil refuses AI mode.
	AI *ai.Generator
	// Tracing has a deleted spec's traces cleared. Nil skips that.
	Tracing *tracing.Service
	// Proxy serves SendTestRequest. Nil refuses test requests.
	Proxy *proxy.Engine
	// Scripts compiles and tests scripts. Nil refuses script source and
	// script tests.
	Scripts *scripting.ScriptEngine
}

// Service makes configuration changes through the catalog.
type Service struct {
	cat      *catalog.Catalog
	parser   *parser.Parser
	collResp *collectionresponse.Service
	ai       *ai.Generator
	tracing  *tracing.Service
	proxy    *proxy.Engine
	scripts  *scripting.ScriptEngine
	tmpl     *template.Engine
}

// New returns a Service for cfg.
func New(cfg Config) *Service {
	return &Service{
		cat:      cfg.Catalog,
		parser:   parser.NewParser(),
		collResp: cfg.CollectionResponses,
		ai:       cfg.AI,
		tracing:  cfg.Tracing,
		proxy:    cfg.Proxy,
		scripts:  cfg.Scripts,
		tmpl:     template.NewEngine(),
	}
}

// Catalog returns the catalog the Service writes to.
func (s *Service) Catalog() *catalog.Catalog { return s.cat }

// View returns the catalog's current snapshot.
func (s *Service) View() catalog.Reader { return s.cat.View() }

// NewID returns a unique record ID: a timestamp for readability plus 64
// random bits, so IDs created in the same second never collide.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return time.Now().Format("20060102150405") + "-" + hex.EncodeToString(b[:])
}

// NormalizeTag returns a lower-cased, trimmed tag name.
func NormalizeTag(tag string) string {
	return strings.ToLower(strings.TrimSpace(tag))
}
