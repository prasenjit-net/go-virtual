package statemachine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/condition"
	"github.com/prasenjit/go-virtual/internal/models"
)

// Result statuses.
const (
	StatusApplied   = "applied"
	StatusRejected  = "rejected"
	StatusDuplicate = "duplicate"
	StatusSkipped   = "skipped"
	StatusError     = "error"
	StatusFound     = "found"
	StatusNotFound  = "not_found"
)

// Result reasons.
const (
	ReasonNoTransition        = "no_transition"
	ReasonFinalState          = "final_state"
	ReasonUnknownState        = "unknown_state"
	ReasonNotFound            = "not_found"
	ReasonInvalidEvent        = "invalid_event"
	ReasonInvalidAttribute    = "invalid_attribute"
	ReasonMissingAttribute    = "missing_attribute"
	ReasonLimitExceeded       = "limit_exceeded"
	ReasonIdempotencyConflict = "idempotency_conflict"
	ReasonNoSession           = "no_session"
	ReasonConflict            = "conflict"
	ReasonNoKey               = "no_key"
	ReasonDisabled            = "disabled"
)

// Limits on an instance and on an event.
const (
	MaxAttributes      = 64   // stored attributes per instance
	MaxStringBytes     = 4096 // per stored string value
	MaxKeyBytes        = 256  // instance key and idempotency key
	MaxEventAttributes = 256  // attributes on one event
	MaxHistory         = 50   // history entries kept per instance
	MaxIdempotencyKeys = 100  // idempotency records kept per instance
)

// An Event is sent to one instance.
type Event struct {
	Name string
	// Attributes are the event's values: string, number, bool or nil. Guards
	// can read any of them; only declared attributes can be stored.
	Attributes     map[string]any
	IdempotencyKey string
}

// A Candidate is a transition that matched the event and the state, and
// whether its guard held. It explains a result in traces and the simulator.
type Candidate struct {
	Transition string `json:"transition"`
	To         string `json:"to"`
	GuardHeld  bool   `json:"guardHeld"`
}

// Result is the outcome of Apply or Query.
type Result struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Detail says what a rejection is about, such as the attribute name. It
	// never holds a value from the event.
	Detail        string `json:"detail,omitempty"`
	State         string `json:"state,omitempty"`
	PreviousState string `json:"previousState,omitempty"`
	Event         string `json:"event,omitempty"`
	Transition    string `json:"transition,omitempty"`
	Created       bool   `json:"created,omitempty"`
	Key           string `json:"key,omitempty"`
	Version       int64  `json:"version"`
	EventCount    int64  `json:"eventCount"`
	// Attributes are the instance's attributes as read: stored values
	// converted to their declared type, and defaults for the rest.
	Attributes map[string]any `json:"attributes,omitempty"`
	Candidates []Candidate    `json:"candidates,omitempty"`
}

// Output returns the result as templates and conditions see it. Every
// field is always there, empty when it does not apply, so a template never
// prints "<no value>" for a result.
func (r Result) Output() map[string]any {
	attrs := r.Attributes
	if attrs == nil {
		attrs = map[string]any{}
	}
	return map[string]any{
		"_status":       r.Status,
		"reason":        r.Reason,
		"detail":        r.Detail,
		"state":         r.State,
		"previousState": r.PreviousState,
		"event":         r.Event,
		"transition":    r.Transition,
		"created":       r.Created,
		"key":           r.Key,
		"version":       r.Version,
		"eventCount":    r.EventCount,
		"attributes":    attrs,
	}
}

// Rejection builds a result for an event that never reached a machine, such
// as one without a session or a key.
func Rejection(status, reason string) Result { return Result{Status: status, Reason: reason} }

// Query reads an instance. inst is nil when there is none.
func Query(m *models.StateMachine, inst *models.StateInstance, key string) Result {
	if inst == nil {
		return Result{Status: StatusNotFound, Key: key}
	}
	return Result{
		Status:     StatusFound,
		State:      inst.State,
		Key:        inst.Key,
		Version:    inst.Version,
		EventCount: inst.EventCount,
		Attributes: View(m, inst.Attributes),
	}
}

