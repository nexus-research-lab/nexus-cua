// Command live-chart is the private Go helper bundled with the macOS example
// in tools/live-assist. It accepts only fixed chart controls, never selectors,
// coordinates, free text or arbitrary actions from the presentation layer.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
)

const (
	appID       = "dev.nexus.cua.live-chart"
	windowTitle = "Nexus Chart Lab"
	timeout     = 5 * time.Second
)

var (
	errNoApp       = errors.New("chart not registered")
	errNoWindow    = errors.New("chart window not found")
	errGeometry    = errors.New("unexpected chart geometry")
	errWindowState = errors.New("chart window not visible")
)

func openChart(ctx context.Context, allowEdit, capture bool) (*live.Session, error) {
	client, err := cua.NewClient(cua.Config{
		Endpoint:      os.Getenv("NEXUS_CUA_LIVE_ENDPOINT"),
		TokenFile:     os.Getenv("NEXUS_CUA_LIVE_TOKEN_FILE"),
		MaxFrameBytes: 4 << 20,
	})
	if err != nil {
		return nil, err
	}
	caps, err := client.GetCapabilities(ctx, timeout)
	if err != nil {
		return nil, err
	}
	if capture && (allowEdit || !slices.Contains(caps.CaptureModes, cua.CaptureModeWindow)) {
		return nil, live.ErrUnsupported
	}
	if !caps.AccessibilityTree || (allowEdit && !slices.Contains(caps.Actions, cua.ActionSelectElement)) {
		return nil, live.ErrUnsupported
	}
	apps, err := client.DiscoverApplications(ctx, timeout)
	if err != nil {
		return nil, err
	}
	app, err := cua.SelectApplication(apps.Applications, appID)
	if err != nil || app.ApplicationID != appID || app.Provenance.ExecutablePath == nil {
		return nil, errNoApp
	}
	helper, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// The example target is the sibling executable in our own bundle.
	chart, err := os.Stat(filepath.Join(filepath.Dir(helper), "NexusLiveChart"))
	if err != nil {
		return nil, err
	}
	candidate, err := os.Stat(*app.Provenance.ExecutablePath)
	if err != nil || !os.SameFile(candidate, chart) {
		return nil, live.ErrChanged
	}
	var actions []cua.ActionKind
	if allowEdit {
		actions = []cua.ActionKind{cua.ActionSelectElement}
	}
	manifest, err := live.Manifest(app.DiscoveryRef, 600, actions...)
	if err != nil {
		return nil, err
	}
	lease, err := client.OpenSession(ctx, cua.OpenSessionInput{Manifest: manifest}, timeout)
	if err != nil {
		return nil, err
	}
	adopted := false
	defer func() {
		if !adopted {
			_ = client.CloseSession(context.Background(), lease.SessionID, timeout)
		}
	}()
	window, err := waitForWindow(ctx, client, lease.SessionID)
	if err != nil {
		return nil, err
	}
	session, err := live.Bind(client, live.Binding{SessionID: lease.SessionID, WindowRef: window.WindowRef, ObserveAfter: caps.ObserveAfter, AllowWindowCapture: capture})
	adopted = err == nil
	return session, err
}

func waitForWindow(ctx context.Context, client *cua.Client, sid cua.SessionID) (*cua.WindowSummary, error) {
	for i := 0; i < 8; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(180 * time.Millisecond):
			}
		}
		windows, err := client.ListWindows(ctx, sid, nil, timeout)
		if err != nil {
			return nil, err
		}
		w, err := cua.SelectWindow(windows, windowTitle)
		if err != nil || w.Title != windowTitle {
			return nil, errNoWindow
		}
		if w.State == cua.WindowMinimized {
			return nil, errWindowState
		}
		// A transformed thumbnail can still be listed by title. Require a
		// normal window, then compare the full frame again in the UI.
		if w.Visible && w.State == cua.WindowNormal {
			return w, nil
		}
	}
	return nil, errGeometry
}

func reason(err error) string {
	var remote *cua.CUAError
	if errors.As(err, &remote) {
		if remote.RecoveryAction != nil && *remote.RecoveryAction == "focus_window" {
			return "ax_unavailable"
		}
		return string(remote.Code)
	}
	switch {
	case errors.Is(err, errGeometry):
		return "geometry"
	case errors.Is(err, errNoApp):
		return "app_missing"
	case errors.Is(err, errNoWindow):
		return "window_missing"
	case errors.Is(err, errWindowState):
		return "window_hidden"
	case errors.Is(err, live.ErrMissing):
		return "missing"
	case errors.Is(err, live.ErrPartial):
		return "partial"
	case errors.Is(err, live.ErrUnsupported):
		return "unsupported"
	case errors.Is(err, live.ErrPending):
		return "unknown"
	case errors.Is(err, live.ErrChanged):
		return "changed"
	default:
		return "unavailable"
	}
}

func main() {
	allowEdit := len(os.Args) == 2 && os.Args[1] == "--allow-chart-selection"
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	session, err := openChart(ctx, allowEdit, false)
	cancel()
	out := json.NewEncoder(os.Stdout)
	if err != nil {
		_ = out.Encode(event{Kind: "failed", Code: reason(err)})
		return
	}
	h := newHost(session, allowEdit, func(e event) error { return out.Encode(e) })
	if err := out.Encode(event{Kind: "ready"}); err != nil {
		_ = session.Stop(context.Background())
		return
	}
	done := make(chan struct{})
	go func() { defer close(done); h.work() }()
	input := bufio.NewScanner(os.Stdin)
	input.Buffer(make([]byte, 1024), 1024)
	for input.Scan() {
		var msg command
		if json.Unmarshal(input.Bytes(), &msg) != nil || !h.handle(msg) {
			break
		}
	}
	// Revoke before waiting for the worker. EOF, malformed frames and Stop
	// follow the same path. No new session is opened here.
	err = session.Stop(context.Background())
	close(h.queue)
	<-done
	if err != nil {
		_ = out.Encode(event{Kind: "unconfirmed"})
	} else {
		_ = out.Encode(event{Kind: "stopped", Unresolved: session.Pending() != ""})
	}
}
