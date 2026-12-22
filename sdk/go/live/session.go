// Package live lets a trusted host point to a control, prepare a change, and
// verify it under an existing nexus-cua grant. It never opens or renews a
// session and has no authority to infer consent, render UI, or choose a model.
package live

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

var (
	ErrStopped    = errors.New("live: session stopped")
	ErrSuperseded = errors.New("live: instruction superseded")
	ErrPending    = errors.New("live: reconcile the previous mutation before another change")
	ErrChanged    = errors.New("live: target changed, request a fresh preview")
	ErrUnverified = errors.New("live: desired state was not observed")
)

const callLimit = 3 * time.Second

// Client is the minimal trusted host interface. A *cua.Client implements it.
// Wrappers can add host approval or bookkeeping without exposing transport
// credentials, opening another session, or replaying a pending mutation.
// They must preserve *cua.MutationIndeterminateError with its original
// ActionRequest, and let CloseSession run independently of PerformAction.
type Client interface {
	ObserveWindow(context.Context, cua.ObserveWindowInput, time.Duration) (cua.WindowObservation, error)
	PerformAction(context.Context, cua.PerformActionInput, time.Duration) (cua.ActionOutput, *cua.ActionRequest, error)
	ReconcileMutation(context.Context, cua.RequestID, time.Duration, time.Duration) (cua.MutationReconciliation, error)
	CloseSession(context.Context, cua.SessionID, time.Duration) error
}

// Binding is supplied by the trusted owner. ObserveAfter comes from negotiated
// capabilities. Only a dedicated session may be handed to Bind, as Stop revokes it.
type Binding struct {
	SessionID    cua.SessionID
	WindowRef    cua.WindowRef
	ObserveAfter bool
	// AllowWindowCapture is a separate host opt-in for NextFrame. Only
	// enable after consent and negotiation of the exact window mode.
	AllowWindowCapture bool
}

// Session owns one window. The host may steer or stop it while a read, preview
// or write is underway. Only the latest intent can admit a new action.
type Session struct {
	client       Client
	target       Binding
	lane         chan struct{} // one operation, no internal work queue
	mu           sync.Mutex    // never held over IPC or a user callback
	current      *Turn
	input        *Input
	pending      cua.RequestID
	editsBlocked bool
	stopped      chan struct{}
	stopErr      error
}

// Bind adopts an existing dedicated session. Runtime authority is unchanged.
func Bind(client Client, target Binding) (*Session, error) {
	v := reflect.ValueOf(client)
	if client == nil || (v.Kind() == reflect.Pointer && v.IsNil()) || target.SessionID == "" || target.WindowRef == "" {
		return nil, errors.New("live: client, session and exact window are required")
	}
	return &Session{client: client, target: target, lane: make(chan struct{}, 1)}, nil
}

// Turn is the lifetime of a single user instruction. A turn can contain
// several individually previewed changes. Treat the value as non-copyable.
type Turn struct {
	session     *Session
	ctx         context.Context
	cancel      context.CancelCauseFunc
	provisional bool
	// Only the operation lane can retain a preview or a frame baseline.
	preview *Preview
	frame   *frameStamp
}

// Begin supersedes earlier work including pending presentation delays. The host
// must skip late UI updates by checking the turn context again when rendering.
func (s *Session) Begin(ctx context.Context) (*Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return nil, ErrStopped
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.input = nil
	return s.replaceLocked(ctx, false), nil
}

// replaceLocked is the single admission point for a new turn. Provisional
// turns can locate controls, but can never prepare or dispatch changes.
func (s *Session) replaceLocked(ctx context.Context, provisional bool) *Turn {
	s.cancelLocked(ErrSuperseded)
	ctx, cancel := context.WithCancelCause(ctx)
	s.current = &Turn{session: s, ctx: ctx, cancel: cancel, provisional: provisional}
	return s.current
}

func (s *Session) cancelLocked(reason error) {
	if s.current != nil {
		s.current.cancel(reason)
		s.current = nil
	}
}

// Context is canceled on replacement, pause, stop or parent cancellation.
func (t *Turn) Context() context.Context { return t.ctx }

// Pause discards the remaining plan without starting another instruction.
// It cannot recall an action already admitted. Use Stop to revoke the grant.
func (s *Session) Pause() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.input = nil
	s.cancelLocked(ErrSuperseded)
}

// Stop closes local admission first. It sends the revocation outside the
// operation lane and shares its result among callers. Pass an independent
// context, not the interrupted turn. An error means revocation is unconfirmed.
func (s *Session) Stop(ctx context.Context) error {
	s.mu.Lock()
	if done := s.stopped; done != nil {
		s.mu.Unlock()
		select {
		case <-done:
			return s.stopErr
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.stopped = make(chan struct{})
	s.input = nil
	s.cancelLocked(ErrStopped)
	s.mu.Unlock()
	s.stopErr = s.client.CloseSession(ctx, s.target.SessionID, callLimit)
	close(s.stopped)
	return s.stopErr
}

func (t *Turn) enter() error {
	select {
	case <-t.ctx.Done():
		return context.Cause(t.ctx)
	case t.session.lane <- struct{}{}:
		if err := t.check(false); err != nil {
			t.leave()
			return err
		}
		return nil
	}
}
func (t *Turn) leave() { <-t.session.lane }

// check serializes local admission with Begin and Stop. The runtime performs
// the final grant and observation checks on its own native actor.
func (t *Turn) check(writing bool) error {
	s := t.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return ErrStopped
	}
	if s.current != t {
		return ErrSuperseded
	}
	if err := context.Cause(t.ctx); err != nil {
		return err
	}
	if writing && t.provisional {
		return ErrProvisional
	}
	if writing && s.pending != "" {
		return ErrPending
	}
	if writing && s.editsBlocked {
		return ErrNewGrant
	}
	return nil
}

// Pending returns the original identity, even after the turn was superseded.
func (s *Session) Pending() cua.RequestID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pending
}

// Reconcile is a read-only query. Only a definite result permits a new change.
// It never resends a mutation, even if its admission status is unknown.
func (s *Session) Reconcile(ctx context.Context) (cua.MutationReconciliation, error) {
	id := s.Pending()
	if id == "" {
		return cua.MutationReconciliation{}, errors.New("live: no mutation to reconcile")
	}
	r, err := s.client.ReconcileMutation(ctx, id, 500*time.Millisecond, callLimit)
	if err != nil {
		return r, err
	}
	if r.RequestID != id {
		return r, errors.New("live: mismatched mutation identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == id && r.Admission == cua.MutationAdmissionAdmitted {
		if r.ErrorCode != nil && grantEnded(*r.ErrorCode) {
			s.editsBlocked = true
		}
		if r.Disposition == cua.MutationDispositionSucceeded || r.Disposition == cua.MutationDispositionNotDispatched {
			s.pending = ""
		}
	}
	return r, nil
}
