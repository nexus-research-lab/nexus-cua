package live

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestNewInputInterruptsAtOnsetAndOnlyFinalCanPrepare(t *testing.T) {
	d := &desktop{t: t}
	s := d.session()
	old := prepare(t, start(t, s))
	input, err := s.StartInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Apply(); !errors.Is(err, ErrSuperseded) {
		t.Fatal("prior change remained admissible", err)
	}
	first, err := input.Revise(2, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.Guide(toggle); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Prepare(Checked(toggle, true)); !errors.Is(err, ErrProvisional) {
		t.Fatal("interim action", err)
	}
	for _, n := range []uint64{0, 1, 2} {
		if _, err := input.Revise(n, true); !errors.Is(err, ErrSuperseded) {
			t.Fatal("accepted late input", n)
		}
	}
	if first.Context().Err() != nil {
		t.Fatal("stale revision discarded newer work")
	}
	final, err := input.Revise(3, true)
	if err != nil || !errors.Is(context.Cause(first.Context()), ErrSuperseded) {
		t.Fatal("partial turn not retired", err)
	}
	prepare(t, final)
	if _, err := input.Revise(4, true); !errors.Is(err, ErrSuperseded) || final.Context().Err() != nil {
		t.Fatal("sealed input reopened")
	}
	if d.writes != 0 || d.reads != 3 {
		t.Fatal("unexpected provider calls", d.reads, d.writes)
	}
}

func TestLateTranscriptCannotResurrectAfterTakeover(t *testing.T) {
	for _, reason := range []string{"next", "typed", "pause", "stop", "cancel"} {
		t.Run(reason, func(t *testing.T) {
			s := (&desktop{t: t}).session()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			i, err := s.StartInput(ctx)
			if err != nil {
				t.Fatal(err)
			}
			partial, err := i.Revise(1, false)
			if err != nil {
				t.Fatal(err)
			}
			want := ErrSuperseded
			switch reason {
			case "next":
				_, err = s.StartInput(ctx)
			case "typed":
				_, err = s.Begin(ctx)
			case "pause":
				s.Pause()
			case "stop":
				err = s.Stop(ctx)
				want = ErrStopped
			case "cancel":
				cancel()
				want = context.Canceled
			}
			if err != nil || partial.Context().Err() == nil {
				t.Fatal("previous turn survived", err)
			}
			if _, err := i.Revise(2, true); !errors.Is(err, want) {
				t.Fatal("late transcript", err)
			}
		})
	}
}

func TestConcurrentFinalsSealExactlyOnce(t *testing.T) {
	s := (&desktop{t: t}).session()
	i, err := s.StartInput(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var count atomic.Int32
	for n := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := i.Revise(uint64(n+1), true); err == nil {
				count.Add(1)
			} else if !errors.Is(err, ErrSuperseded) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("final count", count.Load())
	}
}
