package api

import (
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/ai"
	"github.com/prasenjit/go-virtual/internal/archive"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/collectionresponse"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/parser"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/template"
	"github.com/prasenjit/go-virtual/internal/tracing"
)

// HandlerConfig holds all dependencies for the API handler.
type HandlerConfig struct {
	Catalog           *catalog.Catalog
	StatsCollector    *stats.Collector
	TracingService    *tracing.Service
	ProxyEngine       *proxy.Engine
	GlobalStore       store.GlobalStoreBackend // optional; nil = Phase 1 mode
	CollectionBackend store.CollectionBackend  // optional; nil disables collection admin endpoints
	SessionManager    store.SessionRegistry    // optional; nil = Phase 1 mode
	ArchiveManager    archive.ArchiveService   // optional; nil disables archive endpoints
	Branding          config.BrandingConfig
	ScriptTimeout     int                   // ms; 0 = use default (100)
	AIGenerator       *ai.Generator         // optional; nil = AI generation disabled
	StateService      *statemachine.Service // optional; nil disables the instance endpoints
}

// Handler handles API requests
type Handler struct {
	cat               *catalog.Catalog
	admin             *admin.Service
	statsCollector    *stats.Collector
	tracingService    *tracing.Service
	proxyEngine       *proxy.Engine
	parser            *parser.Parser
	templateEngine    *template.Engine
	scriptEngine      *scripting.ScriptEngine
	globalStore       store.GlobalStoreBackend
	collectionBackend store.CollectionBackend
	collResponseSvc   *collectionresponse.Service // nil when collectionBackend is nil
	sessionManager    store.SessionRegistry
	archiveManager    archive.ArchiveService
	branding          config.BrandingConfig
	aiGenerator       *ai.Generator
	stateService      *statemachine.Service
}

// NewHandler creates a fully-initialised Handler from a HandlerConfig.
func NewHandler(cfg HandlerConfig) *Handler {
	timeout := cfg.ScriptTimeout
	if timeout <= 0 {
		timeout = 100
	}
	b := cfg.Branding
	if b.AppTitle == "" {
		b.AppTitle = "go-virtual"
	}
	if b.AppSubtitle == "" {
		b.AppSubtitle = "API Mock & Virtualization"
	}
	h := &Handler{
		cat:               cfg.Catalog,
		statsCollector:    cfg.StatsCollector,
		tracingService:    cfg.TracingService,
		proxyEngine:       cfg.ProxyEngine,
		globalStore:       cfg.GlobalStore,
		collectionBackend: cfg.CollectionBackend,
		sessionManager:    cfg.SessionManager,
		archiveManager:    cfg.ArchiveManager,
		branding:          b,
		aiGenerator:       cfg.AIGenerator,
		stateService:      cfg.StateService,
		parser:            parser.NewParser(),
		templateEngine:    template.NewEngine(),
		scriptEngine:      scripting.NewScriptEngine(timeout),
	}
	if cfg.GlobalStore != nil {
		h.scriptEngine.SetGlobalStore(cfg.GlobalStore)
	}
	if cfg.CollectionBackend != nil {
		h.collResponseSvc = collectionresponse.NewService(cfg.CollectionBackend)
	}
	h.admin = admin.New(admin.Config{
		Catalog:             cfg.Catalog,
		CollectionResponses: h.collResponseSvc,
		AI:                  cfg.AIGenerator,
		Tracing:             cfg.TracingService,
		Proxy:               cfg.ProxyEngine,
		Scripts:             h.scriptEngine,
	})
	return h
}

// ── Shared helpers ───────────────────────────────────────────────────────────

func generateID() string { return admin.NewID() }

func normalizeTag(tag string) string { return admin.NormalizeTag(tag) }
