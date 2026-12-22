package live_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
)

// Opt-in native test. Only use with a fresh, dedicated repository fixture.
func TestNativeGuideSteerVerifyAndStop(t *testing.T) {
	if os.Getenv("NEXUS_CUA_LIVE_FIXTURE") != "1" {
		t.Skip("requires a dedicated macOS fixture and private sidecar")
	}
	client, err := cua.NewClient(cua.Config{Endpoint: os.Getenv("NEXUS_CUA_LIVE_ENDPOINT"), TokenFile: os.Getenv("NEXUS_CUA_LIVE_TOKEN_FILE"), MaxFrameBytes: 4 << 20})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	const timeout = 5 * time.Second
	caps, err := client.GetCapabilities(ctx, timeout)
	if err != nil {
		t.Fatal(err)
	}
	apps, err := client.DiscoverApplications(ctx, timeout)
	if err != nil {
		t.Fatal(err)
	}
	const id = "dev.nexus.cua.native-fixture"
	app, err := cua.SelectApplication(apps.Applications, id)
	if err != nil || app.ApplicationID != id {
		t.Fatal("exact fixture unavailable", err)
	}
	open := func(writable bool) (*live.Session, cua.SessionID) {
		t.Helper()
		manifest := cua.CapabilityManifest{ApplicationRefs: []cua.DiscoveryRef{app.DiscoveryRef}, Mode: cua.PermissionReadOnly, AllowedActions: []cua.ActionKind{}, TTLSeconds: 30}
		if writable {
			manifest.Mode = cua.PermissionBounded
			manifest.AllowedActions = []cua.ActionKind{cua.ActionToggleElement, cua.ActionSetRangeValue}
		}
		lease, err := client.OpenSession(ctx, cua.OpenSessionInput{Manifest: manifest}, timeout)
		if err != nil {
			t.Fatal(err)
		}
		var s *live.Session
		t.Cleanup(func() {
			var err error
			if s != nil {
				err = s.Stop(context.Background())
			} else {
				err = client.CloseSession(context.Background(), lease.SessionID, timeout)
			}
			if err != nil {
				t.Error(err)
			}
		})
		windows, err := client.ListWindows(ctx, lease.SessionID, nil, timeout)
		if err != nil {
			t.Fatal(err)
		}
		const title = "Nexus CUA Native Fixture · Generation 1"
		win, err := cua.SelectWindow(windows, title)
		if err != nil || win.Title != title {
			t.Fatal("fresh fixture window required", err)
		}
		s, err = live.Bind(client, live.Binding{SessionID: lease.SessionID, WindowRef: win.WindowRef, ObserveAfter: caps.ObserveAfter})
		if err != nil {
			t.Fatal(err)
		}
		return s, lease.SessionID
	}
	begin := func(s *live.Session) *live.Turn {
		t.Helper()
		turn, err := s.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	prepare := func(turn *live.Turn, g live.Goal) *live.Preview {
		t.Helper()
		p, err := turn.Prepare(g)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	apply := func(p *live.Preview, dispatch bool) {
		t.Helper()
		r, err := p.Apply()
		if err != nil || r.Dispatched != dispatch || !r.Matched {
			t.Fatalf("expected dispatch=%t and verified state, got dispatch=%t matched=%t err=%v", dispatch, r.Dispatched, r.Matched, err)
		}
	}
	check := live.Target{Role: "checkbox", Name: "Enable Feature"}
	level := live.Target{Role: "slider", Name: "Fixture Range"}
	on := live.Checked(check, true)
	guide, _ := open(false)
	current := begin(guide)
	start := time.Now()
	marker, err := current.Guide(check)
	point := time.Since(start)
	if err != nil {
		t.Fatal("guide", err)
	}
	if p := prepare(current, on); p.Satisfied() {
		t.Fatal("fixture must start unchecked")
	}
	if err := guide.Stop(ctx); err != nil {
		t.Fatal(err)
	}

	session, sid := open(true)
	turn := begin(session)
	p := prepare(turn, on)
	if p.Marker() != marker {
		t.Fatal("target moved")
	}
	start = time.Now()
	apply(p, true)
	applied := time.Since(start)
	apply(prepare(turn, on), false)
	old := prepare(turn, live.Range(level, 80))
	start = time.Now()
	newTurn := begin(session)
	replaced := time.Since(start)
	if _, err := old.Apply(); !errors.Is(err, live.ErrSuperseded) {
		t.Fatal("old plan admitted", err)
	}
	apply(prepare(newTurn, live.Range(level, 30)), true)
	apply(prepare(newTurn, live.Range(level, 50)), true)
	apply(prepare(newTurn, live.Checked(check, false)), true)
	stale := prepare(newTurn, on)
	start = time.Now()
	if err := session.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	revoked := time.Since(start)
	if _, err := stale.Apply(); !errors.Is(err, live.ErrStopped) {
		t.Fatal("stop missed pending step", err)
	}
	_, err = client.ListWindows(ctx, sid, nil, timeout)
	var ce *cua.CUAError
	if !errors.As(err, &ce) || ce.Code != cua.ErrorSessionUnavailable {
		t.Fatal("expected confirmed grant revocation", err)
	}
	t.Logf("native_us guide=%d toggle_and_verify=%d replace_local=%d close=%d", point.Microseconds(), applied.Microseconds(), replaced.Microseconds(), revoked.Microseconds())
}
