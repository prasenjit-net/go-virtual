package admin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/scripting"
	"github.com/prasenjit/go-virtual/internal/statemachine"
	"github.com/prasenjit/go-virtual/internal/store"
)

// Scripts and AI scenarios are global; bindings attach scripts to a scope.

// ── Scripts ─────────────────────────────────────────────────────────────

func (s *Service) compile(id, source string) error {
	if source == "" {
		return nil
	}
	if s.scripts == nil {
		return Invalid("scripting is not available on this server")
	}
	if err := s.scripts.CompileAndValidate(id, source); err != nil {
		return &CompileError{Msg: err.Error()}
	}
	return nil
}

// CreateScript stores a new script. Its source must compile.
func (s *Service) CreateScript(ctx context.Context, in models.ScriptInput) (*models.Script, error) {
	if in.Name == "" {
		return nil, Invalid("name is required")
	}
	if err := s.compile("validate", in.Source); err != nil {
		return nil, err
	}
	now := time.Now()
	script := &models.Script{
		ID: NewID(), Name: in.Name, Description: in.Description, Source: in.Source,
		Timeout: in.Timeout, Enabled: in.Enabled, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error { return tx.Insert(script) }); err != nil {
		return nil, err
	}
	return script, nil
}

// UpdateScript changes script id: an empty name or source keeps the stored
// one, a negative timeout keeps the stored one, and description and enabled
// are set as given. The source must compile.
func (s *Service) UpdateScript(ctx context.Context, id string, rev int64, in models.ScriptInput) (*models.Script, error) {
	var stored *models.Script
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		existing, found := tx.Script(id)
		if !found {
			return NotFound("script not found")
		}
		source := in.Source
		if source == "" {
			source = existing.Source
		}
		if err := s.compile(id, source); err != nil {
			return err
		}
		if in.Name != "" {
			existing.Name = in.Name
		}
		existing.Description = in.Description
		existing.Source = source
		if in.Timeout >= 0 {
			existing.Timeout = in.Timeout
		}
		existing.Enabled = in.Enabled
		existing.UpdatedAt = time.Now()
		existing.Rev = rev
		if err := tx.Put(existing); err != nil {
			return err
		}
		stored = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// ScriptTest runs a stored script (ScriptID) or raw source (Source).
type ScriptTest struct {
	ScriptID string
	Source   string
	// Timeout in ms, for Source; 0 means the default.
	Timeout int
	// Input is the request the script sees; nil means an empty one.
	Input *scripting.ScriptInput
	// SpecID, when set, gives the script that spec's state machines, with
	// instances that live only for the test.
	SpecID string
}

// ScriptTestResult is what a test run returned. Error is set (and Output
// nil) when the script failed.
type ScriptTestResult struct {
	Output     any      `json:"output"`
	DurationMs float64  `json:"durationMs"`
	Logs       []string `json:"logs"`
	Error      *string  `json:"error"`
}

// testSessionID is the session a script test runs in, for session machines.
const testSessionID = "script-test"

// TestScript runs t and stores nothing: store writes go to a throwaway
// session and state machine instances to a throwaway store.
func (s *Service) TestScript(ctx context.Context, t ScriptTest) (*ScriptTestResult, error) {
	if s.scripts == nil {
		return nil, Invalid("scripting is not available on this server")
	}
	view := s.cat.View()
	var script *models.Script
	if t.ScriptID != "" {
		sc, ok := view.Script(t.ScriptID)
		if !ok {
			return nil, NotFound("script not found")
		}
		script = sc
	} else if t.Source == "" {
		return nil, Invalid("source is required")
	}
	input := t.Input
	if input == nil {
		input = &scripting.ScriptInput{Path: map[string]string{}, Query: map[string]string{}, Header: map[string]string{}}
	}
	if t.SpecID != "" {
		if _, ok := view.Spec(t.SpecID); !ok {
			return nil, Invalid("specId: spec not found")
		}
		specID := t.SpecID
		input.Machines = &statemachine.ScriptMachines{
			Service: statemachine.NewService(store.NewMemoryStateBackend(), statemachine.ServiceOptions{}),
			Lookup:  func(name string) (*models.StateMachine, bool) { return view.StateMachineByName(specID, name) },
			Session: func() string { return testSessionID },
		}
	}
	var (
		output any
		logs   []string
		ms     float64
		err    error
	)
	if script != nil {
		output, logs, ms, err = s.scripts.TestScript(ctx, script, input)
	} else {
		output, logs, ms, err = s.scripts.RunSource(ctx, t.Source, t.Timeout, input)
	}
	res := &ScriptTestResult{Output: output, DurationMs: ms, Logs: logs}
	if err != nil {
		msg := err.Error()
		res.Error, res.Output = &msg, nil
	}
	return res, nil
}

// ── AI scenarios ────────────────────────────────────────────────────────

// NormalizeAIScenario trims a scenario's text fields, normalises its kind
// and checks its numbers.
func NormalizeAIScenario(sc *models.AIScenario) error {
	sc.Name = strings.TrimSpace(sc.Name)
	sc.Description = strings.TrimSpace(sc.Description)
	sc.Instructions = strings.TrimSpace(sc.Instructions)
	sc.ResponseKind = models.NormalizeAIScenarioKind(sc.ResponseKind)
	switch {
	case sc.Name == "":
		return Invalid("scenario name is required")
	case sc.StatusCode < 0 || sc.StatusCode > 999:
		return Invalid(fmt.Sprintf("scenario %q has invalid status code %d", sc.Name, sc.StatusCode))
	case sc.Count < 0:
		return Invalid(fmt.Sprintf("scenario %q count must be zero or greater", sc.Name))
	}
	return nil
}

// CreateAIScenario stores a new global AI scenario. A scenario with the
// same name (ignoring case) is refused by the catalog.
func (s *Service) CreateAIScenario(ctx context.Context, sc models.AIScenario) (*models.AIScenario, error) {
	if err := NormalizeAIScenario(&sc); err != nil {
		return nil, err
	}
	now := time.Now()
	sc.ID, sc.CreatedAt, sc.UpdatedAt, sc.Rev = uuid.NewString(), now, now, 0
	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error { return tx.Insert(&sc) }); err != nil {
		return nil, err
	}
	return &sc, nil
}

// UpdateAIScenario replaces scenario id with sc.
func (s *Service) UpdateAIScenario(ctx context.Context, id string, rev int64, sc models.AIScenario) (*models.AIScenario, error) {
	if err := NormalizeAIScenario(&sc); err != nil {
		return nil, err
	}
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		current, found := tx.AIScenario(id)
		if !found {
			return NotFound("Scenario not found")
		}
		sc.ID, sc.CreatedAt, sc.UpdatedAt, sc.Rev = current.ID, current.CreatedAt, time.Now(), rev
		return tx.Put(&sc)
	})
	if err != nil {
		return nil, err
	}
	return &sc, nil
}