// View returns attributes as an instance exposes them: every declared
// attribute that is stored, converted to its declared type (null when it no
// longer converts, after a type change), and the default of every declared
// attribute that is not. Stored attributes the machine no longer declares are
// left out.
func View(m *models.StateMachine, stored map[string]any) map[string]any {
	out := make(map[string]any, len(m.Attributes))
	for _, a := range m.Attributes {
		if v, ok := stored[a.Name]; ok {
			c, err := Convert(a.Type, v)
			if err != nil {
				c = nil
			}
			out[a.Name] = c
		} else if a.Default != nil {
			out[a.Name] = a.Default
		}
	}
	return out
}

// Apply sends event ev to instance inst of machine m, which must be
// normalised and free of lint errors, as every machine in the catalog is.
// inst is nil when the instance does not exist yet; key is its key either
// way. Apply does no I/O and never changes inst: it returns the new instance
// to store when the result is "applied", and nil otherwise.
func Apply(m *models.StateMachine, inst *models.StateInstance, key string, ev Event, now time.Time) (*models.StateInstance, Result) {
	res := Result{Key: key, Event: ev.Name}
	reject := func(reason, detail string) (*models.StateInstance, Result) {
		res.Status, res.Reason, res.Detail = StatusRejected, reason, detail
		if inst != nil {
			res.State = inst.State
			res.Version, res.EventCount = inst.Version, inst.EventCount
			res.Attributes = View(m, inst.Attributes)
		}
		return nil, res
	}

	switch {
	case key == "":
		res.Status, res.Reason = StatusError, ReasonNoKey
		return nil, res
	case len(key) > MaxKeyBytes:
		return reject(ReasonLimitExceeded, "key")
	case len(ev.IdempotencyKey) > MaxKeyBytes:
		return reject(ReasonLimitExceeded, "idempotencyKey")
	case !ValidName(ev.Name):
		return reject(ReasonInvalidEvent, "")
	case len(ev.Attributes) > MaxEventAttributes:
		return reject(ReasonLimitExceeded, "attributes")
	}
	attrs, bad := normalizeEvent(ev.Attributes)
	if bad != "" {
		return reject(ReasonInvalidAttribute, bad)
	}
	ev.Attributes = attrs

	created := false
	if inst == nil {
		if m.OnMissingInstance == models.OnMissingReject {
			return reject(ReasonNotFound, "")
		}
		created = true
		inst = &models.StateInstance{
			MachineID:  m.ID,
			Key:        key,
			State:      m.InitialState,
			Attributes: map[string]any{},
			CreatedAt:  now,
		}
	}

	var hash string
	if ev.IdempotencyKey != "" {
		hash = eventHash(ev)
		for _, rec := range inst.Idempotency {
			if rec.Key != ev.IdempotencyKey {
				continue
			}
			if rec.Hash != hash {
				return reject(ReasonIdempotencyConflict, "")
			}
			res.Status = StatusDuplicate
			res.State, res.PreviousState, res.Transition = rec.State, rec.PreviousState, rec.Transition
			res.Version, res.EventCount = inst.Version, inst.EventCount
			res.Attributes = View(m, inst.Attributes)
			return nil, res
		}
	}

	t, candidates := selectTransition(m, inst, ev)
	res.Candidates = candidates
	if t == nil {
		reason := ReasonNoTransition
		if s := m.State(inst.State); s == nil {
			reason = ReasonUnknownState
		} else if s.Final {
			reason = ReasonFinalState
		}
		if created {
			// Nothing was stored: report the instance as missing.
			inst = nil
			res.State = m.InitialState
		}
		return reject(reason, "")
	}

	next := inst.Clone()
	next.Attributes = declaredOnly(m, inst.Attributes)
	for _, r := range t.Store {
		if reason, detail := applyStore(m, next, inst, key, ev, r, now); reason != "" {
			if created {
				inst = nil
			}
			return reject(reason, detail)
		}
	}
	if len(next.Attributes) > MaxAttributes {
		return reject(ReasonLimitExceeded, "attributes")
	}

	next.MachineID = m.ID
	next.Key = key
	next.State = t.To
	entered := now
	next.StateSince = &entered
	next.Version = inst.Version + 1
	next.EventCount = inst.EventCount + 1
	next.MachineRev = m.Rev
	next.UpdatedAt = now
	next.History = appendBounded(next.History, models.StateHistoryEntry{
		At: now, Event: ev.Name, Transition: t.ID, From: inst.State, To: t.To,
	}, MaxHistory)
	if ev.IdempotencyKey != "" {
		next.Idempotency = appendBounded(next.Idempotency, models.IdempotencyRecord{
			Key: ev.IdempotencyKey, Hash: hash, Event: ev.Name, Transition: t.ID,
			PreviousState: inst.State, State: t.To, At: now,
		}, MaxIdempotencyKeys)
	}

	res.Status = StatusApplied
	res.State, res.PreviousState, res.Transition = next.State, inst.State, t.ID
	res.Created = created
	res.Version, res.EventCount = next.Version, next.EventCount
	res.Attributes = View(m, next.Attributes)
	return next, res
}

