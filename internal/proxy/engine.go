package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"hash"
	"hash/fnv"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prasenjit/go-virtual/internal/ai"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/collection"
	"github.com/prasenjit/go-virtual/internal/collectionresponse"
	"github.com/prasenjit/go-virtual/internal/condition"
	"github.com/prasenjit/go-virtual/internal/contract"
	"github.com/prasenjit/go-virtual/internal/logging"
	"github.com/prasenjit/go-virtual/internal/metrics"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/parser"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/stats"
	"github.com/prasenjit/go-virtual/internal/store"
	"github.com/prasenjit/go-virtual/internal/template"
	"github.com/prasenjit/go-virtual/internal/tracing"
	"github.com/prasenjit/go-virtual/internal/validation"
)

// Engine handles proxying requests to virtual API endpoints
type Engine struct {
	cat                 *catalog.Catalog
	stopRouteSync       func()
	collectionBackend   store.CollectionBackend
	statsCollector      *stats.Collector
	tracingService      *tracing.Service
	contract            *contract.Checker // checks traced requests and responses against the spec
	condEvaluator       *condition.Evaluator
	templateEngine      *template.Engine
	scriptEngine        *scripting.ScriptEngine
	collectionExecutor  *collection.Executor
	collResponseService *collectionresponse.Service // nil until SetCollectionBackend is called
	sessionManager      store.SessionRegistry       // nil when Phase 2 is not configured
	stateService        *statemachine.Service       // nil: state machine bindings do not run
	sessionHeaderName   string
	recorder            *Recorder
	aiGenerator         *ai.Generator
	mu                  sync.RWMutex
	warningMu           sync.Mutex
	runtimeWarnings     map[string]struct{}
	routes              map[string][]*route // method -> routes
}

// route represents a registered route. Entries in the routing table hold the
// spec and operation of the view they were built from; ServeHTTP resolves a
// matched entry again against the request's own view (see resolveRoute).
type route struct {
	spec      *models.Spec
	operation *models.Operation
	pattern   *regexp.Regexp
	paramKeys []string
}

// NewEngine creates a new proxy engine serving the configuration in cat.
// Routes are rebuilt whenever a change to cat touches a spec, whether it was
// made in this process or arrived from another one, so writes are served from
// the next request on.
// An optional scriptTimeoutMs parameter overrides the default script execution timeout (100ms).
func NewEngine(cat *catalog.Catalog, statsCollector *stats.Collector, tracingService *tracing.Service, scriptTimeoutMs ...int) *Engine {
	timeoutMs := 100
	if len(scriptTimeoutMs) > 0 && scriptTimeoutMs[0] > 0 {
		timeoutMs = scriptTimeoutMs[0]
	}

	e := &Engine{
		cat:             cat,
		statsCollector:  statsCollector,
		tracingService:  tracingService,
		contract:        contract.NewChecker(),
		condEvaluator:   condition.NewEvaluator(),
		templateEngine:  template.NewEngine(),
		scriptEngine:    scripting.NewScriptEngine(timeoutMs),
		recorder:        NewRecorder(cat),
		runtimeWarnings: make(map[string]struct{}),
		routes:          make(map[string][]*route),
	}

	// Rebuild routes on every spec change. Listeners run after the change is
	// published and before Update returns, so the view below includes it.
	e.stopRouteSync = cat.OnChange(func(cs catalog.ChangeSet) {
		if cs.Touches(models.KindSpec) {
			e.rebuildRoutes(cat.View())
		}
	})
	e.rebuildRoutes(cat.View())

	return e
}

// Close stops the engine from following catalog changes.
func (e *Engine) Close() {
	e.stopRouteSync()
}

// SetSessionManager attaches a SessionManager to the engine, enabling Phase 2
// session tracking. headerName is the HTTP header used to identify sessions.
func (e *Engine) SetSessionManager(sm store.SessionRegistry, headerName string) {
	e.sessionManager = sm
	e.sessionHeaderName = headerName
}

// SessionHeaderName returns the header that carries the session ID, or ""
// when sessions are off.
func (e *Engine) SessionHeaderName() string { return e.sessionHeaderName }

// SetCollectionBackend wires the CollectionBackend into the engine, enabling
// collection mappings and store.collection() in scripts.
func (e *Engine) SetCollectionBackend(cb store.CollectionBackend) {
	e.collectionBackend = cb
	e.collectionExecutor = collection.NewExecutor(cb)
	e.collResponseService = collectionresponse.NewService(cb)
	e.scriptEngine.SetCollectionBackend(cb)
}

// SetProxyHTTPClient replaces the HTTP client used by the proxy recorder for
// backend requests. Use proxy.BuildClient to construct a client with mTLS or
// custom CA settings from a ClientConfig.
func (e *Engine) SetProxyHTTPClient(client *http.Client) {
	e.recorder.SetHTTPClient(client)
}

// SetAIGenerator attaches the runtime AI generator used for AI fallback mode.
func (e *Engine) SetAIGenerator(generator *ai.Generator) {
	e.aiGenerator = generator
	e.resetRuntimeWarnings()
}

// rebuildRoutes replaces the routing table with the enabled specs in view.
func (e *Engine) rebuildRoutes(view catalog.Reader) {
	logger := logging.Logger("proxy.routes")
	routes := make(map[string][]*route)
	enabled := 0
	traced := map[string]bool{}
	for _, spec := range view.Specs() {
		if !spec.Enabled {
			continue
		}
		if spec.Tracing {
			traced[spec.ID] = true
		}
		enabled++
		ops := view.Operations(spec.ID)
		logger.Debug("Loaded operations for enabled spec",
			"event", "routes_reload_spec_loaded",
			"spec_id", spec.ID,
			"spec_name", spec.Name,
			"operation_count", len(ops),
		)
		for _, op := range ops {
			r := &route{spec: spec, operation: op}
			r.pattern, r.paramKeys = buildPathPattern(spec.BasePath, op.Path)
			routes[op.Method] = append(routes[op.Method], r)
		}
	}

	// Sort routes by specificity (more specific patterns first)
	for method := range routes {
		sortRoutes(routes[method])
	}

	e.mu.Lock()
	e.routes = routes
	e.mu.Unlock()
	e.resetRuntimeWarnings()

	// Update active-specs gauge
	metrics.ActiveSpecsTotal.Set(float64(enabled))
	// Loaded documents of specs no longer traced are not needed.
	e.contract.Forget(traced)
	logger.Info("Reloaded proxy routes",
		"event", "routes_reloaded",
		"enabled_specs", enabled,
		"registered_methods", len(routes),
	)
}

// resolveRoute returns hit with its spec and operation taken from view, or
// nil when view no longer has them (the request raced a change to the spec).
func resolveRoute(view catalog.Reader, hit *route) *route {
	if hit == nil {
		return nil
	}
	spec, ok := view.Spec(hit.spec.ID)
	if !ok || !spec.Enabled {
		return nil
	}
	op, ok := view.Operation(hit.operation.ID)
	if !ok {
		return nil
	}
	return &route{spec: spec, operation: op, pattern: hit.pattern, paramKeys: hit.paramKeys}
}

// buildPathPattern converts an OpenAPI path pattern to a regex
func buildPathPattern(basePath, pathPattern string) (*regexp.Regexp, []string) {
	fullPath := path.Join(basePath, pathPattern)

	var paramKeys []string

	// Escape special regex characters except for path parameters
	escaped := regexp.QuoteMeta(fullPath)

	// Replace escaped path parameters {param} with capture groups
	paramPattern := regexp.MustCompile(`\\{([^}]+)\\}`)
	result := paramPattern.ReplaceAllStringFunc(escaped, func(match string) string {
		// Extract parameter name
		paramName := match[2 : len(match)-2] // Remove \{ and \}
		paramKeys = append(paramKeys, paramName)
		return `([^/]+)`
	})

	// Anchor the pattern
	result = "^" + result + "$"

	pattern, _ := regexp.Compile(result)
	return pattern, paramKeys
}

// sortRoutes sorts routes by specificity (routes without parameters come first)
func sortRoutes(routes []*route) {
	sort.Slice(routes, func(i, j int) bool {
		// Count parameters in each route
		iParams := len(routes[i].paramKeys)
		jParams := len(routes[j].paramKeys)

		// Fewer parameters = more specific
		if iParams != jParams {
			return iParams < jParams
		}

		// Same number of params, sort by path length (longer = more specific)
		if len(routes[i].operation.Path) != len(routes[j].operation.Path) {
			return len(routes[i].operation.Path) > len(routes[j].operation.Path)
		}
		return routes[i].operation.ID < routes[j].operation.ID
	})
}

// Handler returns an http.Handler for the proxy engine
func (e *Engine) Handler() http.Handler {
	return http.HandlerFunc(e.ServeHTTP)
}

