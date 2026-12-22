//go:build unix

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
)

// A synthetic sidecar exercises the unmodified Go client, frame I/O, revision
// gate and the host worker even when no graphical desktop is available.
type chartServer struct {
	t          *testing.T
	version    int
	writes     []string
	closed     bool
	lastStep   string
	lostID     string
	reconciled bool
}

func (s *chartServer) view() cua.WindowObservation {
	s.version++
	o := cua.WindowObservation{
		ObservationID: cua.ObservationID(fmt.Sprint(s.version)), WindowRef: "chart",
		WindowScreenBounds: cua.ScreenRect{Width: 824, Height: 448}, ElementsComplete: true,
	}
	style, legend := "line", "above"
	for _, key := range s.writes {
		if key == "bar" || key == "line" {
			style = key
		} else {
			legend = key
		}
	}
	for i, key := range []string{"bar", "below", "right", "line", "above"} {
		checked := key == style || key == legend
		o.Elements = append(o.Elements, cua.AccessibilityElement{
			ElementRef:   cua.ElementRef(fmt.Sprintf("%d/%s", s.version, key)),
			ScreenBounds: &cua.ScreenRect{X: 20, Y: float64(30*i + 10), Width: 100, Height: 18},
			Name:         labels[key], Role: "radiobutton", Enabled: true, Checked: &checked, Actions: []string{"select"},
		})
	}
	// The control moves between the first two read-only snapshots.
	if s.version == 2 {
		o.Elements[0].ScreenBounds.X++
	}
	return o
}

