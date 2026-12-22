package live

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

var toggle = Target{Role: "checkbox", Name: "Setting"}
var slider = Target{Role: "slider", Name: "Level"}

type desktop struct {
	t             *testing.T
	reads, writes int
	closed        atomic.Int32
	observe       func(int, *cua.WindowObservation)
	observeErr    func(int) error
	perform       func(context.Context, cua.PerformActionInput) (cua.ActionOutput, *cua.ActionRequest, error)
	disposition   cua.MutationDisposition
}

func observation(index int, checked bool) cua.WindowObservation {
	return cua.WindowObservation{
		ObservationID: cua.ObservationID(fmt.Sprintf("obs-%d", index)),
		WindowRef:     "window", ElementsComplete: true,
		WindowScreenBounds: cua.ScreenRect{X: -500, Y: -100, Width: 400, Height: 400},
		Elements: []cua.AccessibilityElement{{
			ElementRef: cua.ElementRef(fmt.Sprintf("element-%d", index)),
			Name:       toggle.Name, Role: toggle.Role, Enabled: true, Checked: &checked, Actions: []string{"toggle"},
			ScreenBounds: &cua.ScreenRect{X: -490, Y: -80, Width: 70, Height: 30},
		}},
	}
}

func (d *desktop) ObserveWindow(_ context.Context, in cua.ObserveWindowInput, _ time.Duration) (cua.WindowObservation, error) {
	if in.SessionID != "session" || in.WindowRef != "window" || in.IncludeScreenshot || in.Accessibility != cua.AccessibilityInteractive {
		d.t.Error("unexpected observation scope")
	}
	d.reads++
	if d.observeErr != nil {
		if err := d.observeErr(d.reads); err != nil {
			return cua.WindowObservation{}, err
		}
	}
	o := observation(d.reads, false)
	if d.observe != nil {
		d.observe(d.reads, &o)
	}
	return o, nil
}

func (d *desktop) PerformAction(ctx context.Context, in cua.PerformActionInput, _ time.Duration) (cua.ActionOutput, *cua.ActionRequest, error) {
	d.writes++
	if d.perform != nil {
		return d.perform(ctx, in)
	}
	d.t.Error("unexpected mutation")
	return cua.ActionOutput{}, nil, ErrUnsupported
}

func (d *desktop) CloseSession(_ context.Context, id cua.SessionID, _ time.Duration) error {
	if id != "session" {
		d.t.Error("wrong session")
	}
	d.closed.Add(1)
	return nil
}

func (d *desktop) ReconcileMutation(_ context.Context, id cua.RequestID, _, _ time.Duration) (cua.MutationReconciliation, error) {
	return cua.MutationReconciliation{Admission: cua.MutationAdmissionAdmitted, RequestID: id, Disposition: d.disposition}, nil
}

func (d *desktop) session() *Session {
	s, err := Bind(d, Binding{SessionID: "session", WindowRef: "window", ObserveAfter: true})
	if err != nil {
		d.t.Fatal(err)
	}
	return s
}

func start(t *testing.T, s *Session) *Turn {
	t.Helper()
	turn, err := s.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func prepare(t *testing.T, turn *Turn) *Preview {
	t.Helper()
	p, err := turn.Prepare(Checked(toggle, true))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPointBeforeActingUsesOnlyFreshRefsAndReadsBack(t *testing.T) {
	d := &desktop{t: t}
	s := d.session()
	guidance := start(t, s)
	marker, err := guidance.Guide(toggle)
	if err != nil || marker.Control.X != -490 || d.writes != 0 || d.reads != 1 {
		t.Fatal("invalid read-only guide", err)
	}
	turn := start(t, s)
	first := prepare(t, turn)
	p := prepare(t, turn)
	if p.Marker() != marker || p.Satisfied() {
		t.Fatal("wrong preview")
	}
	if _, err := first.Apply(); !errors.Is(err, ErrChanged) {
		t.Fatal("old preview accepted", err)
	}
	d.perform = func(_ context.Context, in cua.PerformActionInput) (cua.ActionOutput, *cua.ActionRequest, error) {
		if in.ObservationID != "obs-4" || in.Action != (cua.ToggleElement{ElementRef: "element-4"}) || in.ObserveAfter == nil || in.ObserveAfter.IncludeScreenshot {
			t.Fatal("reused an old AX reference or requested pixels")
		}
		after := observation(5, true)
		return cua.ActionOutput{Dispatched: true, EffectStatus: cua.ActionEffectUnverified, EvidenceKind: cua.ActionEvidenceDispatchAcceptance, Observation: &after}, nil, nil
	}
	r, err := p.Apply()
	if err != nil || !r.Dispatched || !r.Matched || r.Effect != cua.ActionEffectUnverified || d.reads != 4 {
		t.Fatal("missing or overstated evidence", r, err)
	}
	if _, err := p.Apply(); !errors.Is(err, ErrChanged) || d.writes != 1 {
		t.Fatal("preview reused", err)
	}
}

func TestUnsafeTargetsHaveNoMutationPath(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*cua.WindowObservation)
		want   error
	}{
		{"wrong window", func(o *cua.WindowObservation) { o.WindowRef = "different" }, ErrChanged},
		{"partial", func(o *cua.WindowObservation) { o.ElementsComplete = false }, ErrPartial},
		{"ambiguous", func(o *cua.WindowObservation) { o.Elements = append(o.Elements, o.Elements[0]) }, ErrAmbiguous},
		{"missing", func(o *cua.WindowObservation) { o.Elements = nil }, ErrMissing},
		{"moved", func(o *cua.WindowObservation) { o.Elements[0].ScreenBounds.X++ }, ErrChanged},
		{"off window", func(o *cua.WindowObservation) { o.Elements[0].ScreenBounds.X = 10 }, ErrBounds},
		{"bad size", func(o *cua.WindowObservation) { o.Elements[0].ScreenBounds.Width = math.NaN() }, ErrBounds},
		{"disabled", func(o *cua.WindowObservation) { o.Elements[0].Enabled = false }, ErrUnsupported},
		{"missing action", func(o *cua.WindowObservation) { o.Elements[0].Actions = nil }, ErrUnsupported},
		{"unknown state", func(o *cua.WindowObservation) { o.Elements[0].Checked = nil }, ErrUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &desktop{t: t, observe: func(i int, o *cua.WindowObservation) {
				if i == 2 {
					tc.change(o)
				}
			}}
			p := prepare(t, start(t, d.session()))
			if _, err := p.Apply(); !errors.Is(err, tc.want) || d.writes != 0 {
				t.Fatalf("got %v, want %v without dispatch", err, tc.want)
			}
		})
	}
}