// ServeHTTP handles incoming requests using a 10-step pipeline:
// ① Operation matching  ② Initialisation  ③ Recorded response check
// ④ Scripts  ⑤ Proxy  ⑥ Validations  ⑦ Configured response matching
// ⑧ AI fallback  ⑨ Spec example fallback  ⑩ 404
func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()
	reqLogger := logging.Logger("proxy.request").With(
		"method", r.Method,
		"path", r.URL.Path,
		"query", r.URL.RawQuery,
	)
	reqLogger.Debug("Received proxy request", "event", "proxy_request_received")

	// Read request body early for tracing (we need it even for unmatched requests)
	var requestBody string
	if r.Body != nil {
		bodyBytes, _ := io.ReadAll(r.Body)
		requestBody = string(bodyBytes)
	}

	// The request reads all of its configuration from this one view.
	view := e.cat.View()

	// ① Operation matching
	e.mu.RLock()
	hit, pathParams := e.matchRoute(r.Method, r.URL.Path)
	e.mu.RUnlock()
	matchedRoute := resolveRoute(view, hit)

	if matchedRoute == nil {
		reqLogger.Info("No route matched incoming request", "event", "proxy_route_unmatched")
		e.recordUnmatchedTrace(view, r, requestBody, startTime)
		metrics.UnmatchedRequestsTotal.Inc()
		http.NotFound(w, r)
		return
	}
	reqLogger = reqLogger.With(
		"spec_id", matchedRoute.spec.ID,
		"spec_name", matchedRoute.spec.Name,
		"operation_id", matchedRoute.operation.ID,
		"operation_path", matchedRoute.operation.Path,
	)
	// State machine results travel with the request, so every later step
	// and every trace written for it can reach them.
	smRun := newMachineRun()
	r = r.WithContext(withMachineRun(r.Context(), smRun))
	reqLogger.Debug("Matched proxy route",
		"event", "proxy_route_matched",
		"path_params", pathParams,
	)

	// ② Initialisation: signature, session
	effectiveSignatureConfig := ResolveSignatureConfig(matchedRoute.spec, matchedRoute.operation)
	signature := ComputeSignature(
		pathParams,
		r.URL.Query(),
		r.Header,
		requestBody,
		effectiveSignatureConfig,
	)
	reqLogger = reqLogger.With("signature", signature)

	// Session creation rules:
	//   1. Session header sent + session exists        → reuse, echo ID in response
	//   2. Session header sent + session not found     → create with that ID, echo in response
	//   3. No session header + store op in script      → create new UUID session, echo in response
	//   4. No session header + no store op             → no session, no header sent
	var sess store.SessionState
	var sessionIsNew bool
	var lazySession *store.LazySession

	if e.sessionManager != nil {
		rawSessionID := r.Header.Get(e.sessionHeaderName)
		if rawSessionID != "" {
			var sessErr error
			sess, sessionIsNew, sessErr = e.sessionManager.GetOrCreate(rawSessionID)
			if sessErr != nil {
				reqLogger.Error("Failed to resolve request session",
					"event", "session_resolve_failed",
					"header_name", e.sessionHeaderName,
					"error", sessErr,
				)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error": "Failed to resolve session"}`))
				return
			}
			sessionInfo := sess.Info(false)
			w.Header().Set(e.sessionHeaderName, sessionInfo.ID)
			reqLogger.Debug("Resolved request session",
				"event", "session_resolved",
				"session_id", sessionInfo.ID,
				"session_is_new", sessionIsNew,
			)
		} else {
			lazySession = store.NewLazySession(e.sessionManager)
			sess = lazySession
		}
	}

	// Load response configs for the operation (needed for steps ③ and ⑦)
	responseConfigs := view.Responses(matchedRoute.operation.ID)
	reqLogger.Debug("Loaded response configs for operation",
		"event", "response_configs_loaded",
		"config_count", len(responseConfigs),
	)

	enabledTags := make(map[string]struct{})
	enabledTags[models.DefaultTagName] = struct{}{}
	for _, tag := range matchedRoute.spec.EnabledTags {
		enabledTags[tag] = struct{}{}
	}

	// ③ Recorded response check — signature-based, runs BEFORE scripts
	if len(responseConfigs) > 0 {
		if recorded := e.findRecordedResponse(responseConfigs, signature); recorded != nil {
			reqLogger.Info("Selected recorded response (pre-script)",
				"event", "response_config_selected",
				"response_config_id", recorded.ID,
				"response_config_name", recorded.Name,
				"response_origin", recorded.EffectiveOrigin(),
				"response_tier", models.TraceResponseTierRecorded,
			)
			e.serveMatchedConfig(w, r, view, recorded, pathParams, requestBody, signature, startTime,
				matchedRoute, sess, lazySession, &sessionIsNew,
				nil, nil, nil, nil, nil, // no scripts, no validations at this stage
				nil, nil, nil, // no early collections, no pipeline at this stage
				models.TraceResponseTierRecorded,
				"", "", "", "",
				nil, nil) // recorded responses are always manual — no collection match/attempts
			return
		}
	}

	// ④ + ⑥ — Spec and operation scope pipelines (scripts, validations, collections, state machines in user-defined order)
	scriptInput := scripting.BuildInput(pathParams, r, requestBody)
	scriptInput.Machines = e.scriptMachines(view, matchedRoute.spec.ID, sess)

	// Shared output maps; runScopePipeline updates them in-place so conditions
	// in later steps within the same scope see earlier outputs.
	scriptOutput := make(map[string]any)
	validationOutput := make(map[string]*models.ValidationResult)
	earlyCollectionOutput := make(map[string]any)

	reqData := &condition.RequestData{
		PathParams:       pathParams,
		QueryParams:      r.URL.Query(),
		Headers:          r.Header,
		Body:             requestBody,
		Signature:        signature,
		ScriptOutput:     scriptOutput,
		ValidationOutput: validationOutput,
		CollectionOutput: earlyCollectionOutput,
		StateOutput:      smRun.output,
	}
	// State machine bindings run as pipeline steps; their results feed later
	// steps, response matching (source "state") and templates (.State).
	machines := &machineContext{specID: matchedRoute.spec.ID, run: smRun,
		vals: &requestValues{pathParams: pathParams, query: r.URL.Query(), headers: r.Header, body: requestBody}}

	var scriptTraces []models.ScriptTrace
	var validationTraces []models.ValidationTrace
	var earlyCollectionTraces []models.CollectionTrace

	// Determine session available for collection steps.
	collSessEarly := sess
	if collSessEarly == nil && lazySession != nil {
		collSessEarly = lazySession
	}
	var collReqCtxEarly *collection.RequestContext
	if collSessEarly != nil {
		collReqCtxEarly = &collection.RequestContext{
			PathParams:  pathParams,
			QueryParams: r.URL.Query(),
			Headers:     r.Header,
			Body:        requestBody,
			Session:     collSessEarly,
		}
	}

	// Spec-scope pipeline: scripts, validations, collections, state machines interleaved by Order.
	var pipelineTrace []models.PipelineTraceItem
	{
		scope := models.SpecScope(matchedRoute.spec.ID)
		sTraces, vTraces, cTraces, pItems, _ := e.runScopePipeline(
			r.Context(), view, "spec", view.Bindings(scope), view.Validations(scope), view.Mappings(scope),
			view.StateMachineBindings(scope), scriptInput, collReqCtxEarly, collSessEarly, reqData, machines,
		)
		scriptTraces = append(scriptTraces, sTraces...)
		validationTraces = append(validationTraces, vTraces...)
		earlyCollectionTraces = append(earlyCollectionTraces, cTraces...)
		pipelineTrace = append(pipelineTrace, pItems...)
	}
	// Check if spec-scope collection writes materialised the lazy session.
	if lazySession != nil && sess == nil {
		if inner := lazySession.Materialized(); inner != nil {
			info := inner.Info(false)
			w.Header().Set(e.sessionHeaderName, info.ID)
			sess = inner
			sessionIsNew = true
			collSessEarly = sess
			if collReqCtxEarly != nil {
				collReqCtxEarly.Session = collSessEarly
			}
			reqLogger.Debug("Lazy session materialised by spec-scope pipeline",
				"event", "lazy_session_created_by_spec_pipeline",
				"session_id", info.ID,
			)
		}
	}
	reqLogger.Debug("Executed spec-scope pipeline",
		"event", "spec_pipeline_executed",
		"step_count", len(scriptTraces)+len(validationTraces)+len(earlyCollectionTraces),
	)

	// ⑤ Proxy — evaluate proxy conditions (uses ScriptOutput); if triggered, forward + return
	proxyActivated, proxySkippedReason := e.proxyConditionsMet(matchedRoute.spec, reqData)
	if proxyActivated {
		reqLogger.Info("Using proxy fallback for request",
			"event", "proxy_fallback_selected",
			"backend_uri", matchedRoute.spec.BackendURI,
		)
		record := !matchedRoute.spec.ModePolicy.Proxy.DisableRecording
		var (
			statusCode  int
			respHeaders map[string]string
			respBody    string
			proxyErr    error
		)
		if proxyBlocked(r.Context()) {
			// A test request: never reach a real backend.
			proxyErr = errProxyBlocked
			proxySkippedReason = ProxyBlockedReason
		} else {
			statusCode, respHeaders, respBody, proxyErr = e.recorder.ProxyAndRecord(
				r.Method,
				r.URL.Path,
				r.URL.RawQuery,
				r.Header,
				requestBody,
				matchedRoute.operation,
				matchedRoute.spec,
				signature,
				record,
			)
		}
		if proxyErr != nil {
			reqLogger.Error("Proxy fallback request failed",
				"event", "proxy_fallback_failed",
				"backend_uri", matchedRoute.spec.BackendURI,
				"error", proxyErr,
			)
			statusCode = http.StatusBadGateway
			respBody = `{"error":"proxy backend unavailable: ` + proxyErr.Error() + `"}`
			http.Error(w, respBody, statusCode)
		} else {
			reqLogger.Info("Proxy fallback request succeeded",
				"event", "proxy_fallback_succeeded",
				"backend_uri", matchedRoute.spec.BackendURI,
				"status_code", statusCode,
			)
			for key, val := range respHeaders {
				w.Header().Set(key, val)
			}
			w.WriteHeader(statusCode)
			_, _ = w.Write([]byte(respBody))
		}

		duration := time.Since(startTime)
		isError := statusCode >= 400
		e.statsCollector.RecordRequest(
			matchedRoute.spec.ID,
			matchedRoute.operation.ID,
			matchedRoute.operation.Method,
			matchedRoute.operation.Path,
			duration,
			isError,
		)
		metrics.RequestsTotal.WithLabelValues(
			matchedRoute.spec.ID,
			matchedRoute.operation.Method,
			matchedRoute.operation.Path,
			metrics.StatusLabel(statusCode),
		).Inc()
		metrics.RequestDurationSeconds.WithLabelValues(
			matchedRoute.spec.ID,
			matchedRoute.operation.Method,
			matchedRoute.operation.Path,
		).Observe(duration.Seconds())
		metrics.ProxyRequestsTotal.WithLabelValues(
			matchedRoute.spec.ID,
			matchedRoute.spec.BackendURI,
		).Inc()
		if traced(r.Context(), matchedRoute.spec) {
			e.recordTrace(r.Context(), matchedRoute, &models.Trace{
				SpecID:             matchedRoute.spec.ID,
				SpecName:           matchedRoute.spec.Name,
				OperationID:        matchedRoute.operation.ID,
				OperationPath:      matchedRoute.operation.Path,
				Timestamp:          startTime,
				Duration:           duration.Nanoseconds(),
				MatchedConfig:      "[proxy-recorded]",
				ResponseSource:     models.TraceResponseSourceProxy,
				ResponseTier:       models.TraceResponseTierFallback,
				ProxyMode:          proxyErr == nil,
				Signature:          signature,
				BackendURI:         matchedRoute.spec.BackendURI,
				ProxySkippedReason: proxySkippedReason,
				Scripts:            scriptTraces,
				Validations:        validationTraces,
				Collections:        earlyCollectionTraces,
				Pipeline:           pipelineTrace,
				Request: models.TraceRequest{
					Method:  r.Method,
					URL:     r.URL.String(),
					Path:    r.URL.Path,
					Query:   r.URL.Query(),
					Headers: r.Header,
					Body:    requestBody,
				},
				Response: models.TraceResponse{
					StatusCode: statusCode,
					Headers:    headersToMap(w.Header()),
					Body:       respBody,
				},
			}, proxyErr == nil)
		}
		return
	}

	// Operation-scope pipeline: scripts, validations, collections, state machines interleaved by Order.
	{
		scope := models.OperationScope(matchedRoute.operation.ID)
		sTraces, vTraces, cTraces, pItems, _ := e.runScopePipeline(
			r.Context(), view, "operation", view.Bindings(scope), view.Validations(scope), view.Mappings(scope),
			view.StateMachineBindings(scope), scriptInput, collReqCtxEarly, collSessEarly, reqData, machines,
		)
		scriptTraces = append(scriptTraces, sTraces...)
		validationTraces = append(validationTraces, vTraces...)
		earlyCollectionTraces = append(earlyCollectionTraces, cTraces...)
		pipelineTrace = append(pipelineTrace, pItems...)
	}
	// Check if op-scope collection writes materialised the lazy session.
	if lazySession != nil && sess == nil {
		if inner := lazySession.Materialized(); inner != nil {
			info := inner.Info(false)
			w.Header().Set(e.sessionHeaderName, info.ID)
			sess = inner
			sessionIsNew = true
			reqLogger.Debug("Lazy session materialised by op-scope pipeline",
				"event", "lazy_session_created_by_op_pipeline",
				"session_id", info.ID,
			)
		}
	}
	reqLogger.Debug("Executed operation-scope pipeline",
		"event", "op_pipeline_executed",
		"step_count", len(scriptTraces)+len(validationTraces)+len(earlyCollectionTraces),
	)

	// ⑦ Configured response matching — non-recorded configs only; uses ScriptOutput + ValidationOutput + CollectionOutput.
	// Collection Responses run their primary query inline here: a non-empty
	// result matches, an empty one falls through to the next response.
	var matchedConfig *models.ResponseConfig
	var collMatch *collectionresponse.MatchResult
	var collAttempts []models.CollectionResponseAttempt
	responseTier := ""
	matchSess := sess
	if matchSess == nil && lazySession != nil {
		matchSess = lazySession
	}
	if len(responseConfigs) > 0 {
		typedReq := &collection.TypedRequestContext{
			PathParams:  pathParams,
			QueryParams: r.URL.Query(),
			Headers:     r.Header,
			Body:        requestBody,
		}
		var matchErr error
		matchedConfig, collMatch, collAttempts, matchErr = e.findMatchingResponseConfig(
			responseConfigs, reqData, enabledTags, matchedRoute.spec, matchedRoute.operation, typedReq, matchSess,
		)
		if matchErr != nil {
			reqLogger.Error("Collection response matching failed",
				"event", "collection_response_match_failed",
				"error", matchErr,
			)
			e.writeRuntimeError(w, matchedRoute, r, requestBody, startTime, matchErr,
				scriptTraces, validationTraces, earlyCollectionTraces, pipelineTrace, collAttempts, proxySkippedReason)
			return
		}
		if matchedConfig != nil {
			responseTier = models.TraceResponseTierConfigured
			reqLogger.Info("Selected configured response",
				"event", "response_config_selected",
				"response_config_id", matchedConfig.ID,
				"response_config_name", matchedConfig.Name,
				"response_origin", matchedConfig.EffectiveOrigin(),
				"response_tier", responseTier,
			)
		}
	}
	// A collection query may have materialised a lazy session (first touch
	// of session-scoped collection state) even without a match.
	if lazySession != nil && sess == nil {
		if inner := lazySession.Materialized(); inner != nil {
			info := inner.Info(false)
			w.Header().Set(e.sessionHeaderName, info.ID)
			sess = inner
			sessionIsNew = true
		}
	}

	// ⑧ AI fallback — evaluate AI conditions (uses ScriptOutput + ValidationOutput)
	requestedScenarioName := strings.TrimSpace(r.Header.Get("X-Virtual-AI-Scenario"))
	appliedScenario := e.resolveAIScenario(view, requestedScenarioName)

	if matchedConfig == nil {
		aiActivated, aiSkippedReason := e.aiConditionsMet(matchedRoute.spec, reqData)
		if aiActivated {
			reqLogger.Info("Using AI fallback for unmatched request", "event", "ai_fallback_selected")
			opCtx := e.buildAIOperationContext(matchedRoute.spec, matchedRoute.operation)
			reqLogger.Debug("Starting AI runtime response generation", "event", "ai_runtime_generation_started")
			aiResp, aiErr := e.aiGenerator.GenerateRuntimeResponse(r.Context(), opCtx, ai.RuntimeRequestContext{
				PathParams:  pathParams,
				QueryParams: r.URL.Query(),
				Headers:     headersToMap(r.Header),
				Body:        requestBody,
				Signature:   signature,
				Scenario:    appliedScenario,
			})
			if aiErr != nil {
				reqLogger.Error("AI runtime response generation failed",
					"event", "ai_runtime_generation_failed",
					"error", aiErr,
				)
				statusCode := http.StatusBadGateway
				respBody := `{"error":"AI response generation failed: ` + aiErr.Error() + `"}`
				http.Error(w, respBody, statusCode)
				duration := time.Since(startTime)
				e.statsCollector.RecordRequest(
					matchedRoute.spec.ID,
					matchedRoute.operation.ID,
					matchedRoute.operation.Method,
					matchedRoute.operation.Path,
					duration,
					true,
				)
				metrics.RequestsTotal.WithLabelValues(
					matchedRoute.spec.ID,
					matchedRoute.operation.Method,
					matchedRoute.operation.Path,
					metrics.StatusLabel(statusCode),
				).Inc()
				metrics.RequestDurationSeconds.WithLabelValues(
					matchedRoute.spec.ID,
					matchedRoute.operation.Method,
					matchedRoute.operation.Path,
				).Observe(duration.Seconds())
				if traced(r.Context(), matchedRoute.spec) {
					e.recordTrace(r.Context(), matchedRoute, &models.Trace{
						CollectionResponseAttempts: collAttempts,
						SpecID:                     matchedRoute.spec.ID,
						SpecName:                   matchedRoute.spec.Name,
						OperationID:                matchedRoute.operation.ID,
						OperationPath:              matchedRoute.operation.Path,
						Timestamp:                  startTime,
						Duration:                   duration.Nanoseconds(),
						ResponseSource:             models.TraceResponseSourceAI,
						ResponseTier:               models.TraceResponseTierFallback,
						Signature:                  signature,
						AISkippedReason:            aiSkippedReason,
						ProxySkippedReason:         proxySkippedReason,
						AIScenarioRequested:        requestedScenarioName,
						AIScenarioApplied:          aiScenarioName(appliedScenario),
						Scripts:                    scriptTraces,
						Validations:                validationTraces,
						Collections:                earlyCollectionTraces,
						Pipeline:                   pipelineTrace,
						Request: models.TraceRequest{
							Method:  r.Method,
							URL:     r.URL.String(),
							Path:    r.URL.Path,
							Query:   r.URL.Query(),
							Headers: r.Header,
							Body:    requestBody,
						},
						Response: models.TraceResponse{
							StatusCode: statusCode,
							Headers:    headersToMap(w.Header()),
							Body:       respBody,
						},
					}, false)
				}
				return
			}
			reqLogger.Info("AI runtime response generated",
				"event", "ai_runtime_generation_succeeded",
				"status_code", aiResp.StatusCode,
				"headers_count", len(aiResp.Headers),
			)

			for key, value := range aiResp.Headers {
				if skipRecordedResponseHeaders[http.CanonicalHeaderKey(key)] {
					continue
				}
				w.Header().Set(key, value)
			}
			if w.Header().Get("Content-Type") == "" && aiResp.Body != "" {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(aiResp.StatusCode)
			if aiResp.Body != "" {
				_, _ = w.Write([]byte(aiResp.Body))
			}
			go e.recorder.SaveResponse(matchedRoute.operation, signature, aiResp.StatusCode, aiResp.Headers, aiResp.Body, models.ResponseOriginAI)

			duration := time.Since(startTime)
			isError := aiResp.StatusCode >= 400
			e.statsCollector.RecordRequest(
				matchedRoute.spec.ID,
				matchedRoute.operation.ID,
				matchedRoute.operation.Method,
				matchedRoute.operation.Path,
				duration,
				isError,
			)
			metrics.RequestsTotal.WithLabelValues(
				matchedRoute.spec.ID,
				matchedRoute.operation.Method,
				matchedRoute.operation.Path,
				metrics.StatusLabel(aiResp.StatusCode),
			).Inc()
			metrics.RequestDurationSeconds.WithLabelValues(
				matchedRoute.spec.ID,
				matchedRoute.operation.Method,
				matchedRoute.operation.Path,
			).Observe(duration.Seconds())
			if traced(r.Context(), matchedRoute.spec) {
				e.recordTrace(r.Context(), matchedRoute, &models.Trace{
					CollectionResponseAttempts: collAttempts,
					SpecID:                     matchedRoute.spec.ID,
					SpecName:                   matchedRoute.spec.Name,
					OperationID:                matchedRoute.operation.ID,
					OperationPath:              matchedRoute.operation.Path,
					Timestamp:                  startTime,
					Duration:                   duration.Nanoseconds(),
					MatchedConfig:              "[ai-generated]",
					ResponseSource:             models.TraceResponseSourceAI,
					ResponseTier:               models.TraceResponseTierFallback,
					Signature:                  signature,
					AISkippedReason:            aiSkippedReason,
					ProxySkippedReason:         proxySkippedReason,
					AIScenarioRequested:        requestedScenarioName,
					AIScenarioApplied:          aiScenarioName(appliedScenario),
					Scripts:                    scriptTraces,
					Validations:                validationTraces,
					Collections:                earlyCollectionTraces,
					Pipeline:                   pipelineTrace,
					Request: models.TraceRequest{
						Method:  r.Method,
						URL:     r.URL.String(),
						Path:    r.URL.Path,
						Query:   r.URL.Query(),
						Headers: r.Header,
						Body:    requestBody,
					},
					Response: models.TraceResponse{
						StatusCode: aiResp.StatusCode,
						Headers:    headersToMap(w.Header()),
						Body:       aiResp.Body,
					},
				}, true)
			}
			return
		}
		_ = aiSkippedReason // used in traces above; suppress unused warning

		// ⑨ Spec example fallback
		if matchedRoute.spec.UseExampleFallback && matchedRoute.operation.ExampleResponse != nil {
			example := matchedRoute.operation.ExampleResponse
			reqLogger.Info("Using OpenAPI example fallback",
				"event", "example_fallback_selected",
				"status_code", example.StatusCode,
			)

			for key, value := range example.Headers {
				w.Header().Set(key, value)
			}
			if w.Header().Get("Content-Type") == "" && example.Body != "" {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(example.StatusCode)
			if example.Body != "" {
				w.Write([]byte(example.Body))
			}

			duration := time.Since(startTime)
			isError := example.StatusCode >= 400
			e.statsCollector.RecordRequest(
				matchedRoute.spec.ID,
				matchedRoute.operation.ID,
				matchedRoute.operation.Method,
				matchedRoute.operation.Path,
				duration,
				isError,
			)
			metrics.RequestsTotal.WithLabelValues(
				matchedRoute.spec.ID,
				matchedRoute.operation.Method,
				matchedRoute.operation.Path,
				metrics.StatusLabel(example.StatusCode),
			).Inc()
			metrics.RequestDurationSeconds.WithLabelValues(
				matchedRoute.spec.ID,
				matchedRoute.operation.Method,
				matchedRoute.operation.Path,
			).Observe(duration.Seconds())

			if traced(r.Context(), matchedRoute.spec) {
				e.recordTrace(r.Context(), matchedRoute, &models.Trace{
					CollectionResponseAttempts: collAttempts,
					SpecID:                     matchedRoute.spec.ID,
					SpecName:                   matchedRoute.spec.Name,
					OperationID:                matchedRoute.operation.ID,
					OperationPath:              matchedRoute.operation.Path,
					Timestamp:                  startTime,
					Duration:                   duration.Nanoseconds(),
					MatchedConfig:              "spec-example",
					ResponseSource:             models.TraceResponseSourceExample,
					ResponseTier:               models.TraceResponseTierFallback,
					ProxySkippedReason:         proxySkippedReason,
					Scripts:                    scriptTraces,
					Validations:                validationTraces,
					Collections:                earlyCollectionTraces,
					Pipeline:                   pipelineTrace,
					Request: models.TraceRequest{
						Method:  r.Method,
						URL:     r.URL.String(),
						Path:    r.URL.Path,
						Query:   r.URL.Query(),
						Headers: r.Header,
						Body:    requestBody,
					},
					Response: models.TraceResponse{
						StatusCode: example.StatusCode,
						Headers:    headersToMap(w.Header()),
						Body:       example.Body,
					},
				}, true)
			}
			return
		}

		// ⑩ 404
		reqLogger.Info("No response configuration matched request",
			"event", "response_config_not_found",
		)
		w.WriteHeader(http.StatusNotFound)
		body := `{"error": "No matching response configuration for this request"}`
		_, _ = w.Write([]byte(body))
		if traced(r.Context(), matchedRoute.spec) {
			e.recordTrace(r.Context(), matchedRoute, &models.Trace{
				SpecID: matchedRoute.spec.ID, SpecName: matchedRoute.spec.Name,
				OperationID: matchedRoute.operation.ID, OperationPath: matchedRoute.operation.Path,
				Timestamp: startTime, Duration: time.Since(startTime).Nanoseconds(),
				ResponseTier: models.TraceResponseTierFallback, CollectionResponseAttempts: collAttempts,
				Scripts: scriptTraces, Validations: validationTraces, Collections: earlyCollectionTraces, Pipeline: pipelineTrace,
				Request:  models.TraceRequest{Method: r.Method, URL: r.URL.String(), Path: r.URL.Path, Query: r.URL.Query(), Headers: r.Header, Body: requestBody},
				Response: models.TraceResponse{StatusCode: http.StatusNotFound, Headers: headersToMap(w.Header()), Body: body},
			}, false)
		}
		return
	}

	// Step ⑦ found a matching config — serve it
	e.serveMatchedConfig(w, r, view, matchedConfig, pathParams, requestBody, signature, startTime,
		matchedRoute, sess, lazySession, &sessionIsNew,
		scriptInput, scriptOutput, scriptTraces,
		validationOutput, validationTraces,
		earlyCollectionOutput, earlyCollectionTraces,
		pipelineTrace,
		responseTier,
		"", proxySkippedReason, requestedScenarioName, aiScenarioName(appliedScenario),
		collMatch, collAttempts)
}

// serveMatchedConfig renders and returns a matched ResponseConfig.
// It handles response-level scripts, collection mappings, template rendering, stats, and tracing.
// collMatch is the cached primary-query result for a Collection Response
// (nil for manual responses, or when reached via the recorded-response path
// which never selects a Collection Response). collAttempts records every
// Collection Response evaluated during matching, for tracing.
func (e *Engine) serveMatchedConfig(
	w http.ResponseWriter,
	r *http.Request,
	view catalog.Reader,
	matchedConfig *models.ResponseConfig,
	pathParams map[string]string,
	requestBody string,
	signature string,
	startTime time.Time,
	matchedRoute *route,
	sess store.SessionState,
	lazySession *store.LazySession,
	sessionIsNewPtr *bool,
	scriptInput *scripting.ScriptInput,
	scriptOutput map[string]any,
	scriptTraces []models.ScriptTrace,
	validationOutput map[string]*models.ValidationResult,
	validationTraces []models.ValidationTrace,
	earlyCollectionOutput map[string]any,
	earlyCollectionTraces []models.CollectionTrace,
	pipelineTrace []models.PipelineTraceItem,
	responseTier string,
	aiSkippedReason string,
	proxySkippedReason string,
	requestedScenarioName string,
	appliedScenarioName string,
	collMatch *collectionresponse.MatchResult,
	collAttempts []models.CollectionResponseAttempt,
) {
	reqLogger := logging.Logger("proxy.request").With(
		"method", r.Method,
		"path", r.URL.Path,
		"response_config_id", matchedConfig.ID,
	)

	sessionIsNew := false
	if sessionIsNewPtr != nil {
		sessionIsNew = *sessionIsNewPtr
	}

	// Response-scope pipeline: scripts, collections and state machines
	// interleaved by Order (no validation rules at response scope).
	collectionOutput := make(map[string]any)
	for k, v := range earlyCollectionOutput {
		collectionOutput[k] = v
	}
	collectionTraces := append([]models.CollectionTrace(nil), earlyCollectionTraces...)

	if scriptInput != nil {
		sessForResp := sess
		if sessForResp == nil && lazySession != nil {
			sessForResp = lazySession
		}

		var respCollReq *collection.RequestContext
		if sessForResp != nil {
			respCollReq = &collection.RequestContext{
				PathParams:  pathParams,
				QueryParams: r.URL.Query(),
				Headers:     r.Header,
				Body:        requestBody,
				Session:     sessForResp,
			}
		}

		// Build a local reqData so scripts inside the response scope see the
		// accumulated spec+op outputs.
		respReqData := &condition.RequestData{
			PathParams:       pathParams,
			QueryParams:      r.URL.Query(),
			Headers:          r.Header,
			Body:             requestBody,
			ScriptOutput:     scriptOutput,
			ValidationOutput: validationOutput,
			CollectionOutput: collectionOutput,
		}

		// State machine bindings here run only for the chosen response.
		var machines *machineContext
		if run := machineRunFrom(r.Context()); run != nil {
			respReqData.StateOutput = run.output
			machines = &machineContext{specID: matchedRoute.spec.ID, run: run,
				vals: &requestValues{pathParams: pathParams, query: r.URL.Query(), headers: r.Header, body: requestBody}}
		}
		scope := models.ResponseScope(matchedConfig.ID)
		respScriptTraces, _, respCollTraces, respPipelineItems, _ := e.runScopePipeline(
			r.Context(), view, "response", view.Bindings(scope), nil, view.Mappings(scope),
			view.StateMachineBindings(scope), scriptInput, respCollReq, sessForResp, respReqData, machines,
		)
		scriptTraces = append(scriptTraces, respScriptTraces...)
		collectionTraces = append(collectionTraces, respCollTraces...)
		pipelineTrace = append(pipelineTrace, respPipelineItems...)
		if len(respScriptTraces) > 0 {
			reqLogger.Debug("Executed response-scope pipeline",
				"event", "response_pipeline_executed",
				"step_count", len(respScriptTraces)+len(respCollTraces),
			)
		}
	}

	// Materialise lazy session if any response-scope step triggered it.
	if lazySession != nil {
		if inner := lazySession.Materialized(); inner != nil {
			info := inner.Info(false)
			w.Header().Set(e.sessionHeaderName, info.ID)
			sess = inner
			sessionIsNew = true
			reqLogger.Debug("Lazy session materialised by response-scope pipeline",
				"event", "lazy_session_created_by_response_pipeline",
				"session_id", info.ID,
			)
		} else {
			sess = nil
		}
	}

	// Apply delay if configured
	if matchedConfig.Delay > 0 {
		time.Sleep(time.Duration(matchedConfig.Delay) * time.Millisecond)
	}

	// Build template context
	seed := buildTemplateSeed(r, pathParams)
	requestID := uuid.New().String()
	templateCtx := &template.Context{
		PathParams:       pathParams,
		QueryParams:      r.URL.Query(),
		Headers:          r.Header,
		Body:             requestBody,
		RNG:              rand.New(rand.NewSource(seed)),
		ScriptOutput:     scriptOutput,
		CollectionOutput: collectionOutput,
		ValidationOutput: validationOutput,
		StateOutput:      machineRunFrom(r.Context()).outputs(),
		Method:           r.Method,
		RequestURL:       r.URL.String(),
		RequestID:        requestID,
	}
	if sess != nil {
		templateCtx.StoreReader = func(key string) string {
			v, _ := sess.Get(key)
			if v == nil {
				return ""
			}
			return fmt.Sprintf("%v", v)
		}
		templateCtx.StoreWriter = func(name string) string {
			counterKey := "__counter__" + name
			v, _ := sess.Get(counterKey)
			var n int64
			if v != nil {
				switch cv := v.(type) {
				case int64:
					n = cv
				case float64:
					n = int64(cv)
				}
			}
			n++
			_ = sess.Set(counterKey, n)
			return fmt.Sprintf("%d", n)
		}
	}

	// Process headers
	responseHeaders := e.templateEngine.ProcessHeaders(matchedConfig.Headers, templateCtx)
	for key, value := range responseHeaders {
		if skipRecordedResponseHeaders[http.CanonicalHeaderKey(key)] {
			continue
		}
		w.Header().Set(key, value)
	}

	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}

	// Process body — a Collection Response fills its spec-derived template
	// from the cached primary match, updated after selection when configured; every other kind
	// renders Body as a Go template exactly as before.
	var responseBody string
	var collResponseRenderTrace *models.CollectionResponseRenderTrace
	if matchedConfig.IsCollectionResponse() && collMatch != nil && e.collResponseService != nil {
		renderSess := sess
		if renderSess == nil && lazySession != nil {
			renderSess = lazySession
		}
		typedReq := &collection.TypedRequestContext{
			PathParams:  pathParams,
			QueryParams: r.URL.Query(),
			Headers:     r.Header,
			Body:        requestBody,
		}
		prepared, executionErr := e.collResponseService.ExecuteSelected(matchedConfig, collMatch, typedReq, renderSess)
		// Writes can materialize the lazy session even when a later mapper fails.
		if lazySession != nil && sess == nil {
			if inner := lazySession.Materialized(); inner != nil {
				w.Header().Set(e.sessionHeaderName, inner.Info(false).ID)
				sess = inner
				sessionIsNew = true
			}
		}
		if executionErr != nil {
			e.writeRuntimeError(w, matchedRoute, r, requestBody, startTime, executionErr,
				scriptTraces, validationTraces, collectionTraces, pipelineTrace, collAttempts, proxySkippedReason, prepared.RenderTrace(matchedConfig.StatusCode))
			return
		}
		render, renderErr := e.collResponseService.Render(matchedConfig, prepared, typedReq, renderSess)
		if renderErr != nil {
			reqLogger.Error("Failed to render collection response",
				"event", "collection_response_render_failed",
				"response_config_id", matchedConfig.ID,
				"response_config_name", matchedConfig.Name,
				"error", renderErr,
			)
			e.writeRuntimeError(w, matchedRoute, r, requestBody, startTime, renderErr,
				scriptTraces, validationTraces, collectionTraces, pipelineTrace, collAttempts, proxySkippedReason, prepared.RenderTrace(matchedConfig.StatusCode))
			return
		}
		responseBody = string(render.Body)
		collResponseRenderTrace = &models.CollectionResponseRenderTrace{
			TemplateRef:        collMatch.Template.ExampleName,
			TemplateStatusCode: matchedConfig.StatusCode,
			TemplateSource:     string(collMatch.Template.Source),
			AdditionalMappers:  render.AdditionalMapperTraces,
			PrimaryMapper:      render.PrimaryMapperTrace,
			Warnings:           render.Warnings,
			FieldMappings:      render.FieldMappings,
		}
	} else {
		var renderErr error
		responseBody, renderErr = e.templateEngine.RenderBodyTemplate(matchedConfig.Body, templateCtx)
		if renderErr != nil {
			reqLogger.Error("Failed to render response template; using raw body",
				"event", "response_template_render_failed",
				"response_config_id", matchedConfig.ID,
				"response_config_name", matchedConfig.Name,
				"error", renderErr,
			)
			responseBody = matchedConfig.Body
		}
	}

	// Write response
	w.WriteHeader(matchedConfig.StatusCode)
	w.Write([]byte(responseBody))

	// Calculate duration
	duration := time.Since(startTime)

	// Record statistics
	isError := matchedConfig.StatusCode >= 400
	e.statsCollector.RecordRequest(
		matchedRoute.spec.ID,
		matchedRoute.operation.ID,
		matchedRoute.operation.Method,
		matchedRoute.operation.Path,
		duration,
		isError,
	)
	metrics.RequestsTotal.WithLabelValues(
		matchedRoute.spec.ID,
		matchedRoute.operation.Method,
		matchedRoute.operation.Path,
		metrics.StatusLabel(matchedConfig.StatusCode),
	).Inc()
	metrics.RequestDurationSeconds.WithLabelValues(
		matchedRoute.spec.ID,
		matchedRoute.operation.Method,
		matchedRoute.operation.Path,
	).Observe(duration.Seconds())
	metrics.ResponseConfigMatchesTotal.WithLabelValues(
		matchedRoute.operation.ID,
		matchedConfig.Name,
	).Inc()
	reqLogger.Info("Served configured response",
		"event", "configured_response_served",
		"response_config_id", matchedConfig.ID,
		"response_config_name", matchedConfig.Name,
		"response_origin", matchedConfig.EffectiveOrigin(),
		"status_code", matchedConfig.StatusCode,
		"duration_ms", duration.Milliseconds(),
	)

	// Record trace if tracing is enabled
	if traced(r.Context(), matchedRoute.spec) {
		var sessionTrace *models.SessionTrace
		if sess != nil {
			sessionInfo := sess.Info(false)
			sessionTrace = &models.SessionTrace{
				ID:    sessionInfo.ID,
				IsNew: sessionIsNew,
			}
		}
		trace := &models.Trace{
			SpecID:                     matchedRoute.spec.ID,
			SpecName:                   matchedRoute.spec.Name,
			OperationID:                matchedRoute.operation.ID,
			OperationPath:              matchedRoute.operation.Path,
			Timestamp:                  startTime,
			Duration:                   duration.Nanoseconds(),
			MatchedConfigID:            matchedConfig.ID,
			MatchedConfig:              matchedConfig.Name,
			MatchedConfigOrigin:        matchedConfig.EffectiveOrigin(),
			ResponseSource:             models.TraceResponseSourceConfig,
			ResponseTier:               responseTier,
			Signature:                  signature,
			AISkippedReason:            aiSkippedReason,
			ProxySkippedReason:         proxySkippedReason,
			AIScenarioRequested:        requestedScenarioName,
			AIScenarioApplied:          appliedScenarioName,
			Scripts:                    scriptTraces,
			Collections:                collectionTraces,
			Validations:                validationTraces,
			Pipeline:                   pipelineTrace,
			Session:                    sessionTrace,
			CollectionResponseAttempts: collAttempts,
			CollectionResponseRender:   collResponseRenderTrace,
			Request: models.TraceRequest{
				Method:  r.Method,
				URL:     r.URL.String(),
				Path:    r.URL.Path,
				Query:   r.URL.Query(),
				Headers: r.Header,
				Body:    requestBody,
			},
			Response: models.TraceResponse{
				StatusCode: matchedConfig.StatusCode,
				Headers:    headersToMap(w.Header()),
				Body:       responseBody,
			},
		}
		e.recordTrace(r.Context(), matchedRoute, trace, true)
	}
}

