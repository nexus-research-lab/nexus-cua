package live

import (
	"context"
	"errors"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

// Guide returns geometry only. It cannot be used as a preview for Apply.
func (t *Turn) Guide(target Target) (Marker, error) {
	if err := t.enter(); err != nil {
		return Marker{}, err
	}
	defer t.leave()
	t.preview = nil
	obs, err := t.observe(t.ctx)
	if err != nil {
		return Marker{}, err
	}
	_, marker, err := locate(&obs, target)
	return marker, err
}

func (t *Turn) observe(ctx context.Context) (cua.WindowObservation, error) {
	t.frame = nil
	return t.readWindow(ctx, cua.ObserveWindowInput{Accessibility: cua.AccessibilityInteractive})
}

func (t *Turn) readWindow(ctx context.Context, in cua.ObserveWindowInput) (cua.WindowObservation, error) {
	s := t.session
	in.SessionID, in.WindowRef = s.target.SessionID, s.target.WindowRef
	obs, err := s.client.ObserveWindow(ctx, in, callLimit)
	err = s.recordAuthority(err)
	if interrupted := t.check(false); interrupted != nil {
		if errors.Is(err, ErrNewGrant) {
			return cua.WindowObservation{}, errors.Join(interrupted, err)
		}
		return cua.WindowObservation{}, interrupted
	}
	if err != nil {
		return cua.WindowObservation{}, err
	}
	if obs.WindowRef != s.target.WindowRef || obs.ObservationID == "" {
		return cua.WindowObservation{}, ErrChanged
	}
	return obs, nil
}

// Preview stores an intended change for one turn. No reference from this
// observation is reused to write. Only the most recent preview can be applied.
type Preview struct {
	turn      *Turn
	goal      Goal
	marker    Marker
	before    fact
	satisfied bool
}

// Marker returns a copy of the overlay geometry.
func (p *Preview) Marker() Marker { return p.marker }

// Satisfied reports whether the initial observation already met the goal.
func (p *Preview) Satisfied() bool { return p.satisfied }

// Prepare reads the target once. A trusted host can now present the marker
// and collect consent without keeping a native action or a lock in flight.
func (t *Turn) Prepare(goal Goal) (*Preview, error) {
	if err := t.enter(); err != nil {
		return nil, err
	}
	defer t.leave()
	t.preview = nil
	if err := t.check(true); err != nil {
		return nil, err
	}
	obs, err := t.observe(t.ctx)
	if err != nil {
		return nil, err
	}
	e, marker, err := locate(&obs, goal.target)
	if err != nil {
		return nil, err
	}
	before, matched, err := goal.inspect(e)
	if err != nil {
		return nil, err
	}
	if !matched {
		if _, err := goal.action(e); err != nil {
			return nil, err
		}
	}
	p := &Preview{turn: t, goal: goal, marker: marker, before: before, satisfied: matched}
	t.preview = p
	return p, nil
}

// Receipt separates delivery from the state of the actual control. Matched
// proves a UI condition, never a downstream transaction. Inspect the receipt
// even when Apply returns an error.
type Receipt struct {
	RequestID  cua.RequestID
	Dispatched bool
	Effect     cua.ActionEffectStatus
	Evidence   cua.ActionEvidenceKind
	Matched    bool
}

// Apply consumes a preview once. A changed location, state or capability
// requires a new preview. Only the host may decide to call this after consent.
func (p *Preview) Apply() (Receipt, error) {
	if p == nil || p.turn == nil {
		return Receipt{}, ErrChanged
	}
	t := p.turn
	if err := t.enter(); err != nil {
		return Receipt{}, err
	}
	defer t.leave()
	if t.preview != p {
		return Receipt{}, ErrChanged
	}
	t.preview = nil
	obs, err := t.observe(t.ctx)
	if err != nil {
		return Receipt{}, err
	}
	e, marker, err := locate(&obs, p.goal.target)
	if err != nil {
		return Receipt{}, err
	}
	if marker != p.marker {
		return Receipt{}, ErrChanged
	}
	current, matched, err := p.goal.inspect(e)
	if err != nil {
		return Receipt{}, err
	}
	if matched {
		return Receipt{Matched: true}, nil
	}
	if current != p.before {
		return Receipt{}, ErrChanged
	}
	action, err := p.goal.action(e)
	if err != nil {
		return Receipt{}, err
	}
	return t.dispatch(obs.ObservationID, action, p.goal)
}

func (t *Turn) dispatch(id cua.ObservationID, action cua.Action, goal Goal) (Receipt, error) {
	s := t.session
	input := cua.PerformActionInput{
		SessionID: s.target.SessionID, WindowRef: s.target.WindowRef, ObservationID: id, Action: action,
	}
	if s.target.ObserveAfter {
		input.ObserveAfter = &cua.ObserveAfterOptions{Accessibility: cua.AccessibilityInteractive}
	}
	if err := t.check(true); err != nil {
		return Receipt{}, err
	}
	output, req, err := s.client.PerformAction(t.ctx, input, callLimit)
	r := Receipt{Dispatched: output.Dispatched, Effect: output.EffectStatus, Evidence: output.EvidenceKind}
	if req != nil {
		r.RequestID = req.RequestID()
	}
	if err != nil {
		var unknown *cua.MutationIndeterminateError
		if errors.As(err, &unknown) {
			s.mu.Lock()
			s.pending = unknown.Request.RequestID()
			s.mu.Unlock()
		}
		return r, s.recordAuthority(err)
	}
	if err := t.check(false); err != nil {
		return r, err
	}
	if !r.Dispatched {
		return r, ErrUnverified
	}
	err = t.verify(goal, output.Observation)
	r.Matched = err == nil
	return r, err
}

// Follow-up reads are bounded by both time and count. A stale result, missing
// observe_after or a delayed repaint can only cause another read, never a write.
func (t *Turn) verify(goal Goal, first *cua.WindowObservation) error {
	ctx, cancel := context.WithTimeout(t.ctx, 1500*time.Millisecond)
	defer cancel()
	obs := first
	delays := [...]time.Duration{0, 50, 100, 200, 400, 400}
	for i, delay := range delays {
		if i > 0 {
			timer := time.NewTimer(delay * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return errors.Join(ErrUnverified, context.Cause(ctx))
			case <-timer.C:
			}
			obs = nil
		}
		if obs == nil {
			next, err := t.observe(ctx)
			if err != nil {
				// AX may temporarily lose the window during a repaint. Only
				// repeat this read under the same grant and exact reference.
				var remote *cua.CUAError
				if i+1 < len(delays) && errors.As(err, &remote) && remote.Retryable &&
					(remote.Code == cua.ErrorTargetUnavailable || remote.Code == cua.ErrorBusy) {
					continue
				}
				return errors.Join(ErrUnverified, err)
			}
			obs = &next
		}
		if obs.WindowRef != t.session.target.WindowRef || obs.ObservationID == "" {
			return errors.Join(ErrUnverified, ErrChanged)
		}
		e, _, err := locate(obs, goal.target)
		if errors.Is(err, ErrMissing) {
			continue
		}
		if err != nil {
			return errors.Join(ErrUnverified, err)
		}
		_, matched, err := goal.inspect(e)
		if err != nil {
			return errors.Join(ErrUnverified, err)
		}
		if matched {
			return t.check(false)
		}
	}
	return ErrUnverified
}
