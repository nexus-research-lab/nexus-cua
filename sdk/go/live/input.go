package live

import (
	"context"
	"errors"
)

var ErrProvisional = errors.New("live: unfinished input can only guide")

// Input tracks one stream of revisions, e.g. an utterance or an edited draft.
// It holds no words, audio or agent state. Keep the original pointer with
// every callback so late results cannot be attributed to the next input.
type Input struct {
	session  *Session
	ctx      context.Context
	revision uint64 // guarded by session.mu
}

// StartInput interrupts the previous turn immediately, before any words
// are available. Invoke it on input onset, never on delayed recognition.
func (s *Session) StartInput(ctx context.Context) (*Input, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return nil, ErrStopped
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.cancelLocked(ErrSuperseded)
	s.input = &Input{session: s, ctx: ctx}
	return s.input, nil
}

// Revise accepts strictly increasing positive revision numbers. A partial
// revision can guide only. Final seals this input, even against later revisions.
// Finality never replaces the host's consent or the runtime's grant.
func (i *Input) Revise(revision uint64, final bool) (*Turn, error) {
	s := i.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return nil, ErrStopped
	}
	if s.input != i || revision <= i.revision {
		return nil, ErrSuperseded
	}
	if err := i.ctx.Err(); err != nil {
		return nil, err
	}
	i.revision = revision
	if final {
		s.input = nil
	}
	return s.replaceLocked(i.ctx, !final), nil
}