// findRecordedResponse filters configs where recorded==true (origin=proxy) and matches by signature.
// Recorded responses store the request signature as a Condition with Source=signature.
// Returns the first enabled match sorted by priority ASC.
func (e *Engine) findRecordedResponse(configs []*models.ResponseConfig, signature string) *models.ResponseConfig {
	sorted := make([]*models.ResponseConfig, 0, len(configs))
	for _, cfg := range configs {
		if cfg.Recorded || cfg.EffectiveOrigin() == models.ResponseOriginProxy {
			sorted = append(sorted, cfg)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority < sorted[j].Priority
	})
	for _, cfg := range sorted {
		if !cfg.Enabled {
			continue
		}
		// Match by signature condition
		for _, cond := range cfg.Conditions {
			if cond.Source == models.SourceSignature && cond.Value == signature {
				return cfg
			}
		}
	}
	return nil
}

// findMatchingResponseConfig walks non-recorded configs in priority order.
// A manual response matches as soon as its tags and conditions pass. A
// Collection Response additionally runs its primary query inline once its
// tags and conditions pass: a non-empty result (or MatchOnEmpty) matches and
// its MatchResult is returned for reuse at render time; an empty result
// falls through to the next response. attempts records every Collection
// Response evaluated, matched or not, for tracing. A non-nil error means the
// collection backend failed and matching must stop — the caller should
// respond 500 rather than fall through, so an infrastructure outage is never
// silently masked as "no match".
func (e *Engine) findMatchingResponseConfig(
	configs []*models.ResponseConfig,
	reqData *condition.RequestData,
	enabledTags map[string]struct{},
	spec *models.Spec,
	op *models.Operation,
	typedReq *collection.TypedRequestContext,
	sess store.SessionState,
) (*models.ResponseConfig, *collectionresponse.MatchResult, []models.CollectionResponseAttempt, error) {
	sort.SliceStable(configs, func(i, j int) bool {
		return configs[i].Priority < configs[j].Priority
	})
	var attempts []models.CollectionResponseAttempt
	for _, cfg := range configs {
		if !cfg.Enabled {
			continue
		}
		// Skip recorded/proxy-origin configs (handled at step ③)
		if cfg.Recorded || cfg.EffectiveOrigin() == models.ResponseOriginProxy {
			continue
		}
		tag := cfg.Tag
		if tag == "" {
			tag = models.DefaultTagName
		}
		if _, ok := enabledTags[tag]; !ok {
			continue
		}
		if !e.evalConditions(cfg.ConditionTree, cfg.Conditions, reqData) {
			if cfg.IsCollectionResponse() {
				attempts = append(attempts, models.CollectionResponseAttempt{
					ResponseConfigID: cfg.ID, ResponseConfigName: cfg.Name,
					CollectionName: cfg.CollectionResponse.Primary.CollectionName,
					Mode:           models.QueryMode(cfg.CollectionResponse.Primary.Mode), Reason: "Response conditions did not match",
				})
			}
			continue
		}

		if !cfg.IsCollectionResponse() {
			return cfg, nil, attempts, nil
		}
		if e.collResponseService == nil {
			continue
		}

		started := time.Now()
		match, err := e.collResponseService.TryMatch(spec.Content, op, cfg, typedReq, sess)
		mode := models.QueryMode(cfg.CollectionResponse.Primary.Mode)
		if mode == "" {
			mode = models.QueryModeFindOne
			if match != nil && match.RootKind == models.RootKindArray {
				mode = models.QueryModeFindMany
			}
		}
		attempt := models.CollectionResponseAttempt{
			ResponseConfigID: cfg.ID, ResponseConfigName: cfg.Name,
			CollectionName: cfg.CollectionResponse.Primary.CollectionName, Mode: mode,
			DurationMs: float64(time.Since(started).Microseconds()) / 1000,
		}
		if match != nil {
			attempt.Filter, attempt.Matched, attempt.RecordCount = match.Filter, match.Matched, match.RecordCount
			attempt.QueryExecuted = match.QueryExecuted
			switch {
			case sess == nil:
				attempt.Reason = "No session available"
			case !match.QueryExecuted && match.Matched:
				attempt.Reason = "Conditions matched; no selection query required"
			case match.RecordCount > 0:
				attempt.Reason = "Query returned data"
			case match.Matched:
				attempt.Reason = "Empty query result allowed by matchOnEmpty"
			default:
				attempt.Reason = "Query returned no data"
			}
		}
		if err != nil {
			attempt.Error = err.Error()
			attempt.Reason = "Selection failed"
		}
		attempts = append(attempts, attempt)
		if err != nil {
			return nil, nil, attempts, fmt.Errorf("collection response %q: %w", cfg.Name, err)
		}
		if match.Matched {
			return cfg, match, attempts, nil
		}
	}
	return nil, nil, attempts, nil
}