func (s *chartServer) respond(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	var n uint32
	if err := binary.Read(conn, binary.BigEndian, &n); err != nil || n > 4096 {
		return
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(conn, data); err != nil {
		return
	}
	var request struct {
		ID      string `json:"request_id"`
		Command struct {
			Operation string
			Input     struct {
				Action struct {
					Kind string
					Ref  string `json:"element_ref"`
				}
				QueryID     string `json:"request_id"`
				Window      string `json:"window_ref"`
				Observation string `json:"observation_id"`
				Session     string `json:"session_id"`
				Pixels      bool   `json:"include_screenshot"`
			}
		}
	}
	if err := json.Unmarshal(data, &request); err != nil {
		s.t.Error(err)
		return
	}
	input := request.Command.Input
	if request.Command.Operation == "reconcile_mutation" {
		if !s.closed || s.reconciled || s.lostID == "" || input.QueryID != s.lostID {
			s.t.Error("expected a single read of the lost request after revocation")
			return
		}
	} else if s.closed || input.Session != "grant" || input.Pixels || (request.Command.Operation != "close_session" && input.Window != "chart") {
		s.t.Error("scope violation")
		return
	}
	result := map[string]any{}
	outcome := map[string]any{"status": "success", "result": result}
	takeover := func() {
		outcome = map[string]any{"status": "error", "error": cua.CUAError{
			Code: cua.ErrorUserActive, Message: "takeover", MutationStatus: cua.MutationNotDispatched,
		}}
	}
	switch request.Command.Operation {
	case "observe_window":
		if s.lastStep == "takeover_during_readback" && slices.Contains(s.writes, "line") {
			takeover()
			break
		}
		result["result_type"] = "window_observed"
		result["data"] = s.view()
	case "perform_action":
		version, key, _ := strings.Cut(input.Action.Ref, "/")
		if input.Action.Kind != "select_element" || input.Observation != fmt.Sprint(s.version) || version != input.Observation || labels[key] == "" {
			s.t.Error("invalid dispatch or stale reference")
			return
		}
		if s.lastStep == "takeover" && key == "line" {
			takeover()
			break
		}
		s.writes = append(s.writes, key)
		if s.lastStep == "lost_receipt" && key == "line" {
			s.lostID = request.ID
			return
		}
		result["result_type"] = "action_performed"
		var after *cua.WindowObservation
		if s.lastStep != "takeover_during_readback" || key != "line" {
			view := s.view()
			after = &view
		}
		result["data"] = cua.ActionOutput{
			Observation: after, Dispatched: true, DeliveryMode: cua.DeliverySemantic,
			EffectStatus: cua.ActionEffectUnverified, EvidenceKind: cua.ActionEvidenceDispatchAcceptance,
			ForegroundRestoration: cua.ForegroundRestorationNotRequested,
		}
	case "reconcile_mutation":
		s.reconciled = true
		result["result_type"] = "mutation_reconciled"
		result["data"] = cua.MutationReconciliation{RequestID: cua.RequestID(s.lostID), RuntimeEpoch: "fixture", Admission: cua.MutationAdmissionAdmitted, Disposition: cua.MutationDispositionIndeterminate}
	case "close_session":
		result["result_type"] = "acknowledged"
		s.closed = true
	default:
		s.t.Error("unexpected action", request.Command.Operation)
		return
	}
	data, err := json.Marshal(map[string]any{"protocol_version": cua.ProtocolVersion, "request_id": request.ID, "outcome": outcome})
	if err != nil {
		s.t.Error(err)
		return
	}
	if binary.Write(conn, binary.BigEndian, uint32(len(data))) == nil {
		_, _ = conn.Write(data)
	}
}

func TestChartTurnSequence(t *testing.T) {
	for _, lastStep := range []string{"stop_preview", "lost_receipt", "takeover", "takeover_during_readback"} {
		t.Run(lastStep, func(t *testing.T) { exerciseChart(t, lastStep) })
	}
}

func exerciseChart(t *testing.T, lastStep string) {
	// Short private root keeps the endpoint within macOS's Unix path limit.
	root, err := os.MkdirTemp("/tmp", "chart-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	token := filepath.Join(root, "token")
	if err := os.WriteFile(token, []byte(strings.Repeat("x", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "test.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := &chartServer{t: t, lastStep: lastStep}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.respond(conn)
		}
	}()
	defer func() { listener.Close(); <-done }()
	client, err := cua.NewClient(cua.Config{Endpoint: path, TokenFile: token})
	if err != nil {
		t.Fatal(err)
	}
	session, err := live.Bind(client, live.Binding{SessionID: "grant", WindowRef: "chart", ObserveAfter: true})
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan event, 16)
	h := newHost(session, true, func(e event) error { events <- e; return nil })
	worker := make(chan struct{})
	go func() { defer close(worker); h.work() }()
	defer func() { session.Pause(); close(h.queue); <-worker }()
	expect := func(kind, key string) ticket {
		t.Helper()
		select {
		case e := <-events:
			if e.Kind != kind || e.Target != key {
				t.Fatalf("wanted %s %s, got %s %s %s", kind, key, e.Kind, e.Target, e.Code)
			}
			if kind == "grant_required" && e.Unverified != (lastStep == "takeover_during_readback") {
				t.Fatal("lost distinction between takeover before dispatch and while reading back")
			}
			return e.ticket
		case <-time.After(2 * time.Second):
			t.Fatalf("missing %s", kind)
		}
		return ticket{}
	}
	send := func(op string, id, rev uint64, final bool, targets ...string) {
		t.Helper()
		if !h.handle(command{Op: op, ticket: ticket{ID: id, Version: rev}, Final: final, Edit: true, Targets: targets}) {
			t.Fatal("command rejected")
		}
	}
	send("begin", 1, 0, false)
	h.handle(command{Op: "revise", ticket: ticket{ID: 1, Version: 1}, Final: true, Targets: []string{"bar"}})
	guide := expect("guide", "bar")
	h.handle(command{Op: "changed", ticket: guide})
	expect("invalidated", "bar")
	send("begin", 2, 0, false)
	send("revise", 2, 1, false, "bar")
	expect("guide", "bar")
	send("revise", 2, 2, true, "bar", "below")
	h.handle(command{Op: "accept", ticket: expect("preview", "bar")})
	expect("matched", "bar")
	stale := expect("preview", "below")
	send("begin", 3, 0, false)
	send("revise", 3, 1, true, "right")
	h.handle(command{Op: "accept", ticket: stale})
	send("revise", 2, 3, true, "below")
	send("revise", 3, 2, true, "below")
	h.handle(command{Op: "accept", ticket: expect("preview", "right")})
	expect("matched", "right")
	send("begin", 4, 0, false)
	send("revise", 4, 1, true, "right")
	expect("unchanged", "right")
	for index, query := range []string{"style", "legend"} {
		id := uint64(5 + index)
		send("begin", id, 0, false)
		if !h.handle(command{Op: "revise", ticket: ticket{ID: id, Version: 1}, Final: true, Query: query}) {
			t.Fatal("query rejected")
		}
		expect("guide", []string{"bar", "right"}[index])
	}
	send("begin", 7, 0, false)
	send("revise", 7, 1, true, "line")
	last := expect("preview", "line")
	want := []string{"bar", "right"}
	if lastStep == "takeover" || lastStep == "takeover_during_readback" {
		if lastStep == "takeover_during_readback" {
			want = append(want, "line")
		}
		h.handle(command{Op: "accept", ticket: last})
		expect("grant_required", "")
		if h.handle(command{Op: "begin", ticket: ticket{ID: 8}}) {
			t.Fatal("user takeover did not retire the grant")
		}
	}
	if lastStep == "lost_receipt" {
		h.handle(command{Op: "accept", ticket: last})
		expect("retired", "line")
		if session.Pending() == "" {
			t.Fatal("lost request identity was discarded")
		}
		if h.handle(command{Op: "begin", ticket: ticket{ID: 8}}) {
			t.Fatal("retired grant reopened")
		}
		want = append(want, "line")
	}
	if err := session.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.handle(command{Op: "accept", ticket: last})
	listener.Close()
	<-done
	if !server.closed || server.reconciled != (lastStep == "lost_receipt") || !slices.Equal(server.writes, want) {
		t.Fatal("unexpected final state", server.writes, server.closed)
	}
}
