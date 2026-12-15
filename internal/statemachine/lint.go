// Package statemachine holds the state machine engine: checking a machine
// definition (Lint), and applying an event to an instance. It is pure: no
// storage, no HTTP. See docs/state-machines.html.
package statemachine

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
)

// Problem severities.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// Problem is one finding about a machine definition. Errors make the machine
// unusable and are refused by the catalog; warnings point at likely mistakes.
type Problem struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	// State, Transition and Attribute name what the problem is about, so the
	// designer can mark it.
	State      string `json:"state,omitempty"`
	Transition string `json:"transition,omitempty"`
	Attribute  string `json:"attribute,omitempty"`
}

var (
	// namePattern is for machine, state and event names.
	namePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)
	// identPattern is for attribute names and output keys, which appear in
	// templates as .State.<outputKey>.attributes.<name>.
	identPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
)

// ValidName reports whether s can name a machine, a state or an event.
func ValidName(s string) bool { return namePattern.MatchString(s) }

// ValidIdent reports whether s can name an attribute or an output key.
func ValidIdent(s string) bool { return identPattern.MatchString(s) }

// Normalize fills defaults and tidies m in place: trimmed names, default
// visibility and missing-instance behaviour, non-nil lists, transition IDs,
// and numbers as float64. Run it before Lint.
func Normalize(m *models.StateMachine) {
	m.Name = strings.TrimSpace(m.Name)
	m.Description = strings.TrimSpace(m.Description)
	m.InitialState = strings.TrimSpace(m.InitialState)
	m.Visibility = strings.ToLower(strings.TrimSpace(m.Visibility))
	if m.Visibility == "" {
		m.Visibility = models.StateMachineSession
	}
	m.OnMissingInstance = strings.ToLower(strings.TrimSpace(m.OnMissingInstance))
	if m.OnMissingInstance == "" {
		m.OnMissingInstance = models.OnMissingCreate
	}
	if m.States == nil {
		m.States = []models.MachineState{}
	}
	if m.Attributes == nil {
		m.Attributes = []models.MachineAttribute{}
	}
	if m.Transitions == nil {
		m.Transitions = []models.MachineTransition{}
	}
	for i := range m.States {
		m.States[i].Name = strings.TrimSpace(m.States[i].Name)
	}
	for i := range m.Attributes {
		a := &m.Attributes[i]
		a.Name = strings.TrimSpace(a.Name)
		a.Type = strings.ToLower(strings.TrimSpace(a.Type))
		if v, ok := NormalizeValue(a.Default); ok {
			a.Default = v
		}
	}
	used := map[string]bool{}
	for i := range m.Transitions {
		used[strings.TrimSpace(m.Transitions[i].ID)] = true
	}
	next := 1
	for i := range m.Transitions {
		t := &m.Transitions[i]
		t.ID = strings.TrimSpace(t.ID)
		if t.ID == "" {
			for used["t"+strconv.Itoa(next)] {
				next++
			}
			t.ID = "t" + strconv.Itoa(next)
			used[t.ID] = true
		}
		t.Event = strings.TrimSpace(t.Event)
		t.After = strings.TrimSpace(t.After)
		t.To = strings.TrimSpace(t.To)
		for j := range t.From {
			t.From[j] = strings.TrimSpace(t.From[j])
		}
		for j := range t.Store {
			r := &t.Store[j]
			r.Op = strings.ToLower(strings.TrimSpace(r.Op))
			r.From = strings.ToLower(strings.TrimSpace(r.From))
			r.Attribute = strings.TrimSpace(r.Attribute)
			r.Key = strings.TrimSpace(r.Key)
			if v, ok := NormalizeValue(r.Value); ok {
				r.Value = v
			}
		}
	}
}

// NormalizeValue returns v as an attribute value: a string, a float64, a
// bool or nil. Other numeric types become float64. It reports false for
// anything else (objects, arrays, NaN, infinities).
func NormalizeValue(v any) (any, bool) {
	switch x := v.(type) {
	case nil, string, bool:
		return x, true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, false
		}
		return x, true
	case float32:
		return NormalizeValue(float64(x))
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	}
	return nil, false
}

