package api

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/prasenjit/go-virtual/internal/admin"
	"github.com/prasenjit/go-virtual/internal/ai"
	"github.com/prasenjit/go-virtual/internal/archive"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/config"
	"github.com/prasenjit/go-virtual/internal/logging"
	"github.com/prasenjit/go-virtual/internal/proxy"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/tracing"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// RouterConfig holds all dependencies and options for creating a Router.
type RouterConfig struct {
	Catalog           *catalog.Catalog
	StatsCollector    *stats.Collector
	TracingService    *tracing.Service
	ProxyEngine       *proxy.Engine
	GlobalStore       store.GlobalStoreBackend  // optional; nil = Phase 1 mode
	CollectionBackend store.CollectionBackend   // optional; nil disables collection admin endpoints
	SessionManager    store.SessionRegistry     // optional; nil = Phase 1 mode
	ArchiveManager    archive.ArchiveService    // optional; nil disables archive endpoints
	Branding          config.BrandingConfig
	Headless          bool
	CORS              config.CORSConfig // admin API origins and mock CORS headers
	ScriptTimeout     int           // ms; 0 = use default (100)
	AIGenerator       *ai.Generator // optional; nil = AI generation disabled
	StateService      *statemachine.Service // optional; nil disables the instance endpoints
}

// Router handles HTTP routing
type Router struct {
	engine         *gin.Engine
	tracingService *tracing.Service
	proxyEngine    *proxy.Engine
	handler        *Handler
	headless       bool
	adminOrigins   *adminOrigins
}

// NewRouter creates a new router from a RouterConfig.
func NewRouter(cfg RouterConfig) *Router {
	gin.SetMode(gin.ReleaseMode)

	r := &Router{
		engine:         gin.New(),
		tracingService: cfg.TracingService,
		proxyEngine:    cfg.ProxyEngine,
		headless:       cfg.Headless,
		adminOrigins:   newAdminOrigins(cfg.CORS.Admin),
	}

	// Create handler with all dependencies in one shot — no post-construction setters needed.
	r.handler = NewHandler(HandlerConfig{
		Catalog:           cfg.Catalog,
		StatsCollector:    cfg.StatsCollector,
		TracingService:    cfg.TracingService,
		ProxyEngine:       cfg.ProxyEngine,
		GlobalStore:       cfg.GlobalStore,
		CollectionBackend: cfg.CollectionBackend,
		SessionManager:    cfg.SessionManager,
		ArchiveManager:    cfg.ArchiveManager,
		Branding:          cfg.Branding,
		ScriptTimeout:     cfg.ScriptTimeout,
		AIGenerator:       cfg.AIGenerator,
		StateService:      cfg.StateService,
	})

	// Setup middleware
	r.engine.Use(logging.RecoveryMiddleware())
	r.engine.Use(originPolicy(r.adminOrigins, newMockCORS(cfg.CORS.Mock), cfg.Headless))
	r.engine.Use(logging.AccessMiddleware())

	// Setup routes
	r.setupRoutes()

	return r
}

// Admin returns the configuration facade the admin API writes through,
// for the MCP server to share.
func (r *Router) Admin() *admin.Service { return r.handler.admin }

// MountMCP serves h at /_mcp. Headless mode serves no admin surface, so
// there it does nothing.
func (r *Router) MountMCP(h http.Handler) {
	if r.headless || h == nil {
		return
	}
	r.engine.Any("/_mcp", gin.WrapH(h))
}

