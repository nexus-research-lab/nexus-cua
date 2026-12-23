package operate

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

// desk is a fake runtime with one 400x200 picture over a 200x100 point display.
type desk struct {
	shade    map[image.Point]uint8
	elements []cua.AccessibilityElement
	apps     []cua.DiscoveredApplication
	actions  []cua.Action
	fail     func(call int) error
	after    func(call int)
	calls    int
	opened   int
	closed   int
	looks    int
	launched bool
	clip     string
	noText   bool
}

func (d *desk) picture() []byte {
	m := image.NewRGBA(image.Rect(0, 0, 400, 200))
	draw.Draw(m, m.Bounds(), image.NewUniform(color.Gray{40}), image.Point{}, draw.Src)
	for at, shade := range d.shade {
		draw.Draw(m, image.Rect(at.X-40, at.Y-20, at.X+40, at.Y+20), image.NewUniform(color.Gray{shade}), image.Point{}, draw.Src)
	}
	var b bytes.Buffer
	_ = png.Encode(&b, m)
	return b.Bytes()
}

func (d *desk) GetCapabilities(context.Context, time.Duration) (cua.DriverCapabilities, error) {
	return cua.DriverCapabilities{Actions: []cua.ActionKind{cua.ActionClickPoint, cua.ActionTypeText, cua.ActionPressKeys, cua.ActionTerminateApplication}, Clipboard: []cua.ClipboardOperation{cua.ClipboardReadText, cua.ClipboardWriteText}}, nil
}
func (d *desk) DiscoverApplications(context.Context, time.Duration) (cua.DiscoverApplicationsOutput, error) {
	return cua.DiscoverApplicationsOutput{Applications: d.apps}, nil
}
func (d *desk) DiscoverLaunchableApplications(context.Context, time.Duration) (cua.DiscoverLaunchableApplicationsOutput, error) {
	return cua.DiscoverLaunchableApplicationsOutput{Applications: []cua.LaunchableApplication{{LaunchRef: "l", Name: "Paint", ApplicationID: "paint"}, {LaunchRef: "m", Name: "Mail", ApplicationID: "mail"}}}, nil
}
func (d *desk) LaunchApplication(_ context.Context, in cua.LaunchApplicationInput, _ time.Duration) (cua.ApplicationLaunchOutput, *cua.LaunchRequest, error) {
	d.launched = in.LaunchRef == "l" && in.AllowForegroundActivation
	for i := range d.apps {
		d.apps[i].Foreground = false
	}
	d.apps = append(d.apps, cua.DiscoveredApplication{Name: "Paint", ApplicationID: "paint", Foreground: true, DiscoveryRef: "p"})
	return cua.ApplicationLaunchOutput{Application: d.apps[len(d.apps)-1]}, nil, nil
}
func (d *desk) OpenSession(_ context.Context, in cua.OpenSessionInput, _ time.Duration) (cua.OpenSessionOutput, error) {
	for _, kind := range in.Manifest.AllowedActions {
		if kind == cua.ActionTerminateApplication {
			panic("asked for more than steps need")
		}
	}
	d.opened++
	return cua.OpenSessionOutput{SessionID: "s"}, nil
}
func (d *desk) CloseSession(context.Context, cua.SessionID, time.Duration) error {
	d.closed++
	return nil
}
func (d *desk) ListWindows(context.Context, cua.SessionID, *cua.AppRef, time.Duration) ([]cua.WindowSummary, error) {
	return []cua.WindowSummary{{WindowRef: "back", Visible: true, ScreenBounds: cua.ScreenRect{Width: 900, Height: 900}},
		{WindowRef: "w", Title: "doc", Visible: true, Foreground: true, ScreenBounds: cua.ScreenRect{Width: 10, Height: 10}}}, nil
}
func (d *desk) observation() cua.WindowObservation {
	return cua.WindowObservation{ObservationID: "o", WindowRef: "w", Elements: d.elements, Screenshot: &cua.ScreenshotArtifact{Mapping: cua.ScreenshotMapping{
		ScreenBounds: cua.ScreenRect{X: 1000, Y: 0, Width: 200, Height: 100}, PixelSize: cua.PixelSize{Width: 400, Height: 200}}}}
}
func (d *desk) ObserveWindow(_ context.Context, in cua.ObserveWindowInput, _ time.Duration) (cua.WindowObservation, error) {
	if in.WindowRef != "w" || in.IncludeScreenshot {
		panic("a guard needs the front window and no picture")
	}
	return cua.WindowObservation{ObservationID: "g", WindowRef: "w"}, nil
}
func (d *desk) ObserveApplicationScene(_ context.Context, in cua.ObserveWindowInput, _ time.Duration) (cua.WindowObservation, error) {
	if in.WindowRef != "w" {
		panic("wrong window")
	}
	d.looks++
	return d.observation(), nil
}
func (d *desk) PerformAction(_ context.Context, in cua.PerformActionInput, _ time.Duration) (cua.ActionOutput, *cua.ActionRequest, error) {
	d.calls++
	if d.fail != nil {
		if err := d.fail(d.calls); err != nil {
			return cua.ActionOutput{}, nil, err
		}
	}
	d.actions = append(d.actions, in.Action)
	if d.after != nil {
		d.after(d.calls)
	}
	value := d.observation()
	return cua.ActionOutput{Observation: &value}, nil, nil
}

