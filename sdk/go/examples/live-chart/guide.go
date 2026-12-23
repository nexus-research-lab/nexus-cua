package main

import "github.com/nexus-research-lab/nexus-cua/sdk/go/live"

// Only the read side accepts a query. Group members come from the fixture,
// never from a transcript. Each answer uses one complete fresh observation.
var groups = map[string][]string{
	"style":  {"line", "bar"},
	"legend": {"above", "below", "right"},
}

func radio(key string) live.Target {
	return live.Target{Role: "radiobutton", Name: labels[key]}
}

func selection(controls []live.ControlState) (int, error) {
	selected := -1
	for i, c := range controls {
		value := c.Checked
		if value == live.Unavailable {
			value = c.Selected
		}
		switch value {
		case live.On:
			if selected >= 0 {
				return 0, live.ErrAmbiguous
			}
			selected = i
		case live.Off:
		default:
			return 0, live.ErrUnsupported
		}
	}
	if selected < 0 {
		return 0, live.ErrMissing
	}
	return selected, nil
}

func (h *host) guide(j job) error {
	keys := groups[j.Query]
	if j.Query == "" {
		keys = j.Targets[:1]
	}
	targets := make([]live.Target, len(keys))
	for i, key := range keys {
		targets[i] = radio(key)
	}
	tracker, err := j.turn.Track(targets...)
	if err != nil {
		return err
	}
	initial, err := tracker.Next()
	if err != nil {
		return err
	}
	index := 0
	if j.Query != "" {
		index, err = selection(initial.Controls)
		if err != nil {
			return err
		}
	}
	report := event{ticket: j.ticket, Kind: "guide", Target: keys[index], Current: j.Query != "",
		Marker: &live.Marker{Window: initial.Window, Control: initial.Controls[index].Bounds}}
	if err := h.emit(report); err != nil || j.watch == nil {
		return err
	}
	// The event carries no geometry. Only a fresh semantic read can
	// invalidate the marker. Withdraw it when the watch budget runs out.
	for {
		ok, err := j.watch.Wait()
		if err != nil {
			return err
		}
		if !ok {
			return h.emit(event{ticket: j.ticket, Kind: "expired"})
		}
		changed, err := tracker.Next()
		if err != nil {
			return err
		}
		if changed == nil {
			continue
		}
		for _, current := range changed.Controls {
			original := initial.Controls[current.Index]
			if changed.Window != initial.Window || current.Bounds != original.Bounds || current.Enabled != original.Enabled ||
				current.Selected != original.Selected || current.Checked != original.Checked {
				reason := "poll"
				if j.watch.Notified() {
					reason = "event"
				}
				return h.emit(event{ticket: j.ticket, Kind: "invalidated", Target: report.Target, Code: reason})
			}
		}
	}
}