// writeRuntimeError responds 500 for a runtime failure that happened after
// operation routing but before a response was selected (e.g. a collection
// backend error during matching), and records a trace entry for it.
func (e *Engine) writeRuntimeError(
	w http.ResponseWriter,
	route *route,
	r *http.Request,
	requestBody string,
	startTime time.Time,
	runtimeErr error,
	scriptTraces []models.ScriptTrace,
	validationTraces []models.ValidationTrace,
	collectionTraces []models.CollectionTrace,
	pipelineTrace []models.PipelineTraceItem,
	collAttempts []models.CollectionResponseAttempt,
	proxySkippedReason string,
	renderTraces ...*models.CollectionResponseRenderTrace,
) {
	var renderTrace *models.CollectionResponseRenderTrace
	if len(renderTraces) > 0 {
		renderTrace = renderTraces[0]
		if renderTrace != nil {
			renderTrace.Error = runtimeErr.Error()
		}
	}
	statusCode := http.StatusInternalServerError
	encodedError, _ := json.Marshal(map[string]string{"error": runtimeErr.Error()})
	respBody := string(encodedError)
	http.Error(w, respBody, statusCode)

	duration := time.Since(startTime)
	e.statsCollector.RecordRequest(route.spec.ID, route.operation.ID, route.operation.Method, route.operation.Path, duration, true)
	metrics.RequestsTotal.WithLabelValues(route.spec.ID, route.operation.Method, route.operation.Path, metrics.StatusLabel(statusCode)).Inc()
	metrics.RequestDurationSeconds.WithLabelValues(route.spec.ID, route.operation.Method, route.operation.Path).Observe(duration.Seconds())

	if traced(r.Context(), route.spec) {
		selectedID, selectedName := "", "[collection-response-error]"
		for _, attempt := range collAttempts {
			if attempt.Matched {
				selectedID, selectedName = attempt.ResponseConfigID, attempt.ResponseConfigName
			}
		}
		var sessionTrace *models.SessionTrace
		if id := w.Header().Get(e.sessionHeaderName); id != "" {
			sessionTrace = &models.SessionTrace{ID: id, IsNew: id != r.Header.Get(e.sessionHeaderName)}
		}
		e.recordTrace(r.Context(), route, &models.Trace{
			MatchedConfigID: selectedID, Session: sessionTrace,
			SpecID:                     route.spec.ID,
			SpecName:                   route.spec.Name,
			OperationID:                route.operation.ID,
			OperationPath:              route.operation.Path,
			Timestamp:                  startTime,
			Duration:                   duration.Nanoseconds(),
			MatchedConfig:              selectedName,
			ResponseSource:             models.TraceResponseSourceConfig,
			ResponseTier:               models.TraceResponseTierConfigured,
			ProxySkippedReason:         proxySkippedReason,
			Scripts:                    scriptTraces,
			Validations:                validationTraces,
			Collections:                collectionTraces,
			Pipeline:                   pipelineTrace,
			CollectionResponseAttempts: collAttempts,
			CollectionResponseRender:   renderTrace,
			Request: models.TraceRequest{
				Method:  r.Method,
				URL:     r.URL.String(),
				Path:    r.URL.Path,
				Query:   r.URL.Query(),
				Headers: r.Header,
				Body:    requestBody,
			},
			Response: models.TraceResponse{
				StatusCode: statusCode,
				Headers:    headersToMap(w.Header()),
				Body:       respBody + "\n",
			},
		}, false)
	}
}