// setupRoutes configures all routes
func (r *Router) setupRoutes() {
	// Prometheus metrics endpoint — always available, even in headless mode.
	r.engine.GET("/_prometheus", gin.WrapH(promhttp.Handler()))

	// Dedicated health endpoint — always available, even in headless mode.
	r.engine.GET("/_health", r.handler.HealthCheck)

	if r.headless {
		// Headless mode: no admin API, no UI – proxy only
		r.engine.NoRoute(func(c *gin.Context) {
			r.proxyEngine.ServeHTTP(c.Writer, c.Request)
		})
		return
	}

	// Admin API routes
	api := r.engine.Group("/_api")
	{
		// Specs
		api.GET("/specs", r.handler.ListSpecs)
		api.POST("/specs", r.handler.CreateSpec)
		api.GET("/specs/:id", r.handler.GetSpec)
		api.PUT("/specs/:id", r.handler.UpdateSpec)
		api.DELETE("/specs/:id", r.handler.DeleteSpec)
		api.PUT("/specs/:id/enable", r.handler.EnableSpec)
		api.PUT("/specs/:id/disable", r.handler.DisableSpec)
		api.PUT("/specs/:id/tracing", r.handler.ToggleTracing)
		api.PUT("/specs/:id/example-fallback", r.handler.ToggleExampleFallback)
		api.PUT("/specs/:id/backend", r.handler.SetBackendURI)
		api.PUT("/specs/:id/mode", r.handler.SetSpecMode)
		api.GET("/specs/:id/mode-policy", r.handler.GetSpecModePolicy)
		api.PUT("/specs/:id/mode-policy", r.handler.UpdateSpecModePolicy)
		api.PUT("/specs/:id/proxy-mode", r.handler.ToggleProxyMode)
		api.POST("/specs/:id/reimport/preview", r.handler.PreviewReimport)
		api.POST("/specs/:id/reimport", r.handler.Reimport)
		api.GET("/specs/:id/orphans/:orphanId", r.handler.GetOrphan)
		api.POST("/specs/:id/orphans/:orphanId/reattach", r.handler.ReattachOrphan)
		api.DELETE("/specs/:id/orphans/:orphanId", r.handler.DeleteOrphan)
		api.GET("/ai-scenarios", r.handler.ListAIScenarios)
		api.POST("/ai-scenarios", r.handler.CreateAIScenario)
		api.PUT("/ai-scenarios/:scenarioId", r.handler.UpdateAIScenario)
		api.DELETE("/ai-scenarios/:scenarioId", r.handler.DeleteAIScenario)
		api.GET("/specs/:id/tags", r.handler.GetSpecTags)
		api.PUT("/specs/:id/tags", r.handler.UpdateSpecTags)

		// Operations
		api.GET("/specs/:id/operations", r.handler.ListOperations)
		api.GET("/operations/:id", r.handler.GetOperation)
		api.GET("/operations/:id/signature", r.handler.GetSignatureConfig)
		api.PUT("/operations/:id/signature", r.handler.UpdateSignatureConfig)
		api.GET("/operations/:id/spec-examples", r.handler.GetSpecExamples)

		// Response Configs
		api.GET("/operations/:id/responses", r.handler.ListResponseConfigs)
		api.POST("/operations/:id/responses", r.handler.CreateResponseConfig)
		api.POST("/operations/:id/ai-response", r.handler.GenerateAIResponse)
		api.POST("/scripts/ai-generate", r.handler.GenerateAIScript)
		api.GET("/ai/status", r.handler.GetAIStatus)
		api.GET("/responses/:id", r.handler.GetResponseConfig)
		api.PUT("/responses/:id", r.handler.UpdateResponseConfig)
		api.DELETE("/responses/:id", r.handler.DeleteResponseConfig)
		api.PUT("/responses/:id/priority", r.handler.UpdateResponsePriority)
		api.POST("/responses/:id/clone", r.handler.CloneResponseConfig)
		api.POST("/operations/:id/collection-responses/preview", r.handler.PreviewCollectionResponse)

		// Script bindings (per spec)
		api.GET("/specs/:id/scripts", r.handler.ListSpecScriptBindings)
		api.POST("/specs/:id/scripts", r.handler.CreateSpecScriptBinding)
		api.PUT("/specs/:id/scripts/reorder", r.handler.ReorderSpecScriptBindings)
		api.PUT("/specs/:id/scripts/:bindingId", r.handler.UpdateSpecScriptBinding)
		api.DELETE("/specs/:id/scripts/:bindingId", r.handler.DeleteSpecScriptBinding)

		// Script bindings (per operation)
		api.GET("/operations/:id/scripts", r.handler.ListScriptBindings)
		api.POST("/operations/:id/scripts", r.handler.CreateScriptBinding)
		api.PUT("/operations/:id/scripts/reorder", r.handler.ReorderScriptBindings)
		api.PUT("/operations/:id/scripts/:bindingId", r.handler.UpdateScriptBinding)
		api.DELETE("/operations/:id/scripts/:bindingId", r.handler.DeleteScriptBinding)

		// Script bindings (per response config)
		api.GET("/operations/:id/responses/:respId/scripts", r.handler.ListResponseScriptBindings)
		api.POST("/operations/:id/responses/:respId/scripts", r.handler.CreateResponseScriptBinding)
		api.PUT("/operations/:id/responses/:respId/scripts/reorder", r.handler.ReorderResponseScriptBindings)
		api.PUT("/operations/:id/responses/:respId/scripts/:bindingId", r.handler.UpdateResponseScriptBinding)
		api.DELETE("/operations/:id/responses/:respId/scripts/:bindingId", r.handler.DeleteResponseScriptBinding)

		// Collection mappings (per spec)
		api.GET("/specs/:id/mappings", r.handler.ListSpecCollectionMappings)
		api.POST("/specs/:id/mappings", r.handler.CreateSpecCollectionMapping)
		// Collection mappings (per operation)
		api.GET("/operations/:id/mappings", r.handler.ListOperationCollectionMappings)
		api.POST("/operations/:id/mappings", r.handler.CreateOperationCollectionMapping)
		// Collection mappings (per response config)
		api.GET("/operations/:id/responses/:respId/mappings", r.handler.ListCollectionMappings)
		api.POST("/operations/:id/responses/:respId/mappings", r.handler.CreateCollectionMapping)
		// Collection mapping CRUD
		api.GET("/mappings/:mappingId", r.handler.GetCollectionMapping)
		api.PUT("/mappings/:mappingId", r.handler.UpdateCollectionMapping)
		api.DELETE("/mappings/:mappingId", r.handler.DeleteCollectionMapping)

		// Validation rules (per spec)
		api.GET("/specs/:id/validations", r.handler.ListSpecValidations)
		api.POST("/specs/:id/validations", r.handler.CreateSpecValidation)
		// Validation rules (per operation)
		api.GET("/operations/:id/validations", r.handler.ListOperationValidations)
		api.POST("/operations/:id/validations", r.handler.CreateOperationValidation)
		// Validation rule CRUD
		api.GET("/validations/:id", r.handler.GetValidation)
		api.PUT("/validations/:id", r.handler.UpdateValidation)
		api.DELETE("/validations/:id", r.handler.DeleteValidation)

		// State machines (per spec), drafts, and their bindings
		api.GET("/specs/:id/state-machines", r.handler.ListSpecStateMachines)
		api.POST("/specs/:id/state-machines", r.handler.CreateStateMachine)
		api.POST("/state-machines/lint", r.handler.LintStateMachine)
		api.POST("/state-machines/simulate", r.handler.SimulateStateMachine)
		api.GET("/state-machines/:id", r.handler.GetStateMachine)
		api.PUT("/state-machines/:id", r.handler.UpdateStateMachine)
		api.DELETE("/state-machines/:id", r.handler.DeleteStateMachine)
		api.GET("/state-machines/:id/bindings", r.handler.ListMachineBindings)
		api.GET("/specs/:id/state-machine-bindings", r.handler.ListSpecStateBindings)
		api.POST("/specs/:id/state-machine-bindings", r.handler.CreateSpecStateBinding)
		api.GET("/operations/:id/state-machine-bindings", r.handler.ListOperationStateBindings)
		api.POST("/operations/:id/state-machine-bindings", r.handler.CreateOperationStateBinding)
		api.GET("/operations/:id/responses/:respId/state-machine-bindings", r.handler.ListResponseStateBindings)
		api.POST("/operations/:id/responses/:respId/state-machine-bindings", r.handler.CreateResponseStateBinding)
		api.GET("/state-machine-bindings/:id", r.handler.GetStateBinding)
		api.PUT("/state-machine-bindings/:id", r.handler.UpdateStateBinding)
		api.DELETE("/state-machine-bindings/:id", r.handler.DeleteStateBinding)
		// State machine instances, by machine ID or by spec and machine ID or name
		for _, root := range []string{"/state-machines/:id", "/specs/:id/state-machines/:machine"} {
			api.GET(root+"/summary", r.handler.StateInstanceSummary)
			api.GET(root+"/instances", r.handler.ListStateInstances)
			api.DELETE(root+"/instances", r.handler.DeleteStateInstances)
			api.GET(root+"/instances/:key", r.handler.GetStateInstance)
			api.PUT(root+"/instances/:key", r.handler.PutStateInstance)
			api.DELETE(root+"/instances/:key", r.handler.DeleteStateInstance)
			api.POST(root+"/instances/:key/events", r.handler.SendStateEvent)
		}

		// Mixed-order pipeline (scripts + validations + collections interleaved)
		api.GET("/specs/:id/pipeline", r.handler.ListSpecPipeline)
		api.PUT("/specs/:id/pipeline/reorder", r.handler.ReorderSpecPipeline)
		api.GET("/operations/:id/pipeline", r.handler.ListOperationPipeline)
		api.PUT("/operations/:id/pipeline/reorder", r.handler.ReorderOperationPipeline)
		api.GET("/responses/:id/pipeline", r.handler.ListResponsePipeline)
		api.PUT("/responses/:id/pipeline/reorder", r.handler.ReorderResponsePipeline)

		// Tags
		api.GET("/tags", r.handler.ListTags)
		api.POST("/tags", r.handler.CreateTag)
		api.PUT("/tags/:name", r.handler.UpdateTag)
		api.DELETE("/tags/:name", r.handler.DeleteTag)

		// Statistics
		api.GET("/stats", r.handler.GetGlobalStats)
		api.GET("/stats/stream", r.handler.StreamGlobalStats)
		api.GET("/stats/specs/:id", r.handler.GetSpecStats)
		api.GET("/stats/operations/:id", r.handler.GetOperationStats)
		api.POST("/stats/reset", r.handler.ResetStats)

		// Tracing
		api.GET("/traces", r.handler.ListTraces)
		api.GET("/traces/:id", r.handler.GetTrace)
		api.DELETE("/traces", r.handler.ClearTraces)

		// Routes info
		api.GET("/routes", r.handler.GetRoutes)

		// Health
		api.GET("/health", r.handler.HealthCheck)
		api.GET("/version", r.handler.Version)
		api.GET("/system/integrity", r.handler.GetIntegrity)
		api.GET("/branding", r.handler.GetBranding)

		// Condition helpers
		api.GET("/conditions/regex-patterns", r.handler.ListRegexPatterns)

		// Template validation
		api.POST("/templates/validate", r.handler.ValidateTemplate)

		// Scripts
		api.GET("/scripts", r.handler.ListScripts)
		api.POST("/scripts", r.handler.CreateScript)
		api.POST("/scripts/validate", r.handler.ValidateScript)
		api.POST("/scripts/test-source", r.handler.TestScriptSource)
		api.GET("/scripts/:id", r.handler.GetScript)
		api.PUT("/scripts/:id", r.handler.UpdateScript)
		api.DELETE("/scripts/:id", r.handler.DeleteScript)
		api.POST("/scripts/:id/test", r.handler.TestScript)

		// Global store (Phase 2)
		api.GET("/store", r.handler.ListStoreEntries)
		api.GET("/store/:key", r.handler.GetStoreEntry)
		api.PUT("/store/:key", r.handler.UpsertStoreEntry)
		api.DELETE("/store/:key", r.handler.DeleteStoreEntry)
		api.DELETE("/store", r.handler.ClearStore)

		// Named collections (backed by the global store)
		api.GET("/store/collections", r.handler.ListCollections)
		api.GET("/store/collections/:name", r.handler.GetCollection)
		api.POST("/store/collections/:name", r.handler.InsertCollectionDoc)
		api.PUT("/store/collections/:name/:index", r.handler.UpdateCollectionDoc)
		api.DELETE("/store/collections/:name/:index", r.handler.DeleteCollectionDoc)
		api.DELETE("/store/collections/:name", r.handler.ClearCollection)

		// Sessions (Phase 2)
		api.GET("/sessions", r.handler.ListSessions)
		api.GET("/sessions/:id", r.handler.GetSession)
		api.DELETE("/sessions/:id", r.handler.InvalidateSession)
		api.DELETE("/sessions", r.handler.InvalidateAllSessions)

		// Archives
		api.GET("/archives/info", r.handler.ArchiveInfo)
		api.GET("/archives/snapshot", r.handler.DownloadSnapshot)
		api.POST("/archives/snapshot/restore", r.handler.RestoreSnapshot)
		api.GET("/archives", r.handler.ListArchives)
		api.POST("/archives", r.handler.CreateArchive)
		api.POST("/archives/upload", r.handler.UploadArchive)
		api.GET("/archives/:id", r.handler.GetArchive)
		api.DELETE("/archives/:id", r.handler.DeleteArchive)
		api.GET("/archives/:id/download", r.handler.DownloadArchive)
		api.POST("/archives/:id/restore", r.handler.RestoreArchive)
	}

	// WebSocket for live tracing
	wsHandler := tracing.NewWebSocketHandler(r.tracingService, r.adminOrigins.allowed)
	r.engine.GET("/_api/traces/stream", gin.WrapH(wsHandler))
}

