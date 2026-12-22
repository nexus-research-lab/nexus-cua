package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

func addRange(o *cua.WindowObservation) {
	private := "private input"
	o.Elements[0].Value = &private
	o.Elements = append(o.Elements, cua.AccessibilityElement{
		Name: slider.Name, Role: slider.Role, ElementRef: "never-forward", Enabled: true,
		ScreenBounds: &cua.ScreenRect{X: -480, Y: -50, Width: 127, Height: 23},
		RangeValue:   &cua.AccessibilityRangeValue{Value: 30, Minimum: 0, Maximum: 100},
	})
}

func TestTrackerReturnsOnlyChangedFactsFromOneRead(t *testing.T) {
	d := &desktop{t: t, observe: func(i int, o *cua.WindowObservation) {
		addRange(o)
		if i >= 3 {
			o.Elements[1].RangeValue.Value = 0
		}
		if i >= 4 {
			o.Elements[0].Checked = nil
		}
		if i >= 5 {
			o.Elements[1].Focused = true
		}
		if i >= 6 {
			o.WindowScreenBounds.Width++
		}
	}}
	turn := start(t, d.session())
	targets := []Target{toggle, slider}
	w, err := turn.Track(targets...)
	if err != nil {
		t.Fatal(err)
	}
	targets[0].Name = "should not affect tracker"
	first, err := w.Next()
	if err != nil || first.Base != 0 || first.Revision != 1 || len(first.Controls) != 2 || first.Controls[0].Checked != Off || !first.Controls[1].HasRange || first.Controls[1].Value != 30 {
		t.Fatal("bad initial view", first, err)
	}
	data, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []string{"obs-", "element-", "never-forward", "private input", toggle.Name, slider.Name, "action"} {
		if strings.Contains(string(data), excluded) {
			t.Fatal("leaked private fact", excluded)
		}
	}
	first.Controls[0].Checked = On
	if same, err := w.Next(); err != nil || same != nil {
		t.Fatal("transient refs or caller mutation caused an update", same, err)
	}
	value, err := w.Next()
	if err != nil || value.Base != 1 || value.Revision != 2 || len(value.Controls) != 1 || value.Controls[0].Index != 1 || value.Controls[0].Value != 0 || !value.Controls[0].HasRange {
		t.Fatal("expected range-only delta", value, err)
	}
	mixed, err := w.Next()
	if err != nil || len(mixed.Controls) != 1 || mixed.Controls[0].Checked != Unavailable {
		t.Fatal("unavailable treated as off", mixed, err)
	}
	focus, err := w.Next()
	if err != nil || len(focus.Controls) != 1 || !focus.Controls[0].Focused {
		t.Fatal("focus transition lost", focus, err)
	}
	reset, err := w.Next()
	if err != nil || reset.Base != 0 || reset.Revision != 5 || len(reset.Controls) != 2 {
		t.Fatal("missing baseline after movement", reset, err)
	}
	if d.reads != 6 || d.writes != 0 {
		t.Fatal("unexpected provider calls")
	}
}

func TestTrackerNeverBridgesGapsOrReusesPreview(t *testing.T) {
	d := &desktop{t: t, observe: func(i int, o *cua.WindowObservation) {
		addRange(o)
		switch i {
		case 3:
			o.ElementsComplete = false
		case 5:
			o.Elements = append(o.Elements, o.Elements[0])
		case 7:
			o.Elements[1].RangeValue.Minimum = math.NaN()
		}
	}}
	s := d.session()
	turn := start(t, s)
	for _, targets := range [][]Target{nil, {toggle, toggle}, {{Role: "checkbox"}}, make([]Target, MaxTrackedControls+1)} {
		if _, err := turn.Track(targets...); !errors.Is(err, ErrTargets) {
			t.Fatal("invalid watch accepted")
		}
	}
	p := prepare(t, turn)
	w, err := turn.Track(toggle, slider)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []error{ErrPartial, ErrAmbiguous, ErrUnsupported} {
		base, err := w.Next()
		if err != nil || base.Base != 0 || len(base.Controls) != 2 {
			t.Fatal("missing baseline", err)
		}
		if next, err := w.Next(); !errors.Is(err, want) || next != nil {
			t.Fatal("unsafe snapshot", next, err)
		}
	}
	if _, err := p.Apply(); !errors.Is(err, ErrChanged) {
		t.Fatal("old preview survived a guidance request", err)
	}
	start(t, s)
	if _, err := w.Next(); !errors.Is(err, ErrSuperseded) || d.reads != 7 || d.writes != 0 {
		t.Fatal("stale tracker fetched more content", err)
	}
}

func TestCanceledTrackerDoesNotLeakLateObservation(t *testing.T) {
	d := &desktop{t: t}
	s := d.session()
	d.observe = func(_ int, _ *cua.WindowObservation) { s.Pause() }
	w, err := start(t, s).Track(toggle)
	if err != nil {
		t.Fatal(err)
	}
	if delta, err := w.Next(); !errors.Is(err, ErrSuperseded) || delta != nil {
		t.Fatal("late event escaped", delta, err)
	}
}

// Measure the local projection independently of AX timing or model tokens.
func TestSyntheticProjectionBudget(t *testing.T) {
	const iterations = 30
	var fullBytes, projectedBytes, notifications int
	d := &desktop{t: t, observe: func(i int, o *cua.WindowObservation) {
		addRange(o)
		if i >= 15 {
			*o.Elements[0].Checked = true
		}
		for k := 2; k < 100; k++ {
			o.Elements = append(o.Elements, cua.AccessibilityElement{
				Role: "button", Name: "unrelated", Enabled: true, Actions: []string{"invoke"},
				ElementRef: cua.ElementRef(fmt.Sprintf("unused-%d-%d", i, k)),
			})
		}
		data, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		fullBytes += len(data)
	}}
	tracker, err := start(t, d.session()).Track(toggle, slider)
	if err != nil {
		t.Fatal(err)
	}
	for range iterations {
		delta, err := tracker.Next()
		if err != nil {
			t.Fatal(err)
		}
		if delta == nil {
			continue
		}
		notifications++
		data, err := json.Marshal(delta)
		if err != nil {
			t.Fatal(err)
		}
		projectedBytes += len(data)
	}
	if notifications != 2 || projectedBytes >= fullBytes || d.reads != iterations || d.writes != 0 {
		t.Fatal("incorrect delta projection", notifications, projectedBytes, fullBytes)
	}
	t.Logf("synthetic reads=%d notifications=%d full_bytes=%d target_bytes=%d", d.reads, notifications, fullBytes, projectedBytes)
}