// recordTrace records tr for rt's operation. First it checks the request
// and, when checkResponse is set, the response against the operation's
// OpenAPI definition. Responses go-virtual makes itself (errors, no matching
// response) are not checked. What the check finds goes on the trace and in
// one warning log line; it never changes the response, which has already
// been written.
func (e *Engine) recordTrace(ctx context.Context, rt *route, tr *models.Trace, checkResponse bool) {
	if tr.ID == "" {
		tr.ID = uuid.New().String()
	}
	if run := machineRunFrom(ctx); run != nil && len(run.traces) > 0 {
		tr.StateMachines = append([]models.StateMachineTrace(nil), run.traces...)
	}
	check := e.contract.Check(context.WithoutCancel(ctx), rt.spec, rt.operation, tr, checkResponse)
	tr.SchemaCheck = check
	if c := captureFrom(ctx); c != nil {
		c.set(tr, false)
	}
	if !rt.spec.Tracing {
		return // captured only
	}
	logSchemaCheck(rt, tr.ID, check)
	e.tracingService.RecordTrace(tr)
}

// logSchemaCheck writes one warning when a schema check found issues or
// could not run.
func logSchemaCheck(rt *route, traceID string, check *models.SchemaCheck) {
	logger := logging.Logger("proxy.contract")
	operation := strings.ToUpper(rt.operation.Method) + " " + rt.operation.Path
	if check.Error != "" {
		logger.Warn("Schema validation could not run",
			"event", "schema_validation_failed",
			"spec_id", rt.spec.ID,
			"operation", operation,
			"trace_id", traceID,
			"error", check.Error,
		)
		return
	}
	if len(check.Issues) == 0 {
		return
	}
	requestIssues, responseIssues := 0, 0
	summary := make([]string, 0, 5)
	for _, issue := range check.Issues {
		if issue.In == models.SchemaIssueRequest {
			requestIssues++
		} else {
			responseIssues++
		}
		if len(summary) < 5 {
			summary = append(summary, issue.In+" "+issue.Location+": "+issue.Message)
		}
	}
	logger.Warn("Request or response does not match the spec",
		"event", "schema_validation_issues",
		"spec_id", rt.spec.ID,
		"operation", operation,
		"trace_id", traceID,
		"request_issues", requestIssues,
		"response_issues", responseIssues,
		"issues", strings.Join(summary, "; "),
	)
}

