package statemachine

import (
	"errors"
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

func isSessionScope(scope string) bool { return scope != models.StateScopeGlobal }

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
		cur, ok, err := s.backend.Get(m.ID, scope, key)
		if err != nil {
			return storageError(key, ev), nil, err
		}
		if !ok {
			cur = nil
		}
		now := s.now()
		next, res := Apply(m, cur, key, ev, now)
		if next == nil {
			return res, cur, nil
		}
		if cur == nil {
			// The event creates an instance: the scope must have room.
			full, err := s.full(m, scope)
			if err != nil {
				return storageError(key, ev), nil, err
			}
			if full {
				return Result{Status: StatusRejected, Reason: ReasonLimitExceeded, Detail: "instances",
					State: m.InitialState, Key: key, Event: ev.Name}, nil, nil
			}
		}
		next.Scope = scope
		next.ExpiresAt = nil
		if isSessionScope(scope) {
			exp := now.Add(s.ttl)
			next.ExpiresAt = &exp
		}
		var expected int64
		if cur != nil {
			expected = cur.Version
		}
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
// instance keeps it alive.
func (s *Service) Query(m *models.StateMachine, scope, key string) (Result, *models.StateInstance, error) {
	if key == "" {
		return Result{Status: StatusError, Reason: ReasonNoKey}, nil, nil
	}
	inst, ok, err := s.backend.Get(m.ID, scope, key)
	if err != nil {
		return Result{Status: StatusError, Reason: ReasonStorage, Key: key}, nil, err
	}
	if !ok {
		return Query(m, nil, key), nil, nil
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
