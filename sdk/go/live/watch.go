package live

import (
	"context"
	"errors"
	"time"
)

// Watch schedules follow-up reads on one turn. Notify may be called from
// concurrent native event callbacks. Wait has one consumer. A slow consumer
// leaves just one wakeup pending, never a backlog of screenshots or trees.
type Watch struct {
	turn      *Turn
	wake      chan struct{}
	end       time.Time
	next      time.Time
	fallback  time.Duration
	remaining int
	notified  bool
}

// Watch starts a bounded watch after a baseline read. Each successful Wait
// permits one fresh sample. No goroutine runs while the host is busy or idle.
// The duration limits admission, not the duration of an already admitted read.
func (t *Turn) Watch(duration, fallback time.Duration, samples int) (*Watch, error) {
	if err := t.check(false); err != nil {
		return nil, err
	}
	if duration <= 0 || duration > time.Minute || fallback < 100*time.Millisecond || samples < 1 || samples > 120 {
		return nil, errors.New("live: invalid watch budget")
	}
	now := time.Now()
	return &Watch{turn: t, wake: make(chan struct{}, 1), end: now.Add(duration), next: now.Add(fallback), fallback: fallback, remaining: samples}, nil
}

// Notify is a hint, never state or permission. Bind the callback to this
// particular watch, not the currently foreground window.
func (w *Watch) Notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Notified tells the single consumer whether the last successful Wait
// consumed an event hint. False means the fallback timer fired alone.
func (w *Watch) Notified() bool { return w.notified }

// Wait returns false,nil at expiry or budget exhaustion. On true, read
// current state immediately. Signals arriving during that read are retained.
func (w *Watch) Wait() (bool, error) {
	if err := w.turn.check(false); err != nil {
		return false, err
	}
	if w.remaining == 0 || !time.Now().Before(w.end) {
		return false, nil
	}
	timer := time.NewTimer(min(time.Until(w.next), time.Until(w.end)))
	defer timer.Stop()
	select {
	case <-w.turn.ctx.Done():
		return false, context.Cause(w.turn.ctx)
	case <-timer.C:
		w.notified = false
	case <-w.wake:
		w.notified = true
	}
	// Drain a hint racing the timer before starting the next sample.
	select {
	case <-w.wake:
		w.notified = true
	default:
	}
	if err := w.turn.check(false); err != nil {
		return false, err
	}
	now := time.Now()
	if !now.Before(w.end) {
		return false, nil
	}
	w.remaining--
	w.next = now.Add(w.fallback)
	return true, nil
}
