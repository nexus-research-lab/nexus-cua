package live

import (
	"errors"
	"math"
	"slices"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

var (
	ErrPartial     = errors.New("live: incomplete accessibility tree")
	ErrMissing     = errors.New("live: control not found")
	ErrAmbiguous   = errors.New("live: more than one matching control")
	ErrBounds      = errors.New("live: control lacks visible in-window bounds")
	ErrUnsupported = errors.New("live: unavailable control state or action")
)

// Target selects exactly one control within the bound window. Neither field
// is a pattern, an executable reference or a persistent UI identity.
type Target struct{ Role, Name string }

// Marker is transient logical screen geometry for a non-interactive overlay.
// It contains no AX content, input text, pixels, or executable references.
type Marker struct {
	Window  cua.ScreenRect `json:"window"`
	Control cua.ScreenRect `json:"control"`
}

func validRect(r cua.ScreenRect) bool {
	return r.Width > 0 && r.Height > 0 && r.X+r.Width > r.X && r.Y+r.Height > r.Y &&
		!math.IsInf(r.X+r.Width, 0) && !math.IsInf(r.Y+r.Height, 0)
}

func locate(obs *cua.WindowObservation, target Target) (cua.AccessibilityElement, Marker, error) {
	if !obs.ElementsComplete || obs.ElementsTruncation != nil {
		return cua.AccessibilityElement{}, Marker{}, ErrPartial
	}
	if target.Name == "" || target.Role == "" {
		return cua.AccessibilityElement{}, Marker{}, ErrMissing
	}
	var found *cua.AccessibilityElement
	for i := range obs.Elements {
		e := &obs.Elements[i]
		if e.Name != target.Name || e.Role != target.Role {
			continue
		}
		if found != nil {
			return cua.AccessibilityElement{}, Marker{}, ErrAmbiguous
		}
		found = e
	}
	if found == nil || found.ElementRef == "" {
		return cua.AccessibilityElement{}, Marker{}, ErrMissing
	}
	w, b := obs.WindowScreenBounds, found.ScreenBounds
	if b == nil || !validRect(w) || !validRect(*b) || b.X < w.X || b.Y < w.Y || b.X+b.Width > w.X+w.Width || b.Y+b.Height > w.Y+w.Height {
		return cua.AccessibilityElement{}, Marker{}, ErrBounds
	}
	return *found, Marker{Window: w, Control: *b}, nil
}

// Goal describes an intended end state, never an unconditional toggle.
type Goal struct {
	target Target
	kind   cua.ActionKind
	flag   bool
	value  float64
}

// Checked requests a binary checkbox or switch state.
func Checked(target Target, value bool) Goal {
	return Goal{target: target, kind: cua.ActionToggleElement, flag: value}
}

// Expanded requests one disclosure state.
func Expanded(target Target, value bool) Goal {
	return Goal{target: target, kind: cua.ActionSetExpanded, flag: value}
}

// Range requests an exact in-range numeric value.
func Range(target Target, value float64) Goal {
	return Goal{target: target, kind: cua.ActionSetRangeValue, value: value}
}

// Selected requests the selected state for one single-choice item.
func Selected(target Target) Goal {
	return Goal{target: target, kind: cua.ActionSelectElement}
}

// Keep only the facts relevant to the pending change, never a whole AX node.
type fact struct {
	flag             bool
	number, min, max float64
}

func (g Goal) inspect(e cua.AccessibilityElement) (fact, bool, error) {
	switch g.kind {
	case cua.ActionSelectElement:
		selected := e.Selected
		// AppKit exposes radio selection through AXValue (checked).
		if e.Role == "radiobutton" && e.Checked != nil {
			selected = e.Checked
		}
		if selected != nil {
			return fact{flag: *selected}, *selected, nil
		}
	case cua.ActionToggleElement:
		if e.Checked != nil {
			return fact{flag: *e.Checked}, *e.Checked == g.flag, nil
		}
	case cua.ActionSetExpanded:
		if e.Expanded != nil {
			return fact{flag: *e.Expanded}, *e.Expanded == g.flag, nil
		}
	case cua.ActionSetRangeValue:
		r := e.RangeValue
		if r != nil && validRange(r) && g.value >= r.Minimum && g.value <= r.Maximum {
			return fact{number: r.Value, min: r.Minimum, max: r.Maximum}, r.Value == g.value, nil
		}
	}
	return fact{}, false, ErrUnsupported
}

func (g Goal) action(e cua.AccessibilityElement) (cua.Action, error) {
	if e.Enabled {
		switch g.kind {
		case cua.ActionSelectElement:
			if slices.Contains(e.Actions, "select") {
				return cua.SelectElement{ElementRef: e.ElementRef}, nil
			}
		case cua.ActionToggleElement:
			if slices.Contains(e.Actions, "toggle") {
				return cua.ToggleElement{ElementRef: e.ElementRef}, nil
			}
		case cua.ActionSetExpanded:
			if slices.Contains(e.Actions, "set_expanded") {
				return cua.SetExpanded{ElementRef: e.ElementRef, Expanded: g.flag}, nil
			}
		case cua.ActionSetRangeValue:
			if e.RangeValue != nil && !e.RangeValue.ReadOnly && slices.Contains(e.Actions, "set_range_value") {
				return cua.SetRangeValue{ElementRef: e.ElementRef, Value: g.value}, nil
			}
		}
	}
	return nil, ErrUnsupported
}

func validRange(r *cua.AccessibilityRangeValue) bool {
	return !math.IsInf(r.Minimum, 0) && !math.IsInf(r.Maximum, 0) && r.Value >= r.Minimum && r.Value <= r.Maximum
}