// evalConditions evaluates a ConditionTree when set, otherwise falls back to EvaluateAll(conditions).
func (e *Engine) evalConditions(tree *models.ConditionNode, conditions []models.Condition, reqData *condition.RequestData) bool {
	if tree != nil {
		return e.condEvaluator.EvaluateTree(tree, reqData)
	}
	return e.condEvaluator.EvaluateAll(conditions, reqData)
}

// proxyConditionsMet returns (shouldActivate bool, skippedReason string).
func (e *Engine) proxyConditionsMet(spec *models.Spec, reqData *condition.RequestData) (bool, string) {
	policy := spec.EffectiveModePolicy()
	if !policy.Proxy.Enabled {
		return false, "disabled"
	}
	if spec == nil || spec.BackendURI == "" {
		e.warnModeUnavailable(spec, "proxy", "backend URI is not configured")
		return false, "no-backend"
	}
	if e.evalConditions(policy.Proxy.ConditionTree, policy.Proxy.Conditions, reqData) {
		return true, ""
	}
	return false, "conditions-not-matched"
}

// aiConditionsMet returns (shouldActivate bool, skippedReason string).
func (e *Engine) aiConditionsMet(spec *models.Spec, reqData *condition.RequestData) (bool, string) {
	policy := spec.EffectiveModePolicy()
	if !policy.AI.Enabled {
		return false, "disabled"
	}
	if e.aiGenerator == nil || !e.aiGenerator.IsConfigured() {
		e.warnModeUnavailable(spec, "AI", "AI generator is not configured")
		return false, "not-configured"
	}
	if e.evalConditions(policy.AI.ConditionTree, policy.AI.Conditions, reqData) {
		return true, ""
	}
	return false, "conditions-not-matched"
}

