package statemachine

import (
	"errors"
	"fmt"
	"time"

	"github.com/prasenjit/go-virtual/internal/models"
	"github.com/prasenjit/go-virtual/internal/store"
)

// Service defaults.
const (
	DefaultMaxInstances = 10000
	// maxAttempts bounds the read, apply and compare-and-set loop when other
	// requests change the same instance at the same time.
	maxAttempts = 3
)

// ReasonStorage reports that the instance store failed; the error is logged,
// never shown.
const ReasonStorage = "storage_error"

// ServiceOptions configure a Service.
type ServiceOptions struct {
	// SessionTTL is how long a session-scoped instance lives after its last
	// use: the session inactivity timeout. Zero means 30 minutes.
	SessionTTL time.Duration
	// MaxInstances caps the instances of one machine in one scope. Zero
	// means DefaultMaxInstances; a negative value means no cap.
	MaxInstances int
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Service sends events to persisted instances and reads them: the engine
// plus a StateBackend, with retries on concurrent changes, the instance cap
// and session expiry.
type Service struct {
	backend store.StateBackend
	ttl     time.Duration
	max     int
	now     func() time.Time
}

// NewService returns a Service storing instances in backend.
func NewService(backend store.StateBackend, opts ServiceOptions) *Service {
	s := &Service{backend: backend, ttl: opts.SessionTTL, max: opts.MaxInstances, now: opts.Now}
	if s.ttl <= 0 {
		s.ttl = 30 * time.Minute
	}
	if s.max == 0 {
		s.max = DefaultMaxInstances
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// Backend returns the instance store.
func (s *Service) Backend() store.StateBackend { return s.backend }

// Scope returns the instance scope of machine m for a request in session
// sessionID ("" when the request has none). ok is false when m keeps
// instances per session and there is no session.
func Scope(m *models.StateMachine, sessionID string) (scope string, ok bool) {
	if m.Visibility == models.StateMachineGlobal {
		return models.StateScopeGlobal, true
	}
	if sessionID == "" {
		return "", false
	}
	return models.SessionStateScope(sessionID), true
}

func isSessionScope(scope string) bool { return models.IsSessionStateScope(scope) }

// load reads the instance key of m in scope. In a session scope without the
// instance, it returns a copy of the key's seed, if there is one, with
// seeded true: stored, the copy creates the session's instance. expected is
// the version a compare-and-set must name: 0 for a missing or seeded one.
func (s *Service) load(m *models.StateMachine, scope, key string) (cur *models.StateInstance, expected int64, seeded bool, err error) {
	inst, ok, err := s.backend.Get(m.ID, scope, key)
	if err != nil {
		return nil, 0, false, err
	}
	if ok {
		return inst, inst.Version, false, nil
	}
	if !isSessionScope(scope) {
		return nil, 0, false, nil
	}
	seed, ok, err := s.backend.Get(m.ID, models.StateScopeSeed, key)
	if err != nil || !ok {
		return nil, 0, false, err
	}
	cp := seed.Clone()
	cp.Scope = scope
	// The seed's idempotency keys were spent seeding it, not by this session.
	cp.Idempotency = nil
	return cp, 0, true, nil
}

// Send applies event ev to the instance key of machine m in scope. The
// error, when not nil, is the store's, and the result says storage_error.
func (s *Service) Send(m *models.StateMachine, scope, key string, ev Event) (Result, *models.StateInstance, error) {
	if !m.Enabled {
		return Result{Status: StatusSkipped, Reason: ReasonDisabled, Key: key, Event: ev.Name}, nil, nil
	}
	if key == "" {
		return Result{Status: StatusError, Reason: ReasonNoKey, Event: ev.Name}, nil, nil
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		cur, expected, seeded, err := s.load(m, scope, key)
		if err != nil {
			return storageError(key, ev), nil, err
		}
		now := s.now()
		// Timed transitions that fell due come first; the event applies to
		// where they lead.
		advanced, timed := Advance(m, cur, now)
		next, res := Apply(m, advanced, key, ev, now)
		if next == nil {
			if len(timed) == 0 || seeded {
				// A rejected event leaves a seed where it is: only an applied
				// one copies it into the session.
				return res, advanced, nil
			}
			// The event is rejected, but the timers moved the instance: keep that.
			next = s.refresh(advanced, scope, now)
			if err := s.backend.CompareAndSwap(next, expected); err != nil {
				if errors.Is(err, store.ErrVersionConflict) {
					continue
				}
				return storageError(key, ev), nil, err
			}
			return res, next, nil
		}
		if expected == 0 {
			// The event creates an instance, maybe from a seed: the scope
			// must have room.
			full, err := s.full(m, scope)
			if err != nil {
				return storageError(key, ev), nil, err
			}
			if full {
				return Result{Status: StatusRejected, Reason: ReasonLimitExceeded, Detail: "instances",
					State: m.InitialState, Key: key, Event: ev.Name}, nil, nil
			}
		}
		next = s.refresh(next, scope, now)
		err = s.backend.CompareAndSwap(next, expected)
		if err == nil {
			return res, next, nil
		}
		if !errors.Is(err, store.ErrVersionConflict) {
			return storageError(key, ev), nil, err
		}
	}
	return Result{Status: StatusError, Reason: ReasonConflict, Key: key, Event: ev.Name}, nil, nil
}

// refresh sets an instance's scope and, in a session scope, its expiry, before
// it is stored.
func (s *Service) refresh(inst *models.StateInstance, scope string, now time.Time) *models.StateInstance {
	inst.Scope = scope
	inst.ExpiresAt = nil
	if isSessionScope(scope) {
		exp := now.Add(s.ttl)
		inst.ExpiresAt = &exp
	}
	return inst
}

// full reports whether scope already holds the most instances of m allowed.
func (s *Service) full(m *models.StateMachine, scope string) (bool, error) {
	if s.max < 0 {
		return false, nil
	}
	counts, err := s.backend.CountByState(m.ID, scope)
	if err != nil {
		return false, err
	}
	n := 0
	for _, c := range counts {
		n += c
	}
	return n >= s.max, nil
}

// Query reads the instance key of machine m in scope. Reading a session
// instance keeps it alive. A session without the instance reads the key's
// seed, if there is one, and stores nothing.
func (s *Service) Query(m *models.StateMachine, scope, key string) (Result, *models.StateInstance, error) {
	if key == "" {
		return Result{Status: StatusError, Reason: ReasonNoKey}, nil, nil
	}
	inst, _, seeded, err := s.load(m, scope, key)
	if err != nil {
		return Result{Status: StatusError, Reason: ReasonStorage, Key: key}, nil, err
	}
	if inst == nil {
		return Query(m, nil, key), nil, nil
	}
	if seeded {
		inst, _ = Advance(m, inst, s.now())
		return Query(m, inst, key), inst, nil
	}
	// Timed transitions that fell due are taken now and stored. If another
	// writer got there first, the reader still sees the advanced instance.
	if advanced, timed := Advance(m, inst, s.now()); len(timed) > 0 {
		next := s.refresh(advanced, scope, s.now())
		if err := s.backend.CompareAndSwap(next, inst.Version); err != nil && !errors.Is(err, store.ErrVersionConflict) {
			return Result{Status: StatusError, Reason: ReasonStorage, Key: key}, nil, err
		}
		return Query(m, next, key), next, nil
	}
	if isSessionScope(scope) {
		// Touch only once half the lifetime is gone, to spare the store a
		// write on every read.
		now := s.now()
		if inst.ExpiresAt == nil || inst.ExpiresAt.Sub(now) < s.ttl/2 {
			exp := now.Add(s.ttl)
			if err := s.backend.Touch(m.ID, scope, key, exp); err == nil {
				inst.ExpiresAt = &exp
			}
		}
	}
	return Query(m, inst, key), inst, nil
}

// Current reads an instance as it is now: timed transitions that fell due
// are taken and stored, so its version is the stored one. Unlike Query, it
// does not keep a session instance alive.
func (s *Service) Current(m *models.StateMachine, scope, key string) (*models.StateInstance, bool, error) {
	for attempt := 0; attempt < maxAttempts; attempt++ {
		inst, ok, err := s.backend.Get(m.ID, scope, key)
		if err != nil || !ok {
			return nil, false, err
		}
		now := s.now()
		advanced, timed := Advance(m, inst, now)
		if len(timed) == 0 {
			return inst, true, nil
		}
		advanced.Scope = scope
		err = s.backend.CompareAndSwap(advanced, inst.Version)
		if err == nil {
			return advanced, true, nil
		}
		if !errors.Is(err, store.ErrVersionConflict) {
			return nil, false, err
		}
	}
	return nil, false, store.ErrVersionConflict
}

func storageError(key string, ev Event) Result {
	return Result{Status: StatusError, Reason: ReasonStorage, Key: key, Event: ev.Name}
}

// Sweep removes expired instances. Run it every minute or so.
func (s *Service) Sweep() (int, error) { return s.backend.SweepExpired(s.now()) }

// EndSession removes the instances of a session.
func (s *Service) EndSession(sessionID string) error {
	return s.backend.DeleteScope(models.SessionStateScope(sessionID))
}

// MachineDeleted removes the instances of a deleted machine.
func (s *Service) MachineDeleted(machineID string) error { return s.backend.DeleteMachine(machineID) }

// sessionCleanup removes a session's instances when the session is ended.
type sessionCleanup struct {
	store.SessionRegistry
	svc *Service
	log func(sessionID string, err error)
}

// CleanUpSessions wraps reg so that invalidating a session also removes its
// state machine instances. Sessions that expire need no hook: their
// instances expire on their own. onError, if set, hears about failures.
func CleanUpSessions(reg store.SessionRegistry, svc *Service, onError func(sessionID string, err error)) store.SessionRegistry {
	return &sessionCleanup{SessionRegistry: reg, svc: svc, log: onError}
}

func (c *sessionCleanup) Invalidate(sessionID string) error {
	err := c.SessionRegistry.Invalidate(sessionID)
	if cerr := c.svc.EndSession(sessionID); cerr != nil && c.log != nil {
		c.log(sessionID, cerr)
	}
	return err
}

// ErrInvalidInstance means Set was given a state or attributes the machine
// does not allow.
var ErrInvalidInstance = errors.New("invalid instance")

// AnyVersion makes Set overwrite whatever version is stored.
const AnyVersion = -1

// Set writes the state and attributes of an instance directly, without a
// transition: for seeding and repair. The state must be one of the
// machine's; attributes must be declared and convert to their type, and nil
// leaves the stored ones as they are. expected is the version the caller
// read, 0 when the instance must not exist, or AnyVersion. A wrong version
// returns store.ErrVersionConflict.
func (s *Service) Set(m *models.StateMachine, scope, key, state string, attrs map[string]any, expected int64) (*models.StateInstance, error) {
	if key == "" || len(key) > MaxKeyBytes {
		return nil, fmt.Errorf("%w: the key must have 1 to %d bytes", ErrInvalidInstance, MaxKeyBytes)
	}
	if m.State(state) == nil {
		return nil, fmt.Errorf("%w: the machine has no state %q", ErrInvalidInstance, state)
	}
	var stored map[string]any
	if attrs != nil {
		if len(attrs) > MaxAttributes {
			return nil, fmt.Errorf("%w: at most %d attributes", ErrInvalidInstance, MaxAttributes)
		}
		stored = make(map[string]any, len(attrs))
		for name, v := range attrs {
			a := m.Attribute(name)
			if a == nil {
				return nil, fmt.Errorf("%w: the machine has no attribute %q", ErrInvalidInstance, name)
			}
			c, err := Convert(a.Type, v)
			if err != nil {
				return nil, fmt.Errorf("%w: attribute %q must be a %s", ErrInvalidInstance, name, a.Type)
			}
			if str, ok := c.(string); ok && len(str) > MaxStringBytes {
				return nil, fmt.Errorf("%w: attribute %q is longer than %d bytes", ErrInvalidInstance, name, MaxStringBytes)
			}
			stored[name] = c
		}
	}

	for attempt := 0; attempt < maxAttempts; attempt++ {
		cur, ok, err := s.backend.Get(m.ID, scope, key)
		if err != nil {
			return nil, err
		}
		if !ok {
			cur = nil
		}
		var version int64
		if cur != nil {
			version = cur.Version
		}
		if expected != AnyVersion && expected != version {
			return nil, store.ErrVersionConflict
		}
		now := s.now()
		next := &models.StateInstance{MachineID: m.ID, Scope: scope, Key: key, CreatedAt: now}
		if cur != nil {
			next = cur.Clone()
		} else if full, err := s.full(m, scope); err != nil {
			return nil, err
		} else if full {
			return nil, fmt.Errorf("%w: the scope already holds %d instances", ErrInvalidInstance, s.max)
		}
		if stored != nil {
			next.Attributes = stored
		} else if next.Attributes == nil {
			next.Attributes = map[string]any{}
		}
		if next.State != state || cur == nil {
			if next.State != state {
				next.History = appendBounded(next.History, models.StateHistoryEntry{
					At: now, Event: "(set)", From: next.State, To: state,
				}, MaxHistory)
			}
			// Entering a state starts its timed transitions' clock.
			entered := now
			next.StateSince = &entered
		}
		next.State = state
		next.Version = version + 1
		next.MachineRev = m.Rev
		next.UpdatedAt = now
		next.ExpiresAt = nil
		if isSessionScope(scope) {
			exp := now.Add(s.ttl)
			next.ExpiresAt = &exp
		}
		err = s.backend.CompareAndSwap(next, version)
		if err == nil {
			return next, nil
		}
		if !errors.Is(err, store.ErrVersionConflict) || expected != AnyVersion {
			return nil, err
		}
	}
	return nil, store.ErrVersionConflict
}

// DeleteAll removes every instance of m in scope.
func (s *Service) DeleteAll(m *models.StateMachine, scope string) (int, error) {
	n := 0
	cursor := ""
	for {
		page, next, err := s.backend.List(m.ID, store.StateFilter{Scope: scope}, cursor, store.MaxStateListLimit)
		if err != nil {
			return n, err
		}
		for _, inst := range page {
			if err := s.backend.Delete(m.ID, inst.Scope, inst.Key); err != nil {
				return n, err
			}
			n++
		}
		if next == "" {
			return n, nil
		}
		cursor = next
	}
}