// ServeUIFromFS serves the UI from the filesystem (for development)
func (r *Router) ServeUIFromFS(dir string) {
	// Check if directory exists
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		// Directory doesn't exist, create a placeholder handler
		r.engine.GET("/_ui/*filepath", func(c *gin.Context) {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error":   "UI not built",
				"message": "Run 'make build-ui' or 'npm run build' in the ui directory",
			})
		})
		return
	}

	// Serve static files
	r.engine.Static("/_ui", dir)

	// Handle SPA routing - serve index.html for non-file requests
	r.engine.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path

		// If it's a UI route, serve index.html
		if strings.HasPrefix(path, "/_ui") {
			indexPath := filepath.Join(dir, "index.html")
			if _, err := os.Stat(indexPath); err == nil {
				c.File(indexPath)
				return
			}
		}

		// Otherwise, try the proxy
		r.proxyEngine.ServeHTTP(c.Writer, c.Request)
	})
}

// ServeEmbeddedUI serves the UI from embedded files (for production)
func (r *Router) ServeEmbeddedUI(uiFS fs.FS) {
	// Serve embedded static files
	staticServer := http.FileServer(http.FS(uiFS))

	r.engine.GET("/_ui/*filepath", func(c *gin.Context) {
		// Remove /_ui prefix for file serving
		path := strings.TrimPrefix(c.Param("filepath"), "/")

		// Check if file exists
		if f, err := uiFS.Open(path); err == nil {
			f.Close()
			http.StripPrefix("/_ui", staticServer).ServeHTTP(c.Writer, c.Request)
			return
		}

		// For SPA, serve index.html for non-existent paths
		if f, err := uiFS.Open("index.html"); err == nil {
			defer f.Close()
			c.Header("Content-Type", "text/html")
			data, _ := fs.ReadFile(uiFS, "index.html")
			c.Data(http.StatusOK, "text/html", data)
			return
		}

		c.Status(http.StatusNotFound)
	})

	// Handle redirect from /_ui to /_ui/
	r.engine.GET("/_ui", func(c *gin.Context) {
		c.Redirect(http.StatusMovedPermanently, "/_ui/")
	})

	// Setup NoRoute handler for proxy
	r.engine.NoRoute(func(c *gin.Context) {
		r.proxyEngine.ServeHTTP(c.Writer, c.Request)
	})
}