func TestUserAlreadyMadeTheChange(t *testing.T) {
	for _, at := range []int{1, 2} {
		d := &desktop{t: t, observe: func(i int, o *cua.WindowObservation) {
			if i >= at {
				*o.Elements[0].Checked = true
			}
		}}
		p := prepare(t, start(t, d.session()))
		r, err := p.Apply()
		if err != nil || p.Satisfied() != (at == 1) || r.Dispatched || !r.Matched || d.writes != 0 {
			t.Fatal("conditional toggle turned into an unconditional click", r, err)
		}
	}
}

func TestDelayedResultRetriesOnlyObservation(t *testing.T) {
	d := &desktop{t: t}
	d.perform = func(_ context.Context, in cua.PerformActionInput) (cua.ActionOutput, *cua.ActionRequest, error) {
		if in.ObserveAfter != nil {
			t.Fatal("unsupported observe_after")
		}
		return cua.ActionOutput{Dispatched: true}, nil, nil
	}
	d.observe = func(i int, o *cua.WindowObservation) {
		if i == 4 {
			*o.Elements[0].Checked = true
		}
	}
	s := d.session()
	s.target.ObserveAfter = false
	r, err := prepare(t, start(t, s)).Apply()
	if err != nil || !r.Matched || d.reads != 4 || d.writes != 1 {
		t.Fatal("delayed result not verified once", r, err)
	}
}