// ValueFits reports whether v, a normalized value, may be stored in an
// attribute of type typ. null fits every type.
func ValueFits(typ string, v any) bool {
	switch v.(type) {
	case nil:
		return true
	case string:
		return typ == models.AttrString
	case float64:
		return typ == models.AttrNumber
	case bool:
		return typ == models.AttrBoolean
	}
	return false
}

// Lint checks a normalized machine and returns its problems, errors first.
func Lint(m *models.StateMachine) []Problem {
	l := &linter{m: m}
	l.checkMachine()
	l.checkStates()
	l.checkAttributes()
	l.checkTransitions()
	if !l.hasErrors() {
		l.checkReachability()
		l.checkDeadEnds()
		l.checkShadowed()
	}
	slices.SortStableFunc(l.out, func(a, b Problem) int {
		if a.Severity == b.Severity {
			return 0
		}
		if a.Severity == SeverityError {
			return -1
		}
		return 1
	})
	return l.out
}

// Err returns the problems' errors as one error, or nil when there are none.
func Err(problems []Problem) error {
	var msgs []string
	for _, p := range problems {
		if p.Severity == SeverityError {
			msgs = append(msgs, p.Message)
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return errors.New(strings.Join(msgs, "; "))
}

type linter struct {
	m   *models.StateMachine
	out []Problem
}

func (l *linter) add(p Problem) { l.out = append(l.out, p) }

func (l *linter) errorf(p Problem, format string, args ...any) {
	p.Severity = SeverityError
	p.Message = fmt.Sprintf(format, args...)
	l.add(p)
}

func (l *linter) warnf(p Problem, format string, args ...any) {
	p.Severity = SeverityWarning
	p.Message = fmt.Sprintf(format, args...)
	l.add(p)
}

func (l *linter) hasErrors() bool {
	for _, p := range l.out {
		if p.Severity == SeverityError {
			return true
		}
	}
	return false
}

func (l *linter) checkMachine() {
	m := l.m
	if !ValidName(m.Name) {
		l.errorf(Problem{Code: "invalid_name"}, "machine name %q must start with a letter and use only letters, digits, '_', '.' and '-' (at most 64)", m.Name)
	}
	if m.Visibility != models.StateMachineSession && m.Visibility != models.StateMachineGlobal {
		l.errorf(Problem{Code: "invalid_visibility"}, "visibility %q must be %q or %q", m.Visibility, models.StateMachineSession, models.StateMachineGlobal)
	}
	if m.OnMissingInstance != models.OnMissingCreate && m.OnMissingInstance != models.OnMissingReject {
		l.errorf(Problem{Code: "invalid_on_missing"}, "onMissingInstance %q must be %q or %q", m.OnMissingInstance, models.OnMissingCreate, models.OnMissingReject)
	}
}

func (l *linter) checkStates() {
	m := l.m
	if len(m.States) == 0 {
		l.errorf(Problem{Code: "no_states"}, "the machine has no states")
		return
	}
	seen := map[string]bool{}
	for _, st := range m.States {
		switch {
		case !ValidName(st.Name):
			l.errorf(Problem{Code: "invalid_state_name", State: st.Name}, "state name %q must start with a letter and use only letters, digits, '_', '.' and '-' (at most 64)", st.Name)
		case seen[st.Name]:
			l.errorf(Problem{Code: "duplicate_state", State: st.Name}, "state %q is listed twice", st.Name)
		}
		seen[st.Name] = true
	}
	switch {
	case m.InitialState == "":
		l.errorf(Problem{Code: "no_initial_state"}, "the machine has no initial state")
	case m.State(m.InitialState) == nil:
		l.errorf(Problem{Code: "unknown_initial_state", State: m.InitialState}, "initial state %q is not a state of the machine", m.InitialState)
	}
}

func (l *linter) checkAttributes() {
	seen := map[string]bool{}
	for _, a := range l.m.Attributes {
		p := Problem{Attribute: a.Name}
		switch {
		case !ValidIdent(a.Name):
			p.Code = "invalid_attribute_name"
			l.errorf(p, "attribute name %q must start with a letter or '_' and use only letters, digits and '_' (at most 64)", a.Name)
		case seen[a.Name]:
			p.Code = "duplicate_attribute"
			l.errorf(p, "attribute %q is declared twice", a.Name)
		}
		seen[a.Name] = true
		switch a.Type {
		case models.AttrString, models.AttrNumber, models.AttrBoolean:
			if v, ok := NormalizeValue(a.Default); !ok || !ValueFits(a.Type, v) {
				p.Code = "invalid_default"
				l.errorf(p, "attribute %q: the default is not a %s", a.Name, a.Type)
			}
		default:
			p.Code = "invalid_attribute_type"
			l.errorf(p, "attribute %q: type %q must be string, number or boolean", a.Name, a.Type)
		}
	}
}

func (l *linter) checkTransitions() {
	m := l.m
	ids := map[string]bool{}
	for _, t := range m.Transitions {
		p := Problem{Transition: t.ID}
		if ids[t.ID] {
			p.Code = "duplicate_transition_id"
			l.errorf(p, "transition id %q is used twice", t.ID)
		}
		ids[t.ID] = true
		name := describe(t)

		timed := t.After != ""
		switch {
		case timed:
			if d, err := time.ParseDuration(t.After); err != nil {
				p.Code = "invalid_after"
				l.errorf(p, "%s: after %q must be a duration such as 30s, 5m or 1h30m", name, t.After)
			} else if d < MinAfter || d > MaxAfter {
				p.Code = "invalid_after"
				l.errorf(p, "%s: after %q must be between %v and %v", name, t.After, MinAfter, MaxAfter)
			}
			if t.Event != "" {
				p.Code = "timed_with_event"
				l.errorf(p, "%s: a timed transition has no event; remove the event or the delay", name)
			}
			if guardReadsEvent(t.Guard) {
				l.warnf(Problem{Code: "timed_guard_reads_event", Transition: t.ID}, "%s: the guard reads the event, but a timed transition has none", name)
			}
		case t.Event == "":
			p.Code = "no_event"
			l.errorf(p, "%s: needs an event, or a delay (after) to be timed", name)
		case t.Event != models.AnyState && !ValidName(t.Event):
			p.Code = "invalid_event"
			l.errorf(p, "%s: event name %q must start with a letter and use only letters, digits, '_', '.' and '-' (at most 64), or be \"*\"", name, t.Event)
		}
		switch {
		case len(t.From) == 0:
			p.Code = "no_source"
			l.errorf(p, "%s: no source state", name)
		case slices.Contains(t.From, models.AnyState) && len(t.From) > 1:
			p.Code = "mixed_any"
			l.errorf(p, "%s: \"*\" (any state) must be the only source state", name)
		default:
			for _, from := range t.From {
				if from != models.AnyState && m.State(from) == nil {
					l.errorf(Problem{Code: "unknown_state", Transition: t.ID, State: from}, "%s: source state %q is not a state of the machine", name, from)
				}
			}
		}
		switch {
		case t.To == models.AnyState:
			p.Code = "any_target"
			l.errorf(p, "%s: the target state cannot be \"*\"", name)
		case m.State(t.To) == nil:
			l.errorf(Problem{Code: "unknown_state", Transition: t.ID, State: t.To}, "%s: target state %q is not a state of the machine", name, t.To)
		}
		if err := l.checkGuard(t.Guard); err != nil {
			p.Code = "invalid_guard"
			l.errorf(p, "%s: guard: %v", name, err)
		}
		for i, r := range t.Store {
			err := l.checkStoreRule(r)
			if err == nil && timed && r.From == models.StoreFromEvent {
				err = errors.New("a timed transition has no event to read")
			}
			if err != nil {
				l.errorf(Problem{Code: "invalid_store_rule", Transition: t.ID, Attribute: r.Attribute}, "%s: store rule %d: %v", name, i+1, err)
			}
		}
	}
}

// describe names a transition in messages.
func describe(t models.MachineTransition) string {
	on := t.Event
	if t.After != "" {
		on = "after " + t.After
	}
	return fmt.Sprintf("transition %s (%s: %s → %s)", t.ID, on, strings.Join(t.From, ", "), t.To)
}

// guardReadsEvent reports whether a guard has a condition on the event.
func guardReadsEvent(n *models.ConditionNode) bool {
	if n == nil {
		return false
	}
	if n.Condition != nil {
		return n.Condition.Source == models.GuardSourceEvent
	}
	for _, c := range n.Children {
		if guardReadsEvent(c) {
			return true
		}
	}
	return false
}

func (l *linter) checkGuard(n *models.ConditionNode) error {
	return CheckTree(n, func(c *models.Condition) error {
		switch c.Source {
		case models.GuardSourceEvent:
		case models.GuardSourceAttribute:
			if l.m.Attribute(c.Key) == nil {
				return fmt.Errorf("attribute %q is not declared", c.Key)
			}
		case models.GuardSourceInstance:
			switch c.Key {
			case models.GuardInstanceState, models.GuardInstanceKey, models.GuardInstanceEventCount:
			default:
				return fmt.Errorf("instance key %q must be state, key or eventCount", c.Key)
			}
		default:
			return fmt.Errorf("source %q must be event, attribute or instance", c.Source)
		}
		return nil
	})
}

// CheckTree checks the structure of a condition tree: every node is either
// one condition or an AND, OR or NOT group (NOT with exactly one child), every
// condition has a known operator and a key, and leaf accepts its source. A
// nil tree is valid.
func CheckTree(n *models.ConditionNode, leaf func(*models.Condition) error) error {
	if n == nil {
		return nil
	}
	if n.Condition != nil {
		if n.Operator != "" || len(n.Children) > 0 {
			return errors.New("a node is either a condition or a group, not both")
		}
		c := n.Condition
		if !slices.Contains(models.ValidOperators(), c.Operator) && !slices.Contains(models.DeprecatedOperators(), c.Operator) {
			return fmt.Errorf("unknown operator %q", c.Operator)
		}
		if strings.TrimSpace(c.Key) == "" {
			return fmt.Errorf("a %q condition needs a key", c.Source)
		}
		if leaf != nil {
			return leaf(c)
		}
		return nil
	}
	switch strings.ToUpper(n.Operator) {
	case "AND", "OR":
		if len(n.Children) == 0 {
			return fmt.Errorf("%s group has no conditions", strings.ToUpper(n.Operator))
		}
	case "NOT":
		if len(n.Children) != 1 {
			return errors.New("NOT group needs exactly one condition")
		}
	default:
		return fmt.Errorf("group operator %q must be AND, OR or NOT", n.Operator)
	}
	for _, c := range n.Children {
		if c == nil {
			return errors.New("empty node")
		}
		if err := CheckTree(c, leaf); err != nil {
			return err
		}
	}
	return nil
}

// metaValues are the meta values a store rule can write. All are strings
// (idempotencyKey may be null).
var metaValues = map[string]bool{
	models.StoreMetaNow:            true,
	models.StoreMetaEvent:          true,
	models.StoreMetaPreviousState:  true,
	models.StoreMetaKey:            true,
	models.StoreMetaIdempotencyKey: true,
}

func (l *linter) checkStoreRule(r models.StoreRule) error {
	attr := l.m.Attribute(r.Attribute)
	if attr == nil {
		return fmt.Errorf("attribute %q is not declared", r.Attribute)
	}
	switch r.Op {
	case models.StoreUnset:
		return nil
	case models.StoreSet, models.StoreIncrement:
	default:
		return fmt.Errorf("op %q must be set, unset or increment", r.Op)
	}
	if r.Op == models.StoreIncrement && attr.Type != models.AttrNumber {
		return fmt.Errorf("increment needs a number attribute; %q is a %s", attr.Name, attr.Type)
	}
	switch r.From {
	case models.StoreFromEvent:
		if r.Key == "" {
			return errors.New("an event value needs a key: the event attribute to read")
		}
	case models.StoreFromAttribute:
		src := l.m.Attribute(r.Key)
		if src == nil {
			return fmt.Errorf("attribute %q is not declared", r.Key)
		}
		if r.Op == models.StoreIncrement && src.Type != models.AttrNumber {
			return fmt.Errorf("increment by attribute %q needs a number attribute", src.Name)
		}
	case models.StoreFromLiteral:
		v, ok := NormalizeValue(r.Value)
		if !ok {
			return errors.New("the literal value must be a string, number, boolean or null")
		}
		if r.Op == models.StoreIncrement {
			if _, isNum := v.(float64); !isNum {
				return errors.New("increment needs a number")
			}
		} else if !ValueFits(attr.Type, v) {
			return fmt.Errorf("the literal value is not a %s", attr.Type)
		}
	case models.StoreFromMeta:
		if !metaValues[r.Key] {
			return fmt.Errorf("meta value %q must be now, event, previousState, key or idempotencyKey", r.Key)
		}
		if r.Op == models.StoreIncrement || attr.Type != models.AttrString {
			return fmt.Errorf("meta value %q is a string; attribute %q is a %s", r.Key, attr.Name, attr.Type)
		}
	default:
		return fmt.Errorf("from %q must be event, attribute, literal or meta", r.From)
	}
	return nil
}

// sources returns the states a transition can be taken from.
func (l *linter) sources(t models.MachineTransition) []string {
	if len(t.From) == 1 && t.From[0] == models.AnyState {
		var out []string
		for _, st := range l.m.States {
			if !st.Final {
				out = append(out, st.Name)
			}
		}
		return out
	}
	return t.From
}

func (l *linter) checkReachability() {
	m := l.m
	reached := map[string]bool{m.InitialState: true}
	queue := []string{m.InitialState}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, t := range m.Transitions {
			if slices.Contains(l.sources(t), cur) && !reached[t.To] {
				reached[t.To] = true
				queue = append(queue, t.To)
			}
		}
	}
	for _, st := range m.States {
		if !reached[st.Name] {
			l.warnf(Problem{Code: "unreachable_state", State: st.Name}, "state %q cannot be reached from the initial state %q", st.Name, m.InitialState)
		}
	}
}

func (l *linter) checkDeadEnds() {
	m := l.m
	for _, st := range m.States {
		leaves := false
		explicit := false
		for _, t := range m.Transitions {
			if slices.Contains(l.sources(t), st.Name) && t.To != st.Name {
				leaves = true
			}
			if slices.Contains(t.From, st.Name) {
				explicit = true
			}
		}
		switch {
		case st.Final && explicit:
			l.warnf(Problem{Code: "final_has_transitions", State: st.Name}, "final state %q has outgoing transitions", st.Name)
		case !st.Final && !leaves:
			l.warnf(Problem{Code: "dead_end", State: st.Name}, "state %q is not final but no transition leaves it", st.Name)
		}
	}
}

// checkShadowed warns about transitions that can never be taken because
// another transition without a guard always wins for the same state: for
// events, an earlier one for the same event; for timed transitions, one
// that is due first (or as soon, and listed earlier).
func (l *linter) checkShadowed() {
	m := l.m
	for j, later := range m.Transitions {
		laterAfter, laterTimed := AfterOf(&m.Transitions[j])
		for _, st := range l.sources(later) {
			for i, other := range m.Transitions {
				if i == j || other.Guard != nil || !slices.Contains(l.sources(other), st) {
					continue
				}
				otherAfter, otherTimed := AfterOf(&m.Transitions[i])
				if laterTimed {
					if otherTimed && (otherAfter < laterAfter || (otherAfter == laterAfter && i < j)) {
						l.warnf(Problem{Code: "shadowed_transition", Transition: later.ID, State: st},
							"%s is never taken from state %q: %s is due first and has no guard", describe(later), st, describe(other))
						goto nextTransition
					}
					continue
				}
				if i > j || otherTimed || other.After != "" {
					continue
				}
				if other.Event == models.AnyState || other.Event == later.Event {
					l.warnf(Problem{Code: "shadowed_transition", Transition: later.ID, State: st},
						"%s is never taken from state %q: %s comes first and has no guard", describe(later), st, describe(other))
					goto nextTransition
				}
			}
		}
	nextTransition:
	}
}