func (d *desk) ReadClipboard(context.Context, cua.SessionID, time.Duration) (cua.ClipboardSnapshot, error) {
	if d.noText {
		return cua.ClipboardSnapshot{ClipboardRef: "c"}, nil
	}
	text := cua.NewSensitiveText(d.clip)
	return cua.ClipboardSnapshot{ClipboardRef: "c", Text: &text}, nil
}
func (d *desk) WriteClipboard(_ context.Context, in cua.ClipboardWriteInput, _ time.Duration) (cua.ClipboardWriteOutput, *cua.ClipboardRequest, error) {
	d.clip = in.Text.Expose()
	return cua.ClipboardWriteOutput{ClipboardRef: "d"}, nil, nil
}

func newDesk() *desk {
	return &desk{shade: map[image.Point]uint8{{100, 100}: 200, {300, 100}: 200},
		apps: []cua.DiscoveredApplication{{Name: "Notes", ApplicationID: "notes", Foreground: true, DiscoveryRef: "n"}}}
}

func begin(t *testing.T, d *desk, options Options) *Operator {
	t.Helper()
	if options.Authorize == nil {
		options.Authorize = func(context.Context, App) error { return nil }
	}
	options.ReadImage = func(cua.ScreenshotArtifact) ([]byte, error) { return d.picture(), nil }
	o, err := New(d, options)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := o.Look(context.Background())
	if err != nil || frame.Problem != "" || frame.Width != 400 || frame.Window != "doc" || len(frame.Image) == 0 {
		t.Fatalf("look: %+v %v", frame, err)
	}
	return o
}

func at(do string, x, y float64) Step { return Step{Do: do, X: &x, Y: &y} }

func do(t *testing.T, o *Operator, steps ...Step) Report {
	t.Helper()
	report, err := o.Do(context.Background(), steps)
	if err != nil {
		t.Fatal(err)
	}
	if report.Frame == nil {
		t.Fatal("a batch must return the new screen")
	}
	return report
}

func public(c cua.ErrorCode, status cua.MutationStatus) error {
	return &cua.CUAError{Code: c, MutationStatus: status}
}

func TestBatchRunsWithoutLookingAgain(t *testing.T) {
	d := newDesk()
	o := begin(t, d, Options{})
	d.looks = 0
	report := do(t, o, at("click", 100, 100), Step{Do: "type", Text: "hi"}, Step{Do: "key", Text: "down down cmd+s"})
	if report.Outcome != Done || report.Completed != 3 || len(d.actions) != 5 {
		t.Fatalf("%+v %v", report, d.actions)
	}
	if d.looks != 1 { // only the frame returned at the end
		t.Fatalf("looked %d times", d.looks)
	}
	click := d.actions[0].(cua.ClickPoint)
	if click.Point.X < 250 || click.Point.X > 252 || click.Point.Y < 501 || click.Point.Y > 503 {
		t.Fatalf("pixel 100,100 became %+v", click.Point)
	}
	if keys := d.actions[4].(cua.PressKeys).Keys; strings.Join(keys, " ") != "cmd s" {
		t.Fatal(keys)
	}
}

func TestStopsWhenTargetChanged(t *testing.T) {
	d := newDesk()
	d.after = func(int) { d.shade[image.Pt(300, 100)] = 0 }
	o := begin(t, d, Options{})
	report := do(t, o, at("click", 100, 100), at("click", 300, 100))
	if report.Outcome != Changed || report.Completed != 1 || len(d.actions) != 1 {
		t.Fatalf("%+v", report)
	}
	// The same control in a new state is still the planned one.
	d = newDesk()
	d.elements = []cua.AccessibilityElement{{Role: "button", Name: "Next", Enabled: true, ScreenBounds: &cua.ScreenRect{X: 1130, Y: 40, Width: 40, Height: 20}}}
	d.after = func(int) { d.shade[image.Pt(300, 100)] = 0 }
	o = begin(t, d, Options{})
	if report = do(t, o, at("click", 100, 100), at("click", 300, 100)); report.Outcome != Done {
		t.Fatalf("%+v", report)
	}
}

