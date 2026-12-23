package operate

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

func init() { calmInterval, reactionInterval = time.Millisecond, time.Millisecond }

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
	pastes   bool
	late     func()
	bounds   cua.ScreenRect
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
	clipboard := []cua.ClipboardOperation{cua.ClipboardReadText, cua.ClipboardWriteText}
	if d.pastes {
		clipboard = append(clipboard, cua.ClipboardPasteText)
	}
	return cua.DriverCapabilities{Actions: []cua.ActionKind{cua.ActionClickPoint, cua.ActionTypeText, cua.ActionPressKeys, cua.ActionTerminateApplication}, Clipboard: clipboard}, nil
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
		{WindowRef: "w", Title: "doc", Visible: true, Foreground: true, ScreenBounds: d.bounds}}, nil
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
	if d.late != nil {
		d.late()
	}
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
	return &desk{bounds: cua.ScreenRect{X: 1000, Width: 200, Height: 100}, shade: map[image.Point]uint8{{100, 100}: 200, {300, 100}: 200},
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
	o.clicks.accepts = true
	d.looks = 0
	between := 0
	d.after = func(int) { between = d.looks }
	report := do(t, o, at("click", 100, 100), Step{Do: "type", Text: "hi"}, Step{Do: "key", Text: "down down cmd+s"})
	if report.Outcome != Done || report.Completed != 3 || len(d.actions) != 5 {
		t.Fatalf("%+v %v", report, d.actions)
	}
	if between != 0 { // looks belong after the last step
		t.Fatalf("looked %d times between steps", between)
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
	o.clicks.accepts = true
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
	report := do(t, o, Step{Do: "open", Text: "paint"}, Step{Do: "key", Text: "cmd+n"}, Step{Do: "type", Text: "python"}, Step{Do: "key", Text: "enter"})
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
	// A double tap is one chord. Repeated ordinary keys stay separate.
	got, err = chords("shift shift down down shift")
	if err != nil || len(got) != 4 || strings.Join(got[0], " ") != "shift shift" || len(got[3]) != 1 {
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

func TestTextIsPastedByTheRuntimeWhateverWasCopied(t *testing.T) {
	d := newDesk()
	d.pastes, d.noText = true, true
	o := begin(t, d, Options{})
	do(t, o, Step{Do: "type", Text: "a\nb"}, Step{Do: "type", Text: "one line that is long enough"}, Step{Do: "type", Text: "python"})
	for i, paste := range []bool{true, true, false} {
		if typed, ok := d.actions[i].(cua.TypeText); !ok || typed.Paste != paste {
			t.Fatalf("%d %+v", i, d.actions[i])
		}
	}
	// Content that cannot be preserved is not replaced. The text still arrives.
	d.fail = func(call int) error {
		if call == 4 {
			return public(cua.ErrorUnsupported, cua.MutationNotDispatched)
		}
		return nil
	}
	report := do(t, o, Step{Do: "type", Text: "c\nd"})
	if typed, ok := d.actions[len(d.actions)-1].(cua.TypeText); report.Outcome != Done || !ok || typed.Paste || d.clip != "" {
		t.Fatalf("%+v %+v", report, d.actions)
	}
}

func TestPictureIsCroppedToTheApp(t *testing.T) {
	d := newDesk()
	// The window covers image pixels 40..360 x 40..160. Its menu ends at 380,180.
	d.bounds = cua.ScreenRect{X: 1020, Y: 20, Width: 160, Height: 60}
	d.shade = map[image.Point]uint8{{200, 100}: 200, {340, 160}: 220}
	d.elements = []cua.AccessibilityElement{{Role: "button", Name: "Run", Enabled: true, ScreenBounds: &cua.ScreenRect{X: 1095, Y: 45, Width: 10, Height: 10}}}
	o, err := New(d, Options{Authorize: func(context.Context, App) error { return nil },
		ReadImage: func(cua.ScreenshotArtifact) ([]byte, error) { return d.picture(), nil }})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := o.Look(context.Background())
	if err != nil || frame.Width >= 370 || frame.Width < 340 || frame.Height >= 170 || len(frame.Controls) != 1 {
		t.Fatalf("%+v %v", frame, err)
	}
	// Coordinates read from the smaller picture reach the same place on screen.
	run := frame.Controls[0]
	do(t, o, at("click", float64(run.X), float64(run.Y)))
	click := d.actions[0].(cua.ClickPoint)
	if math.Abs(click.Point.X-500) > 3 || math.Abs(click.Point.Y-500) > 6 {
		t.Fatalf("%+v from %+v", click.Point, run)
	}
}

func TestResultWaitsForAMenuThatOpensLate(t *testing.T) {
	d := newDesk()
	o := begin(t, d, Options{})
	d.after = func(int) {
		seen := d.looks
		d.late = func() {
			if d.looks == seen+2 {
				d.shade[image.Pt(200, 100)] = 255
			}
		}
	}
	report := do(t, o, Step{Do: "key", Text: "enter"})
	shown, err := decode(report.Frame.Image)
	if err != nil || luma(shown, 200, 100) < 200 {
		t.Fatal("the picture was taken before the menu opened")
	}
}

// routes lists how each click reached the app: d directly, p with the pointer.
func (d *desk) routes() string {
	var b strings.Builder
	for _, action := range d.actions {
		if click, ok := action.(cua.ClickPoint); ok {
			b.WriteByte(map[cua.DeliveryPreference]byte{cua.DeliveryPreferenceBackground: 'd', cua.DeliveryPreferenceForeground: 'p'}[click.Delivery])
		}
	}
	return b.String()
}

func (d *desk) direct() bool {
	click, ok := d.actions[len(d.actions)-1].(cua.ClickPoint)
	return ok && click.Delivery == cua.DeliveryPreferenceBackground
}

func TestClicksLeaveThePointerAloneWhenTheAppReacts(t *testing.T) {
	d := newDesk()
	o := begin(t, d, Options{})
	d.after = func(int) { d.shade[image.Pt(100, 100)] ^= 40 }
	report := do(t, o, at("click", 100, 100), at("double_click", 100, 100), at("right_click", 100, 100))
	if d.routes() != "ddd" || report.Completed != 3 || report.Borrowed != 0 {
		t.Fatalf("%s %+v", d.routes(), report)
	}
}

func TestClickBorrowsThePointerWhenTheAppIgnoresDirectOnes(t *testing.T) {
	d := newDesk()
	o := begin(t, d, Options{})
	d.after = func(int) {
		if !d.direct() {
			d.shade[image.Pt(100, 100)] ^= 40
		}
	}
	report := do(t, o, at("click", 100, 100), at("click", 100, 100))
	if d.routes() != "dpp" || report.Completed != 2 || report.Borrowed != 2 {
		t.Fatalf("%s %+v", d.routes(), report)
	}
}

func TestClickThatMayHaveWorkedIsNotRepeated(t *testing.T) {
	// Something changed elsewhere: only a second request uses the pointer.
	d := newDesk()
	o := begin(t, d, Options{})
	d.after = func(int) { d.shade[image.Pt(300, 100)] ^= 40 }
	if do(t, o, at("click", 60, 60)); d.routes() != "d" {
		t.Fatal(d.routes())
	}
	if do(t, o, at("click", 62, 60)); d.routes() != "dp" {
		t.Fatal(d.routes())
	}

	// An app known to react is not clicked twice either.
	d = newDesk()
	o = begin(t, d, Options{})
	d.after = func(call int) {
		if call == 1 {
			d.shade[image.Pt(100, 100)] ^= 40
		}
	}
	if do(t, o, at("click", 100, 100), at("click", 300, 60)); d.routes() != "dd" {
		t.Fatal(d.routes())
	}
}

func TestRiskyClickIsNeverRepeatedAutomatically(t *testing.T) {
	d := newDesk()
	o := begin(t, d, Options{Confirm: func(context.Context, App, Step, string) error { return nil }})
	step := at("click", 100, 100)
	step.Risk = "sends the message"
	if report := do(t, o, step); report.Outcome != Uncertain || d.routes() != "d" {
		t.Fatalf("%s %+v", d.routes(), report)
	}
	if report := do(t, o, step); report.Outcome != Done || d.routes() != "dp" {
		t.Fatalf("%s %+v", d.routes(), report)
	}
}

func TestClickTheDriverRefusesBorrowsThePointerOnlyThatTime(t *testing.T) {
	d := newDesk()
	o := begin(t, d, Options{})
	d.fail = func(call int) error {
		if call == 1 {
			return public(cua.ErrorUnsupported, cua.MutationNotDispatched)
		}
		return nil
	}
	d.after = func(int) { d.shade[image.Pt(300, 100)] ^= 40 }
	if report := do(t, o, at("click", 100, 100), at("click", 300, 100)); report.Outcome != Done || report.Borrowed != 1 || d.routes() != "pd" {
		t.Fatalf("%s %+v", d.routes(), report)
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
	// Keyboard work needs no picture and goes on in the same batch.
	report = do(t, o, Step{Do: "open", Text: "mail"}, Step{Do: "key", Text: "cmd+n"}, Step{Do: "type", Text: "python"})
	if report.Outcome != Done || report.Completed != 3 || len(d.actions) != 4 {
		t.Fatalf("%+v %v", report, d.actions)
	}
	if report = do(t, o, Step{Do: "open", Text: "host"}); report.Outcome != Failed {
		t.Fatalf("the host's own app must stay out of reach: %+v", report)
	}
}
