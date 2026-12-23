package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
)

// Only the example knows these local labels. The Swift UI sends the keys.
// There is no fallthrough from "guide" to a coordinate click.
var labels = map[string]string{
	"line": "折线图", "bar": "柱形图",
	"above": "图例在上方", "below": "图例在下方", "right": "图例在右侧",
}

type ticket struct {
	ID      uint64 `json:"id"`
	Version uint64 `json:"version"`
	Step    int    `json:"step"`
}

type command struct {
	ticket
	Op      string   `json:"op"`
	Final   bool     `json:"final"`
	Edit    bool     `json:"edit"`
	Targets []string `json:"targets"`
	Query   string   `json:"query,omitempty"`
}

type event struct {
	ticket
	Kind       string       `json:"kind"`
	Code       string       `json:"code,omitempty"`
	Target     string       `json:"target,omitempty"`
	Marker     *live.Marker `json:"marker,omitempty"`
	Current    bool         `json:"current,omitempty"`
	Unverified bool         `json:"unverified,omitempty"`
	Unresolved bool         `json:"unresolved,omitempty"`
}

type job struct {
	turn  *live.Turn
	watch *live.Watch
	command
}

// UI acknowledgement belongs to one visible step of one revision. Do not
// buffer speculative acknowledgements before the marker has been requested.
type approval struct {
	sync.Mutex
	key   ticket
	ready chan struct{}
}

func (a *approval) arm(key ticket) <-chan struct{} {
	a.Lock()
	defer a.Unlock()
	a.key = key
	a.ready = make(chan struct{})
	return a.ready
}

func (a *approval) accept(key ticket) {
	a.Lock()
	defer a.Unlock()
	if a.ready != nil && key == a.key {
		close(a.ready)
		a.ready = nil
	}
}

type host struct {
	session   *live.Session
	allowEdit bool
	emit      func(event) error
	queue     chan job
	approval  approval
	// Input sequencing has a single owner, the stdin reader.
	last     uint64
	input    *live.Input
	watch    *live.Watch
	watching ticket
}

func newHost(session *live.Session, edit bool, emit func(event) error) *host {
	return &host{session: session, allowEdit: edit, emit: emit, queue: make(chan job, 1)}
}

func validPlan(targets []string) bool {
	if len(targets) == 0 || len(targets) > 2 {
		return false
	}
	for _, key := range targets {
		if labels[key] == "" {
			return false
		}
	}
	if len(targets) == 1 {
		return true
	}
	return (targets[0] == "bar" || targets[0] == "line") && targets[1] != "line" && targets[1] != "bar"
}

func (msg command) valid() bool {
	if msg.Step != 0 {
		return false
	}
	if msg.Query != "" {
		return !msg.Edit && len(msg.Targets) == 0 && len(groups[msg.Query]) > 0
	}
	return validPlan(msg.Targets)
}

func (h *host) handle(msg command) bool {
	switch msg.Op {
	case "changed":
		if h.watch != nil && msg.ticket == h.watching {
			h.watch.Notify()
		}
	case "begin":
		if msg.ID <= h.last {
			return true
		}
		h.watch = nil
		h.last = msg.ID
		var err error
		h.input, err = h.session.StartInput(context.Background())
		return err == nil
	case "pause":
		h.input = nil
		h.watch = nil
		h.session.Pause()
	case "accept":
		h.approval.accept(msg.ticket)
	case "revise":
		if h.input == nil || h.last != msg.ID {
			return true
		}
		turn, err := h.input.Revise(msg.Version, msg.Final)
		if err != nil {
			return true
		}
		if msg.Final {
			h.input = nil
		}
		if !msg.Final && len(msg.Targets) == 0 && msg.Query == "" {
			return true
		}
		if !msg.valid() {
			return false
		}
		// Only the newest pending input matters. A running worker has
		// already been interrupted by StartInput or Revise.
		select {
		case <-h.queue:
		default:
		}
		h.watch = nil
		if msg.Final && !msg.Edit {
			h.watch, err = turn.Watch(4*time.Second, 800*time.Millisecond, 8)
			if err != nil {
				return false
			}
			h.watching = msg.ticket
		}
		h.queue <- job{turn: turn, command: msg, watch: h.watch}
	default: // stop or invalid input
		return false
	}
	return true
}

func (h *host) work() {
	for j := range h.queue {
		if j.turn.Context().Err() != nil {
			continue
		}
		err := h.run(j)
		if errors.Is(err, live.ErrNewGrant) {
			// A late takeover invalidates the grant even for a newer command.
			_ = h.session.Stop(context.Background())
			_ = h.emit(event{ticket: j.ticket, Kind: "grant_required", Code: reason(err),
				Unverified: errors.Is(err, live.ErrUnverified)})
		} else if err != nil && j.turn.Context().Err() == nil {
			_ = h.emit(event{ticket: j.ticket, Kind: "failed", Code: reason(err)})
		}
	}
}

func (h *host) run(j job) error {
	if !j.Edit || !j.Final {
		return h.guide(j)
	}
	if !h.allowEdit {
		return h.emit(event{ticket: j.ticket, Kind: "readonly"})
	}
	for step, key := range j.Targets {
		j.Step = step
		report := event{ticket: j.ticket, Target: key}
		preview, err := j.turn.Prepare(live.Selected(radio(key)))
		if err != nil {
			return err
		}
		if !preview.Satisfied() {
			ready := h.approval.arm(j.ticket)
			marker := preview.Marker()
			if err := h.emit(event{ticket: j.ticket, Kind: "preview", Target: key, Marker: &marker}); err != nil {
				return err
			}
			select {
			case <-j.turn.Context().Done():
				return context.Cause(j.turn.Context())
			case <-time.After(5 * time.Second):
				return live.ErrChanged
			case <-ready:
			}
		}
		receipt, err := preview.Apply()
		if err != nil {
			// Report uncertainty separately from presentation. A superseding
			// revision must never erase evidence of a previous dispatch.
			if h.session.Pending() != "" {
				// A disconnected wait cannot recall an admitted operation.
				// Retire this grant before querying the original identity.
				// The stdin owner shares Stop's result and reports whether
				// revocation was confirmed in its final response.
				_ = h.session.Stop(context.Background())
				outcome, _ := h.session.Reconcile(context.Background())
				report.Kind = "retired"
				report.Code = string(outcome.Disposition)
				report.Unresolved = h.session.Pending() != ""
				return h.emit(report)
			}
			if receipt.Dispatched {
				if errors.Is(err, live.ErrNewGrant) {
					return errors.Join(live.ErrUnverified, err)
				}
				report.Kind = "interrupted"
				return h.emit(report)
			}
			return err
		}
		if !receipt.Matched {
			return live.ErrUnverified
		}
		report.Kind = "matched"
		if !receipt.Dispatched {
			report.Kind = "unchanged"
		}
		if err := h.emit(report); err != nil {
			return err
		}
	}
	return nil
}
