package live

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestWatchCoalescesBusyProducerAndExpires(t *testing.T) {
	d := &desktop{t: t}
	s := d.session()
	turn := start(t, s)
	for _, bad := range []struct {
		window, interval time.Duration
		count            int
	}{
		{0, time.Second, 1}, {2 * time.Minute, time.Second, 1}, {time.Second, time.Millisecond, 1}, {time.Second, time.Second, 121}, {time.Second, time.Second, 0},
	} {
		if _, err := turn.Watch(bad.window, bad.interval, bad.count); err == nil {
			t.Fatal("unbounded watch")
		}
	}
	w, err := turn.Watch(time.Second, time.Second, 2)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				w.Notify()
			}
		}()
	}
	wg.Wait()
	if ok, err := w.Wait(); err != nil || !ok || !w.Notified() || len(w.wake) != 0 || d.reads != 0 {
		t.Fatal("event backlog or unsolicited reads", err)
	}
	w.Notify()
	if ok, err := w.Wait(); err != nil || !ok {
		t.Fatal("lost wake", err)
	}
	w.Notify()
	if ok, err := w.Wait(); err != nil || ok {
		t.Fatal("exceeded budget", err)
	}
	expired, _ := turn.Watch(time.Nanosecond, time.Second, 1)
	time.Sleep(time.Millisecond)
	expired.Notify()
	if ok, err := expired.Wait(); err != nil || ok {
		t.Fatal("resumed expired watch")
	}
}

func TestWatchFallbackAndInterrupt(t *testing.T) {
	s := (&desktop{t: t}).session()
	turn := start(t, s)
	w, _ := turn.Watch(time.Second, 100*time.Millisecond, 2)
	if ok, err := w.Wait(); !ok || err != nil || w.Notified() {
		t.Fatal("missed fallback", err)
	}
	done := make(chan error, 1)
	go func() { _, err := w.Wait(); done <- err }()
	s.Pause()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSuperseded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pause did not interrupt watch")
	}
}