// normalizeEvent converts event attribute values to the scalar types an
// instance holds. It returns the name of the first attribute that is not a
// scalar, in name order so the answer does not depend on map order.
func normalizeEvent(in map[string]any) (map[string]any, string) {
	names := make([]string, 0, len(in))
	for k := range in {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make(map[string]any, len(in))
	for _, k := range names {
		v, ok := NormalizeValue(in[k])
		if !ok {
			return nil, k
		}
		out[k] = v
	}
	return out, ""
}

// eventHash identifies an event's name and attributes for idempotency.
// encoding/json sorts map keys, so the hash does not depend on map order.
func eventHash(ev Event) string {
	b, _ := json.Marshal(struct {
		Name       string         `json:"n"`
		Attributes map[string]any `json:"a"`
	}{ev.Name, ev.Attributes})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// selectTransition returns the first candidate transition whose guard holds,
// and every candidate tried. A transition is a candidate when its event is
// ev.Name or "*" and its sources include the state: "*" stands for every
// state that is not final, including one the machine no longer has.
func selectTransition(m *models.StateMachine, inst *models.StateInstance, ev Event) (*models.MachineTransition, []Candidate) {
	state := m.State(inst.State)
	var tried []Candidate
	for i := range m.Transitions {
		t := &m.Transitions[i]
		if t.After != "" || (t.Event != ev.Name && t.Event != models.AnyState) {
			continue
		}
		if !fromMatches(t.From, inst.State, state) {
			continue
		}
		held := evalGuard(m, inst, ev, t.Guard)
		tried = append(tried, Candidate{Transition: t.ID, To: t.To, GuardHeld: held})
		if held {
			return t, tried
		}
	}
	return nil, tried
}

func fromMatches(from []string, name string, state *models.MachineState) bool {
	for _, f := range from {
		if f == models.AnyState {
			return state == nil || !state.Final
		}
		if f == name && state != nil {
			return true
		}
	}
	return false
}

var guardEvaluator = condition.NewEvaluator()

// evalGuard evaluates a guard against the event and the instance as it was
// before the event.
func evalGuard(m *models.StateMachine, inst *models.StateInstance, ev Event, guard *models.ConditionNode) bool {
	if guard == nil {
		return true
	}
	view := View(m, inst.Attributes)
	return guardEvaluator.EvaluateTreeFunc(guard, func(source, key string) string {
		switch source {
		case models.GuardSourceEvent:
			if v, ok := ev.Attributes[key]; ok {
				return Format(v)
			}
		case models.GuardSourceAttribute:
			if v, ok := view[key]; ok {
				return Format(v)
			}
		case models.GuardSourceInstance:
			switch key {
			case models.GuardInstanceState:
				return inst.State
			case models.GuardInstanceKey:
				return inst.Key
			case models.GuardInstanceEventCount:
				return strconv.FormatInt(inst.EventCount, 10)
			}
		}
		return ""
	})
}

// Format renders a value for a condition: null as "null", numbers without a
// trailing ".0", and booleans as "true" or "false". A missing value is "", so
// "exists" holds for null.
func Format(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return fmt.Sprint(v)
}

// declaredOnly returns the stored attributes the machine still declares,
// converted to their declared type; a value that no longer converts is null.
func declaredOnly(m *models.StateMachine, stored map[string]any) map[string]any {
	out := make(map[string]any, len(stored))
	for _, a := range m.Attributes {
		if v, ok := stored[a.Name]; ok {
			c, err := Convert(a.Type, v)
			if err != nil {
				c = nil
			}
			out[a.Name] = c
		}
	}
	return out
}

// applyStore runs one store rule on next. prev is the instance before the
// event: attribute copies read from it, so the order of rules that copy does
// not matter. It returns a rejection reason and detail, or "" when the rule
// was applied or skipped.
func applyStore(m *models.StateMachine, next, prev *models.StateInstance, key string, ev Event, r models.StoreRule, now time.Time) (string, string) {
	attr := m.Attribute(r.Attribute)
	if attr == nil {
		// Lint refuses this; a machine edited under a running request is the
		// only way here.
		return ReasonInvalidAttribute, r.Attribute
	}
	if r.Op == models.StoreUnset {
		delete(next.Attributes, attr.Name)
		return "", ""
	}

	v, ok := storeValue(m, prev, key, ev, r, now)
	if !ok {
		if r.Required {
			return ReasonMissingAttribute, r.Key
		}
		return "", ""
	}

	switch r.Op {
	case models.StoreSet:
		c, err := Convert(attr.Type, v)
		if err != nil {
			return ReasonInvalidAttribute, attr.Name
		}
		if s, isString := c.(string); isString && len(s) > MaxStringBytes {
			return ReasonLimitExceeded, attr.Name
		}
		next.Attributes[attr.Name] = c
	case models.StoreIncrement:
		by, err := Convert(models.AttrNumber, v)
		if err != nil {
			return ReasonInvalidAttribute, attr.Name
		}
		if by == nil {
			return "", "" // "" or null adds nothing
		}
		cur, _ := next.Attributes[attr.Name].(float64)
		if _, stored := next.Attributes[attr.Name]; !stored {
			cur, _ = attr.Default.(float64)
		}
		sum := cur + by.(float64)
		if math.IsInf(sum, 0) {
			return ReasonLimitExceeded, attr.Name
		}
		next.Attributes[attr.Name] = sum
	default:
		return ReasonInvalidAttribute, attr.Name
	}
	return "", ""
}

// storeValue reads the value a store rule writes. ok is false when the value
// is missing.
func storeValue(m *models.StateMachine, prev *models.StateInstance, key string, ev Event, r models.StoreRule, now time.Time) (any, bool) {
	switch r.From {
	case models.StoreFromEvent:
		v, ok := ev.Attributes[r.Key]
		return v, ok
	case models.StoreFromAttribute:
		v, ok := View(m, prev.Attributes)[r.Key]
		return v, ok
	case models.StoreFromLiteral:
		return r.Value, true
	case models.StoreFromMeta:
		switch r.Key {
		case models.StoreMetaNow:
			return now.UTC().Format(time.RFC3339Nano), true
		case models.StoreMetaEvent:
			return ev.Name, true
		case models.StoreMetaPreviousState:
			return prev.State, true
		case models.StoreMetaKey:
			return key, true
		case models.StoreMetaIdempotencyKey:
			if ev.IdempotencyKey == "" {
				return nil, true
			}
			return ev.IdempotencyKey, true
		}
	}
	return nil, false
}

// ErrConvert means a value does not convert to an attribute's type.
var ErrConvert = errors.New("value does not fit the attribute type")

// Convert converts a scalar to an attribute type. null stays null for every
// type. Strings from paths, queries and headers convert to numbers and
// booleans, and "" converts to null for them. Numbers and booleans convert to
// strings.
func Convert(typ string, v any) (any, error) {
	v, ok := NormalizeValue(v)
	if !ok {
		return nil, ErrConvert
	}
	if v == nil {
		return nil, nil
	}
	switch typ {
	case models.AttrString:
		if _, isString := v.(string); isString {
			return v, nil
		}
		return Format(v), nil
	case models.AttrNumber:
		switch x := v.(type) {
		case float64:
			return x, nil
		case string:
			s := strings.TrimSpace(x)
			if s == "" {
				return nil, nil
			}
			f, err := strconv.ParseFloat(s, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, ErrConvert
			}
			return f, nil
		}
	case models.AttrBoolean:
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			switch strings.ToLower(strings.TrimSpace(x)) {
			case "":
				return nil, nil
			case "true":
				return true, nil
			case "false":
				return false, nil
			}
		}
	}
	return nil, ErrConvert
}

func appendBounded[T any](list []T, v T, limit int) []T {
	list = append(list, v)
	if len(list) > limit {
		list = append([]T(nil), list[len(list)-limit:]...)
	}
	return list
}

// A Step is one step of a simulation and what it did.
type Step struct {
	Event Event `json:"-"`
	// Wait is how long the step let pass; zero for an event.
	Wait     time.Duration         `json:"-"`
	Result   Result                `json:"result"`
	Instance *models.StateInstance `json:"instance,omitempty"`
	// Timed lists the timed transitions taken in the step: those that fell
	// due during a wait, or before an event.
	Timed []TimedStep `json:"timed,omitempty"`
}

// A SimInput is one step to simulate: an event, or, when Wait is set, time
// passing.
type SimInput struct {
	Event Event
	Wait  time.Duration
}

// ReasonNothingDue says a wait took no timed transition.
const ReasonNothingDue = "nothing_due"

// Simulate sends events one after another to an instance, starting from
// start (nil for a new instance), exactly as Apply would. Nothing is stored.
// Each step holds the instance after it, which is the previous one when the
// event was not applied.
func Simulate(m *models.StateMachine, start *models.StateInstance, key string, events []Event, now time.Time) []Step {
	inputs := make([]SimInput, len(events))
	for i, ev := range events {
		inputs[i] = SimInput{Event: ev}
	}
	return SimulateSteps(m, start, key, inputs, now)
}

// SimulateSteps is Simulate with waits: a wait moves the clock on and takes
// the timed transitions that fall due, as a later read would.
func SimulateSteps(m *models.StateMachine, start *models.StateInstance, key string, inputs []SimInput, now time.Time) []Step {
	cur := start.Clone()
	steps := make([]Step, 0, len(inputs))
	for _, in := range inputs {
		if in.Wait > 0 {
			now = now.Add(in.Wait)
			next, timed := Advance(m, cur, now)
			steps = append(steps, Step{Wait: in.Wait, Result: waitResult(m, cur, next, timed, key), Instance: next.Clone(), Timed: timed})
			cur = next
			continue
		}
		advanced, timed := Advance(m, cur, now)
		next, res := Apply(m, advanced, key, in.Event, now)
		cur = advanced
		if next != nil {
			cur = next
		}
		steps = append(steps, Step{Event: in.Event, Result: res, Instance: cur.Clone(), Timed: timed})
	}
	return steps
}

// waitResult describes a wait: applied when it took timed transitions.
func waitResult(m *models.StateMachine, before, after *models.StateInstance, timed []TimedStep, key string) Result {
	if after == nil {
		return Result{Status: StatusSkipped, Reason: ReasonNotFound, Key: key}
	}
	res := Result{
		Status: StatusSkipped, Reason: ReasonNothingDue, State: after.State, Key: key,
		Version: after.Version, EventCount: after.EventCount, Attributes: View(m, after.Attributes),
	}
	if len(timed) > 0 {
		res.Status, res.Reason = StatusApplied, ""
		res.PreviousState = before.State
		res.Transition = timed[len(timed)-1].Transition
	}
	return res
}

// MinAfter and MaxAfter bound a timed transition's delay.
const (
	MinAfter = 100 * time.Millisecond
	MaxAfter = 366 * 24 * time.Hour
)

// MaxTimedSteps bounds how many timed transitions one Advance takes, so a
// timed self-loop read long after cannot run for ever; the next read goes on.
const MaxTimedSteps = 100

// AfterOf returns a timed transition's delay. ok is false for an event
// transition, or a delay that does not parse.
func AfterOf(t *models.MachineTransition) (time.Duration, bool) {
	if t.After == "" {
		return 0, false
	}
	d, err := time.ParseDuration(t.After)
	if err != nil || d <= 0 {
		return 0, false
	}
	return d, true
}

// A TimedStep is one timed transition Advance took.
type TimedStep struct {
	Transition string    `json:"transition"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	At         time.Time `json:"at"`
}

// Advance takes the timed transitions that fell due by now, each at the
// time it fell due, so a chain of them ends where it would have had each
// been taken on time. From a state, the transition due first whose guard
// holds is taken; ties go to the one listed first. inst is returned
// unchanged (not copied) when nothing was due, and nil stays nil.
func Advance(m *models.StateMachine, inst *models.StateInstance, now time.Time) (*models.StateInstance, []TimedStep) {
	if inst == nil || !hasTimed(m) {
		return inst, nil
	}
	cur := inst
	var steps []TimedStep
	for len(steps) < MaxTimedSteps {
		t, due := dueTransition(m, cur, now)
		if t == nil {
			break
		}
		next := cur.Clone()
		next.Attributes = declaredOnly(m, cur.Attributes)
		ev := Event{Attributes: map[string]any{}}
		failed := false
		for _, r := range t.Store {
			if reason, _ := applyStore(m, next, cur, cur.Key, ev, r, due); reason != "" {
				failed = true
				break
			}
		}
		if failed {
			break
		}
		next.State = t.To
		at := due
		next.StateSince = &at
		next.Version = cur.Version + 1
		next.MachineRev = m.Rev
		next.UpdatedAt = due
		next.History = appendBounded(next.History, models.StateHistoryEntry{
			At: due, Transition: t.ID, From: cur.State, To: t.To,
		}, MaxHistory)
		steps = append(steps, TimedStep{Transition: t.ID, From: cur.State, To: t.To, At: due})
		cur = next
	}
	return cur, steps
}

func hasTimed(m *models.StateMachine) bool {
	for i := range m.Transitions {
		if m.Transitions[i].After != "" {
			return true
		}
	}
	return false
}

// dueTransition returns the timed transition inst takes next, and when it
// fell due, or nil when none is due by now.
func dueTransition(m *models.StateMachine, inst *models.StateInstance, now time.Time) (*models.MachineTransition, time.Time) {
	state := m.State(inst.State)
	since := inst.EnteredAt()
	var best *models.MachineTransition
	var bestAt time.Time
	for i := range m.Transitions {
		t := &m.Transitions[i]
		d, ok := AfterOf(t)
		if !ok || !fromMatches(t.From, inst.State, state) {
			continue
		}
		at := since.Add(d)
		if at.After(now) || (best != nil && !at.Before(bestAt)) {
			continue
		}
		if !evalGuard(m, inst, Event{Attributes: map[string]any{}}, t.Guard) {
			continue
		}
		best, bestAt = t, at
	}
	return best, bestAt
}
