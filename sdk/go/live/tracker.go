package live

import (
	"errors"
	"slices"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

// A small set of controls can share one observation, independent of how
// many unrelated elements are present in the bound window.
const MaxTrackedControls = 8

var ErrTargets = errors.New("live: expected one to eight distinct named controls")

// Flag distinguishes a missing or mixed native value from a genuine false.
type Flag string

const (
	Unavailable Flag = ""
	On          Flag = "on"
	Off         Flag = "off"
)

func flag(v *bool) Flag {
	if v == nil {
		return Unavailable
	}
	if *v {
		return On
	}
	return Off
}

// ControlState is indexed by the caller's target order. Values contain no
// labels, free text, pixels, action refs or mutable provider-owned pointers.
// A slider's numeric value is meaningful only when HasRange is true.
type ControlState struct {
	Index    int            `json:"index"`
	Bounds   cua.ScreenRect `json:"bounds"`
	Enabled  bool           `json:"enabled"`
	Focused  bool           `json:"focused"`
	Selected Flag           `json:"selected,omitempty"`
	Checked  Flag           `json:"checked,omitempty"`
	Expanded Flag           `json:"expanded,omitempty"`
	HasRange bool           `json:"has_range,omitempty"`
	Value    float64        `json:"value,omitempty"`
	Minimum  float64        `json:"minimum,omitempty"`
	Maximum  float64        `json:"maximum,omitempty"`
	ReadOnly bool           `json:"read_only,omitempty"`
}

// Delta replaces the listed controls in the last delivered revision. Base
// zero replaces the whole local view. Never apply a delta to a different
// tracker or base. Start another tracker if the receiver loses its baseline.
type Delta struct {
	Base     uint64         `json:"base"`
	Revision uint64         `json:"revision"`
	Window   cua.ScreenRect `json:"window"`
	Controls []ControlState `json:"controls"`
}

// Tracker is a pull-based, turn-local view. No timers, goroutines or provider
// calls survive the caller. Use a single consumer and discard it on takeover.
type Tracker struct {
	turn     *Turn
	targets  []Target
	revision uint64
	window   cua.ScreenRect
	previous []ControlState
}

// Track selects exact targets in the same window. It starts no background
// work and does not extend the lifetime of the turn or runtime grant.
func (t *Turn) Track(targets ...Target) (*Tracker, error) {
	if err := t.check(false); err != nil {
		return nil, err
	}
	if len(targets) == 0 || len(targets) > MaxTrackedControls {
		return nil, ErrTargets
	}
	for i, target := range targets {
		if target.Name == "" || target.Role == "" || slices.Contains(targets[:i], target) {
			return nil, ErrTargets
		}
	}
	return &Tracker{turn: t, targets: slices.Clone(targets)}, nil
}

// Next makes one screenshot-free interactive observation. Like Guide, it
// discards any outstanding action preview. Unchanged views return (nil,nil).
// On any error clear the presentation immediately. A later successful sample
// starts from a full baseline, even when the old geometry has returned.
func (w *Tracker) Next() (*Delta, error) {
	t := w.turn
	if err := t.enter(); err != nil {
		return nil, err
	}
	defer t.leave()
	t.preview = nil
	prior := w.previous
	w.previous = nil
	obs, err := t.observe(t.ctx)
	if err != nil {
		return nil, err
	}
	if obs.WindowScreenBounds != w.window {
		prior = nil
	}
	next := make([]ControlState, len(w.targets))
	var changes []ControlState
	for i, target := range w.targets {
		e, marker, err := locate(&obs, target)
		if err != nil {
			return nil, err
		}
		state := ControlState{
			Index: i, Bounds: marker.Control, Enabled: e.Enabled, Focused: e.Focused,
			Checked: flag(e.Checked), Selected: flag(e.Selected), Expanded: flag(e.Expanded),
		}
		if r := e.RangeValue; r != nil {
			if !validRange(r) {
				return nil, ErrUnsupported
			}
			state.HasRange, state.Value, state.ReadOnly = true, r.Value, r.ReadOnly
			state.Minimum, state.Maximum = r.Minimum, r.Maximum
		}
		next[i] = state
		if prior == nil || prior[i] != state {
			changes = append(changes, state)
		}
	}
	if err := t.check(false); err != nil {
		return nil, err
	}
	w.previous, w.window = next, obs.WindowScreenBounds
	if len(changes) == 0 {
		return nil, nil
	}
	base := w.revision
	if prior == nil {
		base = 0
	}
	w.revision++
	return &Delta{Base: base, Revision: w.revision, Window: w.window, Controls: changes}, nil
}