// ServeDocsFromFS serves the documentation from the filesystem (for development)
func (r *Router) ServeDocsFromFS(dir string) {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		r.engine.GET("/_docs/*filepath", func(c *gin.Context) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "docs not found"})
		})
		return
	}

	r.engine.Static("/_docs", dir)

	r.engine.GET("/_docs", func(c *gin.Context) {
		c.Redirect(http.StatusMovedPermanently, "/_docs/")
	})
}

// ServeEmbeddedDocs serves the documentation from embedded files (for production)
func (r *Router) ServeEmbeddedDocs(docsFS fs.FS) {
	staticServer := http.FileServer(http.FS(docsFS))

	r.engine.GET("/_docs/*filepath", func(c *gin.Context) {
		path := strings.TrimPrefix(c.Param("filepath"), "/")
		if path == "" {
			path = "index.html"
		}

		if f, err := docsFS.Open(path); err == nil {
			f.Close()
			http.StripPrefix("/_docs", staticServer).ServeHTTP(c.Writer, c.Request)
			return
		}

		c.Status(http.StatusNotFound)
	})

	r.engine.GET("/_docs", func(c *gin.Context) {
		c.Redirect(http.StatusMovedPermanently, "/_docs/")
	})
}

// Handler returns the http.Handler
func (r *Router) Handler() http.Handler {
	return r.engine
}
