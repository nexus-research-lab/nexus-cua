package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
)

// Tests the actual host, live SDK and Swift assistant against hidden AppKit
// controls. Test pipes, an in-process control adapter and a geometry probe
// stand in for the helper process, real sidecar and visible overlay. No
// endpoint, token, microphone, screen recording or desktop input is used.
type sample struct {
	Window   cua.ScreenRect
	Controls map[string]struct {
		Box     cua.ScreenRect
		Checked bool
	}
}

type chartFixture struct {
	emit    func(event) error
	samples chan sample
	edit    bool
	version int
	writes  []string
}

func (f *chartFixture) read(ctx context.Context, e event) (cua.WindowObservation, error) {
	if err := f.emit(e); err != nil {
		return cua.WindowObservation{}, err
	}
	select {
	case data := <-f.samples:
		f.version++
		o := cua.WindowObservation{
			WindowRef: "chart", ObservationID: cua.ObservationID(fmt.Sprint(f.version)),
			WindowScreenBounds: data.Window, ElementsComplete: len(data.Controls) == len(labels),
		}
		for key, c := range data.Controls {
			o.Elements = append(o.Elements, cua.AccessibilityElement{
				ElementRef: cua.ElementRef(fmt.Sprintf("%d/%s", f.version, key)), Role: "radiobutton", Name: labels[key],
				ScreenBounds: &c.Box, Checked: &c.Checked, Enabled: true, Actions: []string{"select"},
			})
		}
		return o, nil
	case <-ctx.Done():
		return cua.WindowObservation{}, ctx.Err()
	case <-time.After(2 * time.Second):
		return cua.WindowObservation{}, errors.New("missing fixture sample")
	}
}

func (f *chartFixture) ObserveWindow(ctx context.Context, in cua.ObserveWindowInput, _ time.Duration) (cua.WindowObservation, error) {
	if in.WindowRef != "chart" || in.SessionID != "grant" || in.IncludeScreenshot {
		return cua.WindowObservation{}, live.ErrUnsupported
	}
	return f.read(ctx, event{Kind: "inspect"})
}

func (f *chartFixture) PerformAction(ctx context.Context, in cua.PerformActionInput, _ time.Duration) (cua.ActionOutput, *cua.ActionRequest, error) {
	action, ok := in.Action.(cua.SelectElement)
	version, key, _ := strings.Cut(string(action.ElementRef), "/")
	if !f.edit || !ok || in.SessionID != "grant" || in.WindowRef != "chart" || labels[key] == "" || version != fmt.Sprint(f.version) || version != string(in.ObservationID) {
		return cua.ActionOutput{}, nil, live.ErrUnsupported
	}
	f.writes = append(f.writes, key)
	after, err := f.read(ctx, event{Kind: "press", Target: key})
	return cua.ActionOutput{Dispatched: true, Observation: &after}, nil, err
}

func (f *chartFixture) ReconcileMutation(context.Context, cua.RequestID, time.Duration, time.Duration) (cua.MutationReconciliation, error) {
	return cua.MutationReconciliation{}, live.ErrUnsupported
}

func (f *chartFixture) CloseSession(context.Context, cua.SessionID, time.Duration) error { return nil }

func TestAppKitChart(t *testing.T) {
	path := os.Getenv("NEXUS_CUA_CHART_CHECK")
	if path == "" {
		t.Skip("run make live-chart-check to build the hidden AppKit fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, path)
	child.Stderr = os.Stderr
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	encoder := json.NewEncoder(input)
	emit := func(e event) error { return encoder.Encode(e) }
	var h *host
	var f *chartFixture
	var done chan struct{}
	closeGrant := func() {
		if h != nil {
			_ = h.session.Stop(context.Background())
			close(h.queue)
			<-done
			h = nil
		}
	}
	defer func() {
		if t.Failed() {
			cancel()
		}
		closeGrant()
		input.Close()
		if err := child.Wait(); err != nil {
			t.Error(err)
		}
	}()
	grants := 0
	messages := bufio.NewScanner(output)
	messages.Buffer(make([]byte, 2048), 2048)
	for messages.Scan() {
		var msg struct {
			command
			sample
		}
		if err := json.Unmarshal(messages.Bytes(), &msg); err != nil {
			t.Fatal(err)
		}
		switch msg.Op {
		case "open":
			if h != nil || grants > 1 || msg.Edit != (grants == 1) {
				t.Fatal("unexpected test grant")
			}
			grants++
			f = &chartFixture{emit: emit, samples: make(chan sample, 1), edit: msg.Edit}
			session, err := live.Bind(f, live.Binding{SessionID: "grant", WindowRef: "chart", ObserveAfter: true})
			if err != nil {
				t.Fatal(err)
			}
			h = newHost(session, msg.Edit, emit)
			done = make(chan struct{})
			go func() { defer close(done); h.work() }()
			if err := emit(event{Kind: "ready"}); err != nil {
				t.Fatal(err)
			}
		case "sample":
			if f == nil {
				t.Fatal("no fixture")
			}
			select {
			case f.samples <- msg.sample:
			default:
				t.Fatal("unsolicited sample")
			}
		case "stop":
			if h == nil {
				t.Fatal("unexpected close")
			}
			closeGrant()
			if !f.edit && len(f.writes) > 0 {
				t.Fatal("read-only write")
			}
			if err := emit(event{Kind: "stopped"}); err != nil {
				t.Fatal(err)
			}
		default:
			if h == nil || !h.handle(msg.command) {
				t.Fatal("unexpected command")
			}
		}
	}
	if err := messages.Err(); err != nil {
		t.Fatal(err)
	}
	if grants != 2 || h != nil || !slices.Equal(f.writes, []string{"bar", "right"}) {
		t.Fatal("expected closed grants and precisely two edits")
	}
}