func TestUserActivity(t *testing.T) {
	busy := public(cua.ErrorBusy, cua.MutationNotDispatched)
	d := newDesk()
	d.fail = func(call int) error {
		if call == 1 {
			return busy
		}
		return nil
	}
	waited := false
	o := begin(t, d, Options{Present: func(_ context.Context, e Event) { waited = waited || e.Waiting }})
	if report := do(t, o, at("click", 100, 100)); report.Outcome != Done || !waited {
		t.Fatalf("an untouched screen should continue: %+v", report)
	}
	d = newDesk()
	d.fail = func(call int) error { d.shade[image.Pt(300, 100)] = 0; return busy }
	o = begin(t, d, Options{})
	if report := do(t, o, Step{Do: "type", Text: "x"}); report.Outcome != Yielded || len(d.actions) != 0 {
		t.Fatalf("a touched screen must be decided again: %+v", report)
	}
	d = newDesk()
	d.fail = func(int) error { return busy }
	o = begin(t, d, Options{Patience: time.Millisecond})
	if report := do(t, o, Step{Do: "type", Text: "x"}); report.Outcome != StillActive {
		t.Fatalf("waiting must end: %+v", report)
	}
}

func TestTakeoverNeedsHostAndNeverRepeats(t *testing.T) {
	for _, status := range []cua.MutationStatus{cua.MutationNotDispatched, cua.MutationIndeterminate} {
		for _, allow := range []bool{true, false} {
			d := newDesk()
			d.fail = func(int) error { return public(cua.ErrorUserActive, status) }
			options, asked := Options{}, 0
			if allow {
				options.Resume = func(context.Context, App) error { asked++; return nil }
			}
			o := begin(t, d, options)
			report := do(t, o, at("click", 100, 100), Step{Do: "type", Text: "x"})
			if report.Outcome != Yielded || report.Completed != 0 || d.calls != 1 {
				t.Fatalf("%v %v: %+v calls=%d", status, allow, report, d.calls)
			}
			if allow && asked != 1 {
				t.Fatal("the host decides about a new grant")
			}
		}
	}
	d := newDesk()
	d.fail = func(int) error { return errors.New("pipe broke") }
	o := begin(t, d, Options{})
	if report := do(t, o, at("click", 100, 100)); report.Outcome != Uncertain || d.calls != 1 {
		t.Fatalf("%+v calls=%d", report, d.calls)
	}
}

func TestConfirmation(t *testing.T) {
	d := newDesk()
	d.elements = []cua.AccessibilityElement{{Role: "button", Name: "发送", Enabled: true, ScreenBounds: &cua.ScreenRect{X: 1130, Y: 40, Width: 40, Height: 20}}}
	asked, answer := 0, errors.New("no")
	o := begin(t, d, Options{Confirm: func(_ context.Context, _ App, _ Step, name string) error { asked++; return answer }})
	if report := do(t, o, at("click", 300, 100)); report.Outcome != Declined || len(d.actions) != 0 {
		t.Fatalf("%+v", report)
	}
	if report := do(t, o, Step{Do: "key", Text: "enter", Risk: "send"}); report.Outcome != Declined || asked != 2 {
		t.Fatalf("%+v", report)
	}
	answer = nil
	if report := do(t, o, at("click", 300, 100), at("click", 100, 100)); report.Outcome != Done || asked != 3 {
		t.Fatalf("%+v asked=%d", report, asked)
	}
	o = begin(t, d, Options{})
	if report := do(t, o, at("click", 300, 100)); report.Outcome != Declined {
		t.Fatalf("without a way to ask it must refuse: %+v", report)
	}
}

func TestRedirectAndClose(t *testing.T) {
	d := newDesk()
	redirected := false
	d.after = func(int) { redirected = true }
	o := begin(t, d, Options{Redirected: func() bool { return redirected }})
	if report := do(t, o, at("click", 100, 100), at("click", 300, 100)); report.Outcome != Redirected || report.Completed != 1 {
		t.Fatalf("%+v", report)
	}
	if err := o.Close(context.Background()); err != nil || d.closed != 1 {
		t.Fatal(err, d.closed)
	}
	if frame, _ := o.Look(context.Background()); frame != nil && frame.Problem == "" {
		t.Fatal("a closed operator must not look")
	}
	if d.opened != d.closed {
		t.Fatalf("leaked a session: opened %d closed %d", d.opened, d.closed)
	}
}