func (e *Engine) warnModeUnavailable(spec *models.Spec, mode, reason string) {
	if spec == nil {
		return
	}

	key := spec.ID + "|" + mode + "|" + reason
	e.warningMu.Lock()
	if _, exists := e.runtimeWarnings[key]; exists {
		e.warningMu.Unlock()
		return
	}
	e.runtimeWarnings[key] = struct{}{}
	e.warningMu.Unlock()

	logging.Logger("proxy").Warn("Fallback mode skipped",
		"event", "fallback_mode_skipped",
		"mode", strings.ToLower(mode),
		"spec_id", spec.ID,
		"spec_name", spec.Name,
		"reason", reason,
	)
}

func (e *Engine) resetRuntimeWarnings() {
	e.warningMu.Lock()
	defer e.warningMu.Unlock()
	e.runtimeWarnings = make(map[string]struct{})
}

func (e *Engine) resolveAIScenario(view catalog.Reader, requested string) *ai.RuntimeScenario {
	scenarios := view.AIScenarios()
	if len(scenarios) == 0 {
		return nil
	}

	normalized := make([]models.AIScenario, 0, len(scenarios))
	for _, scenario := range scenarios {
		if scenario != nil {
			normalized = append(normalized, *scenario)
		}
	}

	scenario := models.FindAIScenario(normalized, requested)
	if scenario == nil || !scenario.Enabled {
		return nil
	}
	return &ai.RuntimeScenario{
		Name:                    scenario.Name,
		Description:             scenario.Description,
		ResponseKind:            scenario.ResponseKind,
		StatusCode:              scenario.StatusCode,
		Count:                   scenario.Count,
		Instructions:            scenario.Instructions,
		UseDefaultSuccessStatus: scenario.ResponseKind == models.AIScenarioKindSuccess && scenario.StatusCode == 0,
	}
}

func aiScenarioName(scenario *ai.RuntimeScenario) string {
	if scenario == nil {
		return ""
	}
	return scenario.Name
}

func (e *Engine) buildAIOperationContext(spec *models.Spec, op *models.Operation) ai.OperationContext {
	opCtx := ai.OperationContext{
		Method:          op.Method,
		Path:            op.Path,
		Summary:         op.Summary,
		Description:     op.Description,
		ExampleResponse: op.ExampleResponse,
	}

	if spec == nil || spec.Content == "" {
		return opCtx
	}

	p := parser.NewParser()
	if defs, err := p.ExtractAllResponses(spec.Content, op.Method, op.Path); err == nil {
		opCtx.SpecResponses = make([]ai.SpecResponseDef, 0, len(defs))
		for _, d := range defs {
			opCtx.SpecResponses = append(opCtx.SpecResponses, ai.SpecResponseDef{
				StatusCode:  d.StatusCode,
				Description: d.Description,
				BodyExample: d.BodyExample,
				SchemaHint:  d.SchemaHint,
			})
		}
	}
	if inputs, err := p.ExtractOperationInputs(spec.Content, op.Method, op.Path); err == nil && inputs != nil {
		opCtx.Inputs = &ai.OperationInputs{}
		for _, pp := range inputs.PathParams {
			opCtx.Inputs.PathParams = append(opCtx.Inputs.PathParams, ai.ParamDef{
				Name:        pp.Name,
				In:          pp.In,
				Required:    pp.Required,
				Type:        pp.Type,
				Description: pp.Description,
			})
		}
		for _, qp := range inputs.QueryParams {
			opCtx.Inputs.QueryParams = append(opCtx.Inputs.QueryParams, ai.ParamDef{
				Name:        qp.Name,
				In:          qp.In,
				Required:    qp.Required,
				Type:        qp.Type,
				Description: qp.Description,
			})
		}
		for _, bf := range inputs.BodyFields {
			opCtx.Inputs.BodyFields = append(opCtx.Inputs.BodyFields, ai.BodyFieldDef{
				GjsonPath:   bf.GjsonPath,
				Type:        bf.Type,
				Description: bf.Description,
			})
		}
	}

	return opCtx
}

