package scripting

import (
	"context"
	"fmt"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
)

const defaultTimeoutMs = 100

// ScriptEngine manages script compilation, caching, and execution for the proxy pipeline.
type ScriptEngine struct {
	globalStore      store.GlobalStoreBackend // optional; seeded into ephemeral sessions for test execution
	collBackend      store.CollectionBackend  // optional; wired to store.collection() in scripts
	runner           *StarlarkRunner
	cache            *compiledCache
	defaultTimeoutMs int
}

// NewScriptEngine creates a ScriptEngine. Methods that run bindings read
// scripts from the Source they are given. defaultTimeout controls the execution timeout per script (in milliseconds) when
// a script has Timeout = 0.
func NewScriptEngine(defaultTimeout int) *ScriptEngine {
	if defaultTimeout <= 0 {
		defaultTimeout = defaultTimeoutMs
	}
	return &ScriptEngine{
		runner:           &StarlarkRunner{},
		cache:            newCompiledCache(),
		defaultTimeoutMs: defaultTimeout,
	}
}

// SetGlobalStore wires the GlobalStore into the engine so that TestScript can
// seed its ephemeral session with the current store snapshot.
func (e *ScriptEngine) SetGlobalStore(gs store.GlobalStoreBackend) {
	e.globalStore = gs
}

// SetCollectionBackend wires the CollectionBackend into the engine so that
// store.collection("name") works inside scripts.
func (e *ScriptEngine) SetCollectionBackend(cb store.CollectionBackend) {
	e.collBackend = cb
}

// Source is what the engine reads scripts and their bindings from.
// catalog.Reader implements it; pass the view taken for the request.
type Source interface {
	Script(id string) (*models.Script, bool)
	Bindings(scope models.Scope) []*models.ScriptBinding
}

// RunBindings executes the enabled bindings attached to scope (a spec,
// operation or response config), in the order src lists them. It returns:
//   - a map of outputKey → script result (empty map if no bindings or all failed)
//   - a slice of ScriptTrace records for tracing/debugging
//
// Bindings whose script is missing or disabled are skipped.
// sess may be nil (Phase 1 behaviour — no store access injected).
// Errors in individual scripts are captured in the trace and do not abort execution.
func (e *ScriptEngine) RunBindings(
	ctx context.Context,
	src Source,
	scope models.Scope,
	input *ScriptInput,
	sess store.SessionState,
) (map[string]any, []models.ScriptTrace) {
	output := make(map[string]any)
	var traces []models.ScriptTrace

	for _, binding := range src.Bindings(scope) {
		if !binding.Enabled {
			continue
		}
		script, ok := src.Script(binding.ScriptID)
		if !ok || !script.Enabled {
			continue
		}
		traces = append(traces, e.run(ctx, binding, script, input, sess, output))
	}
	return output, traces
}

// RunOneBinding executes a single ScriptBinding and returns its output
// and trace. Used by the mixed-order pipeline runner in proxy/engine.go.
// The caller is responsible for checking binding.Enabled before calling.
// A missing script is reported in the trace; a disabled one is skipped.
func (e *ScriptEngine) RunOneBinding(
	ctx context.Context,
	src Source,
	binding *models.ScriptBinding,
	input *ScriptInput,
	sess store.SessionState,
) (map[string]any, models.ScriptTrace) {
	output := make(map[string]any)
	script, ok := src.Script(binding.ScriptID)
	if !ok {
		return output, models.ScriptTrace{
			BindingID: binding.ID,
			OutputKey: binding.OutputKey,
			Error:     fmt.Sprintf("script %q not found", binding.ScriptID),
		}
	}
	if !script.Enabled {
		return output, models.ScriptTrace{BindingID: binding.ID, OutputKey: binding.OutputKey}
	}
	return output, e.run(ctx, binding, script, input, sess, output)
}