func TestSteerDuringPreviewAndStopDuringRevalidation(t *testing.T) {
	d := &desktop{t: t}
	s := d.session()
	stale := prepare(t, start(t, s))
	now := start(t, s)
	if _, err := stale.Apply(); !errors.Is(err, ErrSuperseded) {
		t.Fatal("stale direction", err)
	}
	p := prepare(t, now)
	started, release := make(chan struct{}), make(chan struct{})
	d.observe = func(_ int, _ *cua.WindowObservation) { close(started); <-release }
	done := make(chan error, 1)
	go func() { _, err := p.Apply(); done <- err }()
	<-started
	var group sync.WaitGroup
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := s.Stop(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	close(release)
	if err := <-done; !errors.Is(err, ErrStopped) || d.writes != 0 || d.closed.Load() != 1 {
		t.Fatal("stop queued or target changed", err)
	}
	if _, err := s.Begin(context.Background()); !errors.Is(err, ErrStopped) {
		t.Fatal("stopped session reopened")
	}
}

func TestUnknownMutationStaysBlockedAcrossInstructions(t *testing.T) {
	// The real SDK supplies the original request identity even on a lost IPC connection.
	root := t.TempDir()
	path := filepath.Join(root, "token")
	if err := os.WriteFile(path, []byte(strings.Repeat("a", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	offline, err := cua.NewClient(cua.Config{Endpoint: filepath.Join(root, "missing"), TokenFile: path})
	if err != nil {
		t.Fatal(err)
	}
	d := &desktop{t: t}
	d.perform = func(ctx context.Context, in cua.PerformActionInput) (cua.ActionOutput, *cua.ActionRequest, error) {
		return offline.PerformAction(ctx, in, 200*time.Millisecond)
	}
	s := d.session()
	r, err := prepare(t, start(t, s)).Apply()
	var unknown *cua.MutationIndeterminateError
	if !errors.As(err, &unknown) || r.RequestID == "" || s.Pending() != r.RequestID {
		t.Fatal("lost mutation identity", err)
	}
	for _, state := range []cua.MutationDisposition{cua.MutationDispositionUnknown, cua.MutationDispositionPending, cua.MutationDispositionIndeterminate, cua.MutationDispositionNotDispatched} {
		if _, err := start(t, s).Prepare(Checked(toggle, true)); !errors.Is(err, ErrPending) {
			t.Fatal("unknown mutation did not block the next change")
		}
		d.disposition = state
		q, err := s.Reconcile(context.Background())
		if err != nil || q.RequestID != r.RequestID {
			t.Fatal("incorrect reconciliation", err)
		}
	}
	prepare(t, start(t, s))
	if d.writes != 1 || s.Pending() != "" {
		t.Fatal("reconciliation dispatched another action")
	}
}

func TestConditionalChangeTypes(t *testing.T) {
	on := true
	r := &cua.AccessibilityRangeValue{Minimum: 0, Maximum: 100, Value: 30}
	for _, tc := range []struct {
		name   string
		goal   Goal
		node   cua.AccessibilityElement
		action cua.Action
	}{
		{"expanded", Expanded(toggle, true), cua.AccessibilityElement{Expanded: &on, Actions: []string{"set_expanded"}}, cua.SetExpanded{ElementRef: "fresh", Expanded: true}},
		{"radio", Selected(toggle), cua.AccessibilityElement{Role: "radiobutton", Checked: &on, Actions: []string{"select"}}, cua.SelectElement{ElementRef: "fresh"}},
		{"selected", Selected(toggle), cua.AccessibilityElement{Selected: &on, Actions: []string{"select"}}, cua.SelectElement{ElementRef: "fresh"}},
		{"range", Range(slider, 30), cua.AccessibilityElement{RangeValue: r, Actions: []string{"set_range_value"}}, cua.SetRangeValue{ElementRef: "fresh", Value: 30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := tc.node
			e.ElementRef = "fresh"
			e.Enabled = true
			if _, matched, err := tc.goal.inspect(e); err != nil || !matched {
				t.Fatal("valid goal not recognized", err)
			}
			if got, err := tc.goal.action(e); err != nil || got != tc.action {
				t.Fatal("wrong typed action", err)
			}
		})
	}
	for _, v := range []float64{math.NaN(), math.Inf(1), 101, -1} {
		if _, _, err := Range(slider, v).inspect(cua.AccessibilityElement{RangeValue: r}); !errors.Is(err, ErrUnsupported) {
			t.Fatal("unbounded range accepted")
		}
	}
}

func TestSteeringWhileVerifyingDoesNotHideDispatch(t *testing.T) {
	d := &desktop{t: t}
	s := d.session()
	d.perform = func(context.Context, cua.PerformActionInput) (cua.ActionOutput, *cua.ActionRequest, error) {
		s.Pause()
		return cua.ActionOutput{Dispatched: true}, nil, nil
	}
	r, err := prepare(t, start(t, s)).Apply()
	if !errors.Is(err, ErrSuperseded) || !r.Dispatched || r.Matched || d.writes != 1 {
		t.Fatal("incorrect partial result", err)
	}
}

func TestVerificationSurvivesOnlyTransientReadErrors(t *testing.T) {
	for _, tc := range []struct {
		code       cua.ErrorCode
		retryable  bool
		canRecover bool
	}{
		{cua.ErrorTargetUnavailable, true, true},
		{cua.ErrorBusy, true, true},
		{cua.ErrorTargetUnavailable, false, false},
		{cua.ErrorPermissionRequired, true, false},
		{cua.ErrorSessionUnavailable, true, false},
		{cua.ErrorUserActive, true, false},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			readErr := &cua.CUAError{Code: tc.code, Retryable: tc.retryable}
			d := &desktop{t: t}
			d.perform = func(context.Context, cua.PerformActionInput) (cua.ActionOutput, *cua.ActionRequest, error) {
				return cua.ActionOutput{Dispatched: true}, nil, nil
			}
			d.observeErr = func(i int) error {
				if i == 3 {
					return readErr
				}
				return nil
			}
			d.observe = func(i int, o *cua.WindowObservation) { *o.Elements[0].Checked = i == 4 }
			r, err := prepare(t, start(t, d.session())).Apply()
			if d.writes != 1 || !r.Dispatched || r.Matched != tc.canRecover {
				t.Fatalf("delivery or verification wrong, writes=%d matched=%v err=%v", d.writes, r.Matched, err)
			}
			if tc.canRecover {
				if err != nil || d.reads != 4 {
					t.Fatal("no read-only recovery", err)
				}
			} else if !errors.Is(err, ErrUnverified) || !errors.Is(err, readErr) || d.reads != 3 {
				t.Fatal("unexpected retry or missing evidence", err)
			}
		})
	}
}