// matchRoute finds a matching route for the given method and path
func (e *Engine) matchRoute(method, requestPath string) (*route, map[string]string) {
	routes, ok := e.routes[method]
	if !ok {
		return nil, nil
	}

	for _, r := range routes {
		if r.pattern == nil {
			continue
		}

		matches := r.pattern.FindStringSubmatch(requestPath)
		if matches == nil {
			continue
		}

		// Extract path parameters
		pathParams := make(map[string]string)
		for i, key := range r.paramKeys {
			if i+1 < len(matches) {
				pathParams[key] = matches[i+1]
			}
		}

		return r, pathParams
	}

	return nil, nil
}

// headersToMap converts http.Header to map[string][]string
func headersToMap(h http.Header) map[string][]string {
	result := make(map[string][]string)
	for key, values := range h {
		result[key] = values
	}
	return result
}

func buildTemplateSeed(r *http.Request, pathParams map[string]string) int64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, r.Method)
	_, _ = io.WriteString(h, "|")
	_, _ = io.WriteString(h, r.URL.Path)
	_, _ = io.WriteString(h, "|")
	writeSortedPathParams(h, pathParams)
	_, _ = io.WriteString(h, "|")
	writeSortedQueryParams(h, r.URL.Query())

	return int64(h.Sum64())
}

func writeSortedPathParams(h hash.Hash64, params map[string]string) {
	if len(params) == 0 {
		return
	}

	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		_, _ = io.WriteString(h, key)
		_, _ = io.WriteString(h, "=")
		_, _ = io.WriteString(h, params[key])
		_, _ = io.WriteString(h, "&")
	}
}

func writeSortedQueryParams(h hash.Hash64, query url.Values) {
	if len(query) == 0 {
		return
	}

	keys := make([]string, 0, len(query))
	for key := range query {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		vals := append([]string(nil), query[key]...)
		sort.Strings(vals)
		for _, val := range vals {
			_, _ = io.WriteString(h, key)
			_, _ = io.WriteString(h, "=")
			_, _ = io.WriteString(h, val)
			_, _ = io.WriteString(h, "&")
		}
	}
}

// MatchRoute is exported for testing purposes
func (e *Engine) MatchRoute(method, path string) (*models.Operation, map[string]string, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	matchedRoute, pathParams := e.matchRoute(method, path)
	if matchedRoute == nil {
		return nil, nil, nil
	}

	return matchedRoute.operation, pathParams, nil
}

// GetRegisteredRoutes returns information about registered routes
func (e *Engine) GetRegisteredRoutes() map[string][]string {
	e.mu.RLock()
	defer e.mu.RUnlock()

	result := make(map[string][]string)
	for method, routes := range e.routes {
		for _, r := range routes {
			result[method] = append(result[method], r.operation.FullPath)
		}
	}
	return result
}

// pipelineItem is a unified step in the mixed-order pipeline.
type pipelineItem struct {
	order    int
	id       string
	stepType models.PipelineStepType
	binding  *models.ScriptBinding
	rule     *models.ValidationRule
	mapping  *models.CollectionMapping
	machine  *models.StateMachineBinding
}

// machineContext is what a pipeline's state machine steps need: the spec
// whose machines they drive, the request values their rules read, and the
// request's results so far.
type machineContext struct {
	specID string
	vals   *requestValues
	run    *machineRun
}

// runScopePipeline executes scripts, validation rules, collection mappings and
// state machine bindings in their user-defined Order sequence; ties go by
// models.PipelineStepRank, then by ID, so the order is the same on every
// backend. reqData is updated in-place so that later steps in the same scope
// see the outputs of earlier steps. On validation failure, the remaining
// steps are skipped and aborted=true is returned. machines run only when mc
// is set and the engine has a state service.
// scope ("spec", "operation", "response") is stamped on each trace for observability.
// The returned pipelineItems slice records all steps in execution order for the
// unified pipeline timeline in the trace.
func (e *Engine) runScopePipeline(
	ctx context.Context,
	view catalog.Reader,
	scope string,
	bindings []*models.ScriptBinding,
	rules []*models.ValidationRule,
	mappings []*models.CollectionMapping,
	machines []*models.StateMachineBinding,
	scriptInput *scripting.ScriptInput,
	collReq *collection.RequestContext,
	sess store.SessionState,
	reqData *condition.RequestData,
	mc *machineContext,
) (scriptTraces []models.ScriptTrace, valTraces []models.ValidationTrace, collTraces []models.CollectionTrace, pipelineItems []models.PipelineTraceItem, aborted bool) {
	var items []pipelineItem
	for _, b := range bindings {
		if b != nil && b.Enabled {
			items = append(items, pipelineItem{order: b.Order, id: b.ID, stepType: models.PipelineStepScript, binding: b})
		}
	}
	for _, r := range rules {
		if r != nil && r.Enabled {
			items = append(items, pipelineItem{order: r.Order, id: r.ID, stepType: models.PipelineStepValidation, rule: r})
		}
	}
	for _, m := range mappings {
		if m != nil && m.Enabled {
			items = append(items, pipelineItem{order: m.Order, id: m.ID, stepType: models.PipelineStepCollection, mapping: m})
		}
	}
	if mc != nil && e.stateService != nil {
		for _, b := range machines {
			if b != nil && b.Enabled {
				items = append(items, pipelineItem{order: b.Order, id: b.ID, stepType: models.PipelineStepState, machine: b})
			}
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].order != items[j].order {
			return items[i].order < items[j].order
		}
		if ti, tj := models.PipelineStepRank(items[i].stepType), models.PipelineStepRank(items[j].stepType); ti != tj {
			return ti < tj
		}
		return items[i].id < items[j].id
	})

	for _, item := range items {
		switch item.stepType {
		case models.PipelineStepScript:
			if scriptInput == nil {
				continue
			}
			out, trace := e.scriptEngine.RunOneBinding(ctx, view, item.binding, scriptInput, sess)
			trace.Scope = scope
			scriptTraces = append(scriptTraces, trace)
			pipelineItems = append(pipelineItems, models.PipelineTraceItem{
				Type:   models.PipelineStepScript,
				Script: &scriptTraces[len(scriptTraces)-1],
			})
			if reqData.ScriptOutput == nil {
				reqData.ScriptOutput = make(map[string]any)
			}
			for k, v := range out {
				reqData.ScriptOutput[k] = v
			}

		case models.PipelineStepValidation:
			result, trace := validation.RunRule(item.rule, reqData)
			valTraces = append(valTraces, trace)
			if reqData.ValidationOutput == nil {
				reqData.ValidationOutput = make(map[string]*models.ValidationResult)
			}
			reqData.ValidationOutput[item.rule.Name] = result
			isAbort := result.Status == "fail"
			pipelineItems = append(pipelineItems, models.PipelineTraceItem{
				Type:       models.PipelineStepValidation,
				Validation: &valTraces[len(valTraces)-1],
				Aborted:    isAbort,
			})
			if isAbort {
				aborted = true
				return
			}

		case models.PipelineStepCollection:
			if collReq == nil {
				continue
			}
			out, trace, _ := e.collectionExecutor.RunOneMapping(ctx, item.mapping, collReq, sess)
			trace.Scope = scope
			collTraces = append(collTraces, trace)
			pipelineItems = append(pipelineItems, models.PipelineTraceItem{
				Type:       models.PipelineStepCollection,
				Collection: &collTraces[len(collTraces)-1],
			})
			if reqData.CollectionOutput == nil {
				reqData.CollectionOutput = make(map[string]any)
			}
			for k, v := range out {
				reqData.CollectionOutput[k] = v
			}

		case models.PipelineStepState:
			// The session is read at each step: an earlier collection
			// step may have created it.
			mc.vals.reqData = reqData
			reqData.StateOutput = mc.run.output
			tr := e.runOneMachineBinding(view, mc.specID, scope, item.machine, mc.vals, sess, mc.run)
			pipelineItems = append(pipelineItems, models.PipelineTraceItem{
				Type:  models.PipelineStepState,
				State: &tr,
			})
		}
	}
	return
}

// recordUnmatchedTrace records a trace for requests that don't match any operation
// This helps debug requests that are failing to match
func (e *Engine) recordUnmatchedTrace(view catalog.Reader, r *http.Request, requestBody string, startTime time.Time) {
	// Check if any enabled spec has tracing enabled
	var tracingEnabled bool
	for _, spec := range view.Specs() {
		if spec.Enabled && spec.Tracing {
			tracingEnabled = true
			break
		}
	}

	capture := captureFrom(r.Context())
	if !tracingEnabled && capture == nil {
		return
	}

	duration := time.Since(startTime)

	trace := &models.Trace{
		SpecID:        "",
		SpecName:      "[Unmatched]",
		OperationID:   "",
		OperationPath: "",
		Timestamp:     startTime,
		Duration:      duration.Nanoseconds(),
		MatchedConfig: "no-match",
		Request: models.TraceRequest{
			Method:  r.Method,
			URL:     r.URL.String(),
			Path:    r.URL.Path,
			Query:   r.URL.Query(),
			Headers: r.Header,
			Body:    requestBody,
		},
		Response: models.TraceResponse{
			StatusCode: http.StatusNotFound,
			Headers:    map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}},
			Body:       "404 page not found\n",
		},
	}
	if capture != nil {
		if trace.ID == "" {
			trace.ID = uuid.New().String()
		}
		capture.set(trace, true)
	}
	if tracingEnabled {
		e.tracingService.RecordTrace(trace)
	}
}