func TestOpenSwitchesAppAndRejectsBadBatches(t *testing.T) {
	d := newDesk()
	var admitted []string
	o := begin(t, d, Options{Authorize: func(_ context.Context, a App) error { admitted = append(admitted, a.Name); return nil }})
	report := do(t, o, Step{Do: "open", Text: "paint"}, Step{Do: "key", Text: "cmd+n"})
	if report.Outcome != Done || !d.launched || report.Frame.App != "Paint" || strings.Join(admitted, ",") != "Notes,Paint" {
		t.Fatalf("%+v %v", report, admitted)
	}
	// Coordinates never carry over to another app within one batch.
	report = do(t, o, Step{Do: "open", Text: "paint"}, at("click", 100, 100))
	if report.Outcome != Changed || report.Completed != 1 {
		t.Fatalf("%+v", report)
	}
	if report = do(t, o, Step{Do: "open", Text: "nothing"}); report.Outcome != Failed {
		t.Fatalf("%+v", report)
	}
	before := len(d.actions)
	for _, bad := range []Step{at("click", 400, 10), {Do: "click"}, {Do: "key"}, {Do: "quit"}, {Do: "type"}} {
		if _, err := o.Do(context.Background(), []Step{{Do: "key", Text: "a"}, bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if len(d.actions) != before {
		t.Fatal("a rejected batch must not start")
	}
}

func TestLabelsAndChords(t *testing.T) {
	for name, want := range map[string]bool{"Send": true, "发送消息": true, "Delete File…": true, "Payload": false, "Sender": false, "New File": false, "": false} {
		if riskyName(name) != want {
			t.Errorf("%q", name)
		}
	}
	got, err := chords("cmd++ ctrl+shift+p enter")
	if err != nil || len(got) != 3 || strings.Join(got[0], " ") != "cmd +" || len(got[1]) != 3 {
		t.Fatal(got, err)
	}
}

func TestMultilineTextIsPastedAndClipboardReturned(t *testing.T) {
	d := newDesk()
	d.clip = "mine"
	pasted := ""
	d.after = func(int) { pasted = d.clip }
	o := begin(t, d, Options{})
	do(t, o, Step{Do: "type", Text: "<p>\n</p>"})
	if keys, ok := d.actions[0].(cua.PressKeys); !ok || keys.Keys[1] != "v" || pasted != "<p>\n</p>" || d.clip != "mine" {
		t.Fatalf("%v pasted=%q clipboard=%q", d.actions, pasted, d.clip)
	}
	d.noText = true // a copied picture cannot be restored, so it is left alone
	do(t, o, Step{Do: "type", Text: "a\nb"})
	if _, ok := d.actions[1].(cua.TypeText); !ok || d.clip != "mine" {
		t.Fatalf("%v", d.actions[1])
	}
}

func TestPointDoesNotTouch(t *testing.T) {
	d := newDesk()
	var area cua.ScreenRect
	o := begin(t, d, Options{Mark: func(_ context.Context, r cua.ScreenRect, _ string) error { area = r; return nil }})
	step := at("point", 100, 100)
	x, y := 140.0, 120.0
	step.ToX, step.ToY = &x, &y
	if report := do(t, o, step); report.Outcome != Done || len(d.actions) != 0 || area.X != 1050.25 || area.Width != 20 {
		t.Fatalf("%+v %+v", report, area)
	}
}

func TestOpenBringsRunningAppForward(t *testing.T) {
	d := newDesk()
	// Mail is running behind Notes and is also listed as installed.
	d.apps = append(d.apps, cua.DiscoveredApplication{Name: "Mail", ApplicationID: "mail", DiscoveryRef: "m"},
		cua.DiscoveredApplication{Name: "Host", ApplicationID: "host", DiscoveryRef: "h"})
	d.fail = func(call int) error {
		if call == 1 {
			return public(cua.ErrorBusy, cua.MutationNotDispatched)
		}
		return nil
	}
	waited := false
	o := begin(t, d, Options{Skip: func(a App) bool { return a.ApplicationID == "host" }, Present: func(_ context.Context, e Event) { waited = waited || e.Waiting }})
	d.after = func(int) { d.apps[0].Foreground, d.apps[1].Foreground = false, true }
	report := do(t, o, Step{Do: "open", Text: "mail"})
	if report.Outcome != Done || d.launched || report.Frame.App != "Mail" || !waited || len(d.actions) != 1 {
		t.Fatalf("%+v launched=%v %v", report, d.launched, d.actions)
	}
	if _, ok := d.actions[0].(cua.FocusWindow); !ok {
		t.Fatalf("%T", d.actions[0])
	}
	if report = do(t, o, Step{Do: "open", Text: "host"}); report.Outcome != Failed {
		t.Fatalf("the host's own app must stay out of reach: %+v", report)
	}
}