// run compiles (or takes from the cache) and executes script for binding,
// storing a successful result in output under the binding's output key.
func (e *ScriptEngine) run(
	ctx context.Context,
	binding *models.ScriptBinding,
	script *models.Script,
	input *ScriptInput,
	sess store.SessionState,
	output map[string]any,
) models.ScriptTrace {
	st := models.ScriptTrace{
		BindingID:  binding.ID,
		ScriptID:   script.ID,
		ScriptName: script.Name,
		OutputKey:  binding.OutputKey,
	}

	compiled, cacheHit := e.cache.Get(script.ID, script.UpdatedAt)
	if !cacheHit {
		var compileErr error
		compiled, compileErr = e.runner.Compile(script.ID, script.Source)
		if compileErr != nil {
			st.Error = compileErr.Error()
			return st
		}
		e.cache.Set(script.ID, script.UpdatedAt, compiled)
	}

	timeoutMs := script.Timeout
	if timeoutMs <= 0 {
		timeoutMs = e.defaultTimeoutMs
	}

	var accessLog []models.StoreAccessEvent
	var logBuf []string

	start := time.Now()
	result, execErr := compiled.Execute(ctx, input, timeoutMs, sess, &accessLog, &logBuf, e.collBackend)
	st.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0

	if execErr != nil {
		st.Error = execErr.Error()
	} else {
		st.Output = result
		output[binding.OutputKey] = result
	}
	if len(logBuf) > 0 {
		st.Logs = logBuf
	}
	return st
}

// Used for /validate endpoint. Returns a compile error string, or "" if valid.
func (e *ScriptEngine) CompileAndValidate(scriptID, source string) error {
	_, err := e.runner.Compile(scriptID, source)
	return err
}

// RunSource compiles and executes raw Starlark source without using or populating the cache.
// Used for test-source requests where the source changes on every call.
func (e *ScriptEngine) RunSource(
	ctx context.Context,
	source string,
	timeoutMs int,
	input *ScriptInput,
) (any, []string, float64, error) {
	compiled, err := e.runner.Compile("_adhoc", source)
	if err != nil {
		return nil, nil, 0, err
	}

	if timeoutMs <= 0 {
		timeoutMs = e.defaultTimeoutMs
	}

	var snapshot map[string]any
	if e.globalStore != nil {
		snapshot = e.globalStore.Snapshot()
	}
	ephemeral := store.NewEphemeralSession(snapshot)

	var accessLog []models.StoreAccessEvent
	var logBuf []string
	start := time.Now()
	result, execErr := compiled.Execute(ctx, input, timeoutMs, ephemeral, &accessLog, &logBuf, e.collBackend)
	durationMs := float64(time.Since(start).Microseconds()) / 1000.0

	return result, logBuf, durationMs, execErr
}

// TestScript compiles (or uses cache) and executes a script with a provided input.
// Used for the /test endpoint.
func (e *ScriptEngine) TestScript(
	ctx context.Context,
	script *models.Script,
	input *ScriptInput,
) (any, []string, float64, error) {
	compiled, cacheHit := e.cache.Get(script.ID, script.UpdatedAt)
	if !cacheHit {
		var err error
		compiled, err = e.runner.Compile(script.ID, script.Source)
		if err != nil {
			return nil, nil, 0, err
		}
		e.cache.Set(script.ID, script.UpdatedAt, compiled)
	}

	timeoutMs := script.Timeout
	if timeoutMs <= 0 {
		timeoutMs = e.defaultTimeoutMs
	}

	// Create a throwaway session seeded from the current GlobalStore snapshot
	// (if available) so store.get/set/has work correctly during test execution.
	// All mutations are discarded when the session goes out of scope — they
	// never reach the GlobalStore.
	var snapshot map[string]any
	if e.globalStore != nil {
		snapshot = e.globalStore.Snapshot()
	}
	ephemeral := store.NewEphemeralSession(snapshot)

	var accessLog []models.StoreAccessEvent
	var logBuf []string
	start := time.Now()
	result, err := compiled.Execute(ctx, input, timeoutMs, ephemeral, &accessLog, &logBuf, e.collBackend)
	durationMs := float64(time.Since(start).Microseconds()) / 1000.0

	return result, logBuf, durationMs, err
}
