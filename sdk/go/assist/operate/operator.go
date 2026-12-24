package operate

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

const (
	callTimeout     = 30 * time.Second
	cleanupTimeout  = 3 * time.Second
	defaultPatience = 90 * time.Second
	defaultTTL      = 10 * time.Minute
	maxRefresh      = 4
	stillInterval   = 700 * time.Millisecond
	// settle covers the system's own window animation after a switch.
	settle = 400 * time.Millisecond
	// Menus and dialogs often appear a moment after the step that opens them.
	calmLimit = 2 * time.Second
)

var calmInterval = 250 * time.Millisecond

// Client is the runtime surface the operator uses.
type Client interface {
	GetCapabilities(context.Context, time.Duration) (cua.DriverCapabilities, error)
	DiscoverApplications(context.Context, time.Duration) (cua.DiscoverApplicationsOutput, error)
	DiscoverLaunchableApplications(context.Context, time.Duration) (cua.DiscoverLaunchableApplicationsOutput, error)
	LaunchApplication(context.Context, cua.LaunchApplicationInput, time.Duration) (cua.ApplicationLaunchOutput, *cua.LaunchRequest, error)
	OpenSession(context.Context, cua.OpenSessionInput, time.Duration) (cua.OpenSessionOutput, error)
	CloseSession(context.Context, cua.SessionID, time.Duration) error
	ListWindows(context.Context, cua.SessionID, *cua.AppRef, time.Duration) ([]cua.WindowSummary, error)
	ObserveWindow(context.Context, cua.ObserveWindowInput, time.Duration) (cua.WindowObservation, error)
	ObserveApplicationScene(context.Context, cua.ObserveWindowInput, time.Duration) (cua.WindowObservation, error)
	PerformAction(context.Context, cua.PerformActionInput, time.Duration) (cua.ActionOutput, *cua.ActionRequest, error)
	ReadClipboard(context.Context, cua.SessionID, time.Duration) (cua.ClipboardSnapshot, error)
	WriteClipboard(context.Context, cua.ClipboardWriteInput, time.Duration) (cua.ClipboardWriteOutput, *cua.ClipboardRequest, error)
}

var _ Client = (*cua.Client)(nil)

// App identifies an application to the host's consent callbacks.
type App struct {
	Name, ApplicationID string
	Provenance          cua.ApplicationProvenance
}

// Event lets the host show what is about to happen. X and Y are desktop
// points and are valid when Located is true. Typed text is never included.
type Event struct {
	Do      string
	X, Y    float64
	Located bool
	// Control is the accessible name under the point, when known.
	Control string
	// Waiting means the user is using the computer and the operator yields.
	Waiting bool
}

// Options connects the operator to its host. Authorize is required.
type Options struct {
	// Authorize admits looking at and operating one application.
	Authorize func(context.Context, App) error
	// Resume decides whether work may continue in a new grant after the user
	// interrupted an action. Nil ends the batch instead.
	Resume func(context.Context, App) error
	// Confirm is called before a step that sends, pays or deletes. Nil refuses.
	Confirm func(context.Context, App, Step, string) error
	// Skip hides applications such as the host's own window.
	Skip func(App) bool
	// Redirected reports a newer instruction. It is read between actions.
	Redirected func() bool
	// Present draws feedback and may block briefly so it lands first.
	Present func(context.Context, Event)
	// Mark points something out to the user without touching it.
	Mark func(ctx context.Context, area cua.ScreenRect, text string) error
	// ReadImage verifies and reads a screenshot artifact.
	ReadImage func(cua.ScreenshotArtifact) ([]byte, error)
	// Patience bounds one wait for the user. TTL bounds one session.
	Patience, TTL time.Duration
}

// Outcome says why a batch ended.
type Outcome string

const (
	Done        Outcome = "done"
	Changed     Outcome = "screen_changed"
	Yielded     Outcome = "user_took_over"
	StillActive Outcome = "user_still_active"
	Redirected  Outcome = "new_instruction"
	Declined    Outcome = "declined"
	Uncertain   Outcome = "uncertain"
	Failed      Outcome = "failed"
)

// Report describes one batch. Completed counts steps that were dispatched.
type Report struct {
	Outcome   Outcome
	Completed int
	Detail    string
	Frame     *Frame
	// Borrowed counts actions that had to use the user's own pointer.
	Borrowed int
}

type stop struct {
	outcome Outcome
	detail  string
}

func (s *stop) Error() string { return s.detail }

// Operator owns at most one application session. Methods are serialized.
type Operator struct {
	client  Client
	options Options

	mu      sync.Mutex
	caps    *cua.DriverCapabilities
	app     *App
	window  *cua.WindowSummary
	latest  *view
	planned *view
	yielded bool
	clicks  clicks
	// borrowed counts actions of this batch that used the user's pointer.
	borrowed int

	// life guards what Close must reach while a batch is running.
	life    sync.Mutex
	session cua.SessionID
	closed  bool
}

func New(client Client, options Options) (*Operator, error) {
	if client == nil || options.Authorize == nil {
		return nil, errors.New("operate: a client and Authorize are required")
	}
	if options.Patience <= 0 {
		options.Patience = defaultPatience
	}
	if options.TTL <= 0 {
		options.TTL = defaultTTL
	}
	if options.ReadImage == nil {
		options.ReadImage = func(a cua.ScreenshotArtifact) ([]byte, error) { return os.ReadFile(a.Path) }
	}
	return &Operator{client: client, options: options}, nil
}

// Close revokes the session at once, including during a running batch.
func (o *Operator) Close(ctx context.Context) error {
	o.life.Lock()
	o.closed = true
	session := o.session
	o.session = ""
	o.life.Unlock()
	if session == "" {
		return nil
	}
	return ignoreGone(o.client.CloseSession(ctx, session, callTimeout))
}

func ignoreGone(err error) error {
	if code(err) == cua.ErrorSessionUnavailable {
		return nil
	}
	return err
}

func (o *Operator) current() cua.SessionID {
	o.life.Lock()
	defer o.life.Unlock()
	return o.session
}

func (o *Operator) release() {
	o.life.Lock()
	session := o.session
	o.session = ""
	o.life.Unlock()
	o.latest, o.window = nil, nil
	if session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	_ = o.client.CloseSession(ctx, session, cleanupTimeout)
}

// Look returns the application the user has in front.
func (o *Operator) Look(ctx context.Context) (*Frame, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.look(ctx, true)
}

// Do runs steps planned from the last returned frame. Surprises are part of
// the report; an error means the operator itself cannot continue.
func (o *Operator) Do(ctx context.Context, steps []Step) (Report, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(steps) == 0 || len(steps) > maxSteps {
		return Report{}, fmt.Errorf("operate: send 1 to %d steps", maxSteps)
	}
	width, height := 0, 0
	if o.planned != nil {
		width, height = o.planned.shown.Dx(), o.planned.shown.Dy()
	}
	// Reject the whole batch before anything happens.
	for i, step := range steps {
		if err := step.validate(width, height); err != nil {
			return Report{}, fmt.Errorf("operate: step %d: %w", i+1, err)
		}
	}
	o.yielded, o.borrowed = false, 0
	report := Report{Outcome: Done}
	for _, step := range steps {
		err := o.redirected(ctx)
		if err == nil {
			err = o.step(ctx, step)
		}
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if err == nil {
			report.Completed++
			continue
		}
		var ended *stop
		if errors.As(err, &ended) {
			report.Outcome, report.Detail = ended.outcome, ended.detail
		} else {
			report.Outcome, report.Detail = Failed, err.Error()
		}
		break
	}
	report.Borrowed = o.borrowed
	if report.Completed > 0 && !o.yielded {
		o.calm(ctx)
	}
	// Follow a switch the steps caused, never one the user made.
	frame, err := o.look(ctx, !o.yielded)
	report.Frame = frame
	return report, err
}

// calm waits until the picture has stopped changing, so the planner needs no
// waits of its own. An animation or a video only costs calmLimit.
func (o *Operator) calm(ctx context.Context) {
	deadline := time.Now().Add(calmLimit)
	last := o.latest
	for still := 0; still < 2 && time.Now().Before(deadline); {
		if sleep(ctx, calmInterval) != nil || o.redirected(ctx) != nil || o.observe(ctx, cua.AccessibilityDisabled) != nil {
			return
		}
		if sameScene(last, o.latest) {
			still++
		} else {
			still = 0
		}
		last = o.latest
	}
}

func (o *Operator) redirected(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.options.Redirected != nil && o.options.Redirected() {
		return &stop{Redirected, "the user gave a new instruction"}
	}
	return nil
}

func (o *Operator) present(ctx context.Context, event Event) {
	if o.options.Present != nil {
		o.options.Present(ctx, event)
	}
}

func (o *Operator) step(ctx context.Context, step Step) error {
	switch step.Do {
	case "wait":
		timer := time.NewTimer(step.pause())
		defer timer.Stop()
		o.latest = nil
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	case "open":
		return o.open(ctx, step.Text)
	}
	if o.app == nil {
		return &stop{Failed, "no app is open to work in; use open first"}
	}
	if err := o.ready(ctx); err != nil {
		return err
	}
	var x, y, toX, toY float64
	event := Event{Do: step.Do}
	if step.pointed() {
		if o.planned == nil {
			return &stop{Changed, "the app was only just opened, so these coordinates were a guess; this is its first picture. Keys and typing do not need one and can follow open directly"}
		}
		x, y = o.planned.screen(*step.X, *step.Y)
		if step.Do == "drag" {
			toX, toY = o.planned.screen(*step.ToX, *step.ToY)
		}
		event.X, event.Y, event.Located = x, y, true
		if hit := o.planned.at(x, y); hit != nil {
			event.Control = clip(hit.Name, 40)
		}
		if err := o.unchanged(ctx, x, y); err != nil {
			return err
		}
	}
	if step.Do == "point" {
		return o.point(ctx, step, x, y)
	}
	left := step.Do == "click" || step.Do == "double_click"
	risky := step.Risk != "" || left && riskyName(event.Control)
	if risky {
		if o.options.Confirm == nil {
			return &stop{Declined, "this step needs a confirmation the host cannot ask for"}
		}
		if err := o.options.Confirm(ctx, *o.app, step, event.Control); err != nil {
			return &stop{Declined, "the user did not approve this step"}
		}
	}
	o.present(ctx, event)
	if left || step.Do == "right_click" {
		return o.click(ctx, step, x, y, risky)
	}
	if step.pasted() && o.lends(cua.ClipboardPasteText) {
		step.paste = true
		_, err := o.dispatch(ctx, step, 0, x, y, toX, toY)
		if err == nil || code(err) != cua.ErrorUnsupported || uncertain(err) {
			return err
		}
		// Only a clipboard that cannot be put back leads here.
		step.paste = false
	} else if step.pasted() {
		restore, err := o.clipboard(ctx, step.Text)
		if err != nil {
			return err
		}
		if restore != nil {
			defer restore()
			step = Step{Do: "key", Text: "mod+v"}
		}
	}
	count := 1
	for index := 0; index < count; index++ {
		size, err := o.dispatch(ctx, step, index, x, y, toX, toY)
		if err != nil {
			return err
		}
		count = size
	}
	return nil
}

func (o *Operator) point(ctx context.Context, step Step, x, y float64) error {
	if o.options.Mark == nil {
		return &stop{Failed, "marks cannot be shown on this computer"}
	}
	area := cua.ScreenRect{X: x - 16, Y: y - 16, Width: 32, Height: 32}
	if step.ToX != nil {
		toX, toY := o.planned.screen(*step.ToX, *step.ToY)
		area = cua.ScreenRect{X: min(x, toX), Y: min(y, toY), Width: max(math.Abs(toX-x), 8), Height: max(math.Abs(toY-y), 8)}
	} else if hit := o.planned.at(x, y); hit != nil {
		area = *hit.ScreenBounds
	}
	return o.options.Mark(ctx, area, clip(step.Text, 120))
}

// clipboard lends the user's clipboard to one paste and gives it back. It
// returns nil when that is impossible, such as with a copied picture, which
// this protocol cannot restore; the text is then typed.
func (o *Operator) clipboard(ctx context.Context, text string) (func(), error) {
	if !o.pastes() {
		return nil, nil
	}
	session := o.current()
	held, err := o.client.ReadClipboard(ctx, session, callTimeout)
	if err != nil || held.Text == nil {
		return nil, ctx.Err()
	}
	written, _, err := o.client.WriteClipboard(ctx, cua.ClipboardWriteInput{
		SessionID: session, ClipboardRef: held.ClipboardRef, Text: cua.NewSensitiveText(text),
	}, callTimeout)
	if err != nil {
		if uncertain(err) {
			return nil, &stop{Uncertain, "the clipboard may have changed; nothing was pasted"}
		}
		return nil, ctx.Err()
	}
	return func() {
		// The reference fails if anyone copied something in the meantime, so
		// a newer clipboard is never overwritten.
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_, _, _ = o.client.WriteClipboard(clean, cua.ClipboardWriteInput{
			SessionID: session, ClipboardRef: written.ClipboardRef, Text: *held.Text,
		}, cleanupTimeout)
	}, nil
}

func (o *Operator) pastes() bool {
	return o.lends(cua.ClipboardReadText) && o.lends(cua.ClipboardWriteText)
}

func (o *Operator) lends(operation cua.ClipboardOperation) bool {
	return slices.Contains(o.caps.Clipboard, operation)
}

// unchanged checks that the planned place still looks the same. A control that
// only changed appearance, such as a button that became active, still counts.
func (o *Operator) unchanged(ctx context.Context, x, y float64) error {
	if o.planned == o.latest || sameAt(o.planned, o.latest, x, y) {
		return nil
	}
	expected := o.planned.at(x, y)
	if expected != nil {
		if err := o.observe(ctx, cua.AccessibilityInteractive); err != nil {
			return err
		}
		if found := o.latest.at(x, y); found != nil && found.Role == expected.Role &&
			found.Name == expected.Name && *found.ScreenBounds == *expected.ScreenBounds {
			return nil
		}
	}
	return &stop{Changed, "the screen changed at that position"}
}

// dispatch performs one native action. Nothing that may have reached the
// system is ever repeated.
func (o *Operator) dispatch(ctx context.Context, step Step, index int, x, y, toX, toY float64) (int, error) {
	deadline := time.Now().Add(o.options.Patience)
	for refresh := 0; ; {
		if err := o.redirected(ctx); err != nil {
			return 0, err
		}
		if err := o.ready(ctx); err != nil {
			return 0, err
		}
		before := o.latest
		var at, to cua.NormalizedPoint
		if step.pointed() {
			var ok, end bool
			at, ok = before.normalized(x, y)
			to, end = at, true
			if step.Do == "drag" {
				to, end = before.normalized(toX, toY)
			}
			if !ok || !end {
				return 0, &stop{Changed, "the window moved to another display"}
			}
		}
		actions, err := step.actions(at, to)
		if err != nil {
			return 0, err
		}
		output, _, err := o.client.PerformAction(ctx, cua.PerformActionInput{
			SessionID: o.current(), WindowRef: o.window.WindowRef, ObservationID: before.id, Action: actions[index],
			ObserveAfter: &cua.ObserveAfterOptions{IncludeScreenshot: true, Accessibility: cua.AccessibilityDisabled, ApplicationScene: true},
		}, callTimeout)
		o.latest = nil
		if err == nil {
			if step.pointed() && !step.direct {
				o.borrowed++
			}
			if output.Observation != nil {
				// A failed follow-up read only costs a fresh one later.
				_ = o.accept(*output.Observation)
			}
			return len(actions), nil
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if uncertain(err) {
			if code(err) == cua.ErrorUserActive {
				o.release()
				return 0, o.yield(ctx, deadline)
			}
			o.release()
			return 0, &stop{Uncertain, "the last action may or may not have happened; check the screen"}
		}
		switch code(err) {
		case cua.ErrorUserActive:
			// This grant is over. Only the host can allow another.
			o.release()
			return 0, o.yield(ctx, deadline)
		case cua.ErrorBusy, cua.ErrorStaleObservation:
			if code(err) == cua.ErrorBusy {
				o.present(ctx, Event{Waiting: true})
				if time.Now().After(deadline) {
					o.yielded = true
					return 0, &stop{StillActive, "the user kept using the computer"}
				}
				if err := sleep(ctx, 150*time.Millisecond); err != nil {
					return 0, err
				}
			} else if refresh++; refresh > maxRefresh {
				return 0, &stop{Changed, "the screen keeps changing"}
			}
			if err := o.observe(ctx, cua.AccessibilityDisabled); err != nil {
				return 0, err
			}
			// Keep the plan only when the user did not touch anything visible.
			if !sameScene(before, o.latest) {
				if code(err) == cua.ErrorBusy {
					return 0, o.yield(ctx, deadline)
				}
				if !step.pointed() || !sameAt(before, o.latest, x, y) {
					return 0, &stop{Changed, "the screen changed before the step"}
				}
			}
		case cua.ErrorSessionUnavailable, cua.ErrorReferenceNotFound, cua.ErrorTargetUnavailable:
			if refresh++; refresh > 1 {
				if step.pointed() && code(err) == cua.ErrorTargetUnavailable {
					return 0, &stop{Failed, "something floating above the app covers this spot, although the picture does not show it; drag the window down by its title bar to uncover the spot, or use the keyboard"}
				}
				return 0, err
			}
			if code(err) == cua.ErrorSessionUnavailable {
				o.release()
			}
			o.window = nil
			if err := o.ready(ctx); err != nil {
				return 0, err
			}
			if step.pointed() {
				if err := o.unchanged(ctx, x, y); err != nil {
					return 0, err
				}
			}
		default:
			return 0, err
		}
	}
}

// yield waits until the screen is still, then ends the batch so the planner
// decides again from what the user left behind.
func (o *Operator) yield(ctx context.Context, deadline time.Time) error {
	o.yielded = true
	o.present(ctx, Event{Waiting: true})
	if o.current() == "" {
		if o.options.Resume == nil {
			return &stop{Yielded, "the user took over"}
		}
		if err := o.options.Resume(ctx, *o.app); err != nil {
			return &stop{Declined, "the user took over and did not allow continuing"}
		}
		if err := o.start(ctx, *o.app); err != nil {
			return err
		}
	}
	var last *view
	for {
		if err := o.redirected(ctx); err != nil {
			return err
		}
		if err := o.observe(ctx, cua.AccessibilityDisabled); err != nil {
			return err
		}
		if sameScene(last, o.latest) {
			return &stop{Yielded, "the user used the computer and has paused; continue from the new screen"}
		}
		if time.Now().After(deadline) {
			return &stop{StillActive, "the user kept using the computer"}
		}
		last = o.latest
		if err := sleep(ctx, stillInterval); err != nil {
			return err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func code(err error) cua.ErrorCode {
	var public *cua.CUAError
	if errors.As(err, &public) {
		return public.Code
	}
	return ""
}

func uncertain(err error) bool {
	var action *cua.MutationIndeterminateError
	var launch *cua.LaunchIndeterminateError
	if errors.As(err, &action) || errors.As(err, &launch) {
		return true
	}
	var public *cua.CUAError
	if !errors.As(err, &public) {
		// A local or transport failure does not prove that nothing happened.
		return true
	}
	return public.MutationStatus == cua.MutationIndeterminate
}

func appOf(a cua.DiscoveredApplication) App { return App{a.Name, a.ApplicationID, a.Provenance} }

// fileName is the name of the app's bundle on disk, which can differ from the
// name on screen: "WPS Office" is wpsoffice.app.
func fileName(app App) string {
	if app.Provenance.ExecutablePath == nil {
		return ""
	}
	path := *app.Provenance.ExecutablePath
	end := strings.LastIndex(path, ".app/")
	if end < 0 {
		return ""
	}
	return path[strings.LastIndex(path[:end], "/")+1 : end]
}

// match prefers an exact name or ID, then an exact file name, then one
// unambiguous part of a name.
func match(apps []App, query string) (int, []string) {
	query = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(query), ".app"))
	var exact, file, partial []int
	for i, app := range apps {
		name, id := strings.ToLower(strings.TrimSuffix(app.Name, ".app")), strings.ToLower(app.ApplicationID)
		switch {
		case name == query || id == query:
			exact = append(exact, i)
		case query != "" && strings.ToLower(fileName(app)) == query:
			file = append(file, i)
		case strings.Contains(name, query) || strings.HasPrefix(query, name+" "):
			partial = append(partial, i)
		}
	}
	found := exact
	if len(found) == 0 {
		found = file
	}
	if len(found) == 0 {
		found = partial
	}
	if len(found) == 1 {
		return found[0], nil
	}
	names := make([]string, 0, len(found))
	for _, i := range found {
		if len(names) == 8 {
			break
		}
		names = append(names, apps[i].Name)
	}
	return -1, names
}

// open brings an app to the front, starting it when needed. The system's own
// launch request also restores hidden, minimized and Stage Manager windows.
func (o *Operator) open(ctx context.Context, name string) error {
	found, err := o.client.DiscoverApplications(ctx, callTimeout)
	if err != nil {
		return err
	}
	catalog, err := o.client.DiscoverLaunchableApplications(ctx, callTimeout)
	if err != nil {
		return err
	}
	// The runtime launches only what is not running yet, so a running app is
	// brought forward instead. Running apps come first in apps.
	var apps []App
	seen := map[string]bool{}
	add := func(app App) bool {
		if seen[app.ApplicationID] || o.options.Skip != nil && o.options.Skip(app) {
			return false
		}
		seen[app.ApplicationID] = true
		apps = append(apps, app)
		return true
	}
	for _, app := range found.Applications {
		add(appOf(app))
	}
	running := len(apps)
	var launchable []int
	for i, app := range catalog.Applications {
		if add(App{app.Name, app.ApplicationID, app.Provenance}) {
			launchable = append(launchable, i)
		}
	}
	index, similar := match(apps, name)
	if index < 0 {
		if len(similar) > 0 {
			return &stop{Failed, fmt.Sprintf("several apps match %q: %s", name, strings.Join(similar, ", "))}
		}
		return &stop{Failed, fmt.Sprintf("no installed app matches %q", name)}
	}
	if index < running {
		return o.bringForward(ctx, apps[index])
	}
	target := catalog.Applications[launchable[index-running]]
	app := App{target.Name, target.ApplicationID, target.Provenance}
	if err := o.options.Authorize(ctx, app); err != nil {
		return &stop{Declined, "the user did not allow " + app.Name}
	}
	o.present(ctx, Event{Do: "open", Control: app.Name})
	output, _, err := o.client.LaunchApplication(ctx, cua.LaunchApplicationInput{
		LaunchRef: target.LaunchRef, AllowForegroundActivation: true,
	}, callTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if uncertain(err) {
			// Opening is safe to observe instead of repeat: the next look shows it.
			o.release()
			o.app, o.planned = nil, nil
			return &stop{Uncertain, app.Name + " may still be starting; look again"}
		}
		return err
	}
	if output.Application.ApplicationID != app.ApplicationID {
		return &stop{Failed, "another app answered the launch request"}
	}
	o.release()
	o.planned = nil
	return o.start(ctx, app)
}

// start opens a session for an application the host already admitted.
// bringForward focuses the best window of an app that is already running.
func (o *Operator) bringForward(ctx context.Context, app App) error {
	if err := o.options.Authorize(ctx, app); err != nil {
		return &stop{Declined, "the user did not allow " + app.Name}
	}
	o.present(ctx, Event{Do: "open", Control: app.Name})
	o.release()
	o.planned = nil
	if err := o.start(ctx, app); err != nil {
		return err
	}
	deadline := time.Now().Add(o.options.Patience)
	restored := false
	for refresh := 0; ; {
		if err := o.redirected(ctx); err != nil {
			return err
		}
		windows, err := o.client.ListWindows(ctx, o.current(), nil, callTimeout)
		if err != nil {
			return err
		}
		window := front(windows)
		if window == nil {
			return &stop{Failed, app.Name + " is running but has no open window"}
		}
		var action cua.Action = cua.FocusWindow{}
		if window.State == cua.WindowMinimized && !restored {
			action = cua.SetWindowMinimized{Minimized: false}
		}
		// A picture is not available until the window is in front.
		guard, err := o.client.ObserveWindow(ctx, cua.ObserveWindowInput{
			SessionID: o.current(), WindowRef: window.WindowRef, Accessibility: cua.AccessibilityDisabled,
		}, callTimeout)
		if err == nil {
			_, _, err = o.client.PerformAction(ctx, cua.PerformActionInput{
				SessionID: o.current(), WindowRef: window.WindowRef, ObservationID: guard.ObservationID, Action: action,
			}, callTimeout)
		}
		o.latest = nil
		if err == nil {
			if _, focused := action.(cua.FocusWindow); focused {
				return sleep(ctx, settle)
			}
			restored = true
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch code(err) {
		case cua.ErrorUserActive:
			o.release()
			return o.yield(ctx, deadline)
		case cua.ErrorBusy:
			o.present(ctx, Event{Waiting: true})
			if time.Now().After(deadline) {
				o.yielded = true
				return &stop{StillActive, "the user kept using the computer"}
			}
			if err := sleep(ctx, 150*time.Millisecond); err != nil {
				return err
			}
			continue
		case cua.ErrorStaleObservation, cua.ErrorReferenceNotFound:
			if refresh++; refresh <= maxRefresh && !uncertain(err) {
				continue
			}
		}
		if uncertain(err) {
			o.release()
			return &stop{Uncertain, app.Name + " may still be coming forward; look again"}
		}
		return err
	}
}

func (o *Operator) start(ctx context.Context, app App) error {
	if o.caps == nil {
		caps, err := o.client.GetCapabilities(ctx, callTimeout)
		if err != nil {
			return err
		}
		o.caps = &caps
	}
	found, err := o.client.DiscoverApplications(ctx, callTimeout)
	if err != nil {
		return err
	}
	var target *cua.DiscoveredApplication
	for i := range found.Applications {
		if found.Applications[i].ApplicationID != app.ApplicationID {
			continue
		}
		if target != nil && !found.Applications[i].Foreground {
			continue
		}
		target = &found.Applications[i]
	}
	if target == nil {
		return &stop{Failed, app.Name + " is not running"}
	}
	ttl := uint32(o.options.TTL / time.Second)
	if limit := o.caps.ActionLimits.MaxSessionTTLSeconds; limit > 0 {
		ttl = min(ttl, limit)
	}
	o.release()
	opened, err := o.client.OpenSession(ctx, cua.OpenSessionInput{Manifest: cua.CapabilityManifest{
		Mode: cua.PermissionBounded, ApplicationRefs: []cua.DiscoveryRef{target.DiscoveryRef},
		AllowedActions: o.actions(), AllowForegroundInput: true, TTLSeconds: ttl,
		AllowClipboardRead: o.pastes(), AllowClipboardWrite: o.pastes(),
	}}, callTimeout)
	if err != nil {
		return err
	}
	o.life.Lock()
	closed := o.closed
	if !closed {
		o.session = opened.SessionID
	}
	o.life.Unlock()
	if closed {
		clean, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		return errors.Join(errors.New("operate: operator is closed"), ignoreGone(o.client.CloseSession(clean, opened.SessionID, cleanupTimeout)))
	}
	admitted := appOf(*target)
	if o.clicks.app != admitted.ApplicationID {
		o.clicks = clicks{app: admitted.ApplicationID}
	}
	o.app = &admitted
	return nil
}

// actions requests only what steps and bringing an app forward can produce.
func (o *Operator) actions() []cua.ActionKind {
	var result []cua.ActionKind
	for _, kind := range o.caps.Actions {
		switch kind {
		case cua.ActionFocusWindow, cua.ActionSetWindowMinimized, cua.ActionClickPoint, cua.ActionMovePointer, cua.ActionDrag, cua.ActionScroll, cua.ActionTypeText, cua.ActionPressKeys:
			result = append(result, kind)
		}
	}
	return result
}

func (o *Operator) ready(ctx context.Context) error {
	if o.current() == "" {
		if err := o.start(ctx, *o.app); err != nil {
			return err
		}
	}
	if o.latest != nil {
		return nil
	}
	return o.observe(ctx, cua.AccessibilityDisabled)
}

func (o *Operator) observe(ctx context.Context, detail cua.AccessibilityMode) error {
	for attempt := 0; ; attempt++ {
		session := o.current()
		windows, err := o.client.ListWindows(ctx, session, nil, callTimeout)
		if err != nil {
			return err
		}
		window := front(windows)
		if window == nil {
			return &stop{Failed, "the app has no open window"}
		}
		o.window = window
		value, err := o.client.ObserveApplicationScene(ctx, cua.ObserveWindowInput{
			SessionID: session, WindowRef: window.WindowRef, IncludeScreenshot: true, Accessibility: detail,
		}, callTimeout)
		if err == nil {
			return o.accept(value)
		}
		// A window can close or animate between the two reads.
		if attempt == 2 || ctx.Err() != nil {
			return err
		}
		switch code(err) {
		case cua.ErrorReferenceNotFound, cua.ErrorTargetUnavailable, cua.ErrorStaleObservation:
		default:
			return err
		}
		if err := sleep(ctx, 250*time.Millisecond); err != nil {
			return err
		}
	}
}

func front(windows []cua.WindowSummary) *cua.WindowSummary {
	var best *cua.WindowSummary
	score := func(w *cua.WindowSummary) float64 {
		size := w.ScreenBounds.Width * w.ScreenBounds.Height
		if w.Visible {
			size += 1e9
		}
		if w.Foreground {
			size += 1e12
		}
		return size
	}
	for i := range windows {
		if best == nil || score(&windows[i]) > score(best) {
			best = &windows[i]
		}
	}
	return best
}

func (o *Operator) accept(value cua.WindowObservation) error {
	if value.Screenshot == nil {
		return errors.New("operate: the runtime returned no picture")
	}
	data, err := o.options.ReadImage(*value.Screenshot)
	if err != nil {
		return err
	}
	pixels, err := decode(data)
	if err != nil {
		return fmt.Errorf("operate: read picture: %w", err)
	}
	mapping := value.Screenshot.Mapping
	if pixels.Bounds().Dx() != int(mapping.PixelSize.Width) || pixels.Bounds().Dy() != int(mapping.PixelSize.Height) ||
		mapping.ScreenBounds.Width <= 0 || mapping.ScreenBounds.Height <= 0 {
		return errors.New("operate: picture and mapping disagree")
	}
	o.latest = &view{id: value.ObservationID, pixels: pixels, mapping: mapping, named: value.Elements}
	o.latest.crop(o.window)
	return nil
}

// look builds the planner's next frame. follow switches to whichever
// application is in front, after the host admits it.
func (o *Operator) look(ctx context.Context, follow bool) (*Frame, error) {
	o.planned = nil
	found, err := o.client.DiscoverApplications(ctx, callTimeout)
	if err != nil {
		return nil, err
	}
	frame := &Frame{}
	var inFront *App
	for _, candidate := range found.Applications {
		app := appOf(candidate)
		if o.options.Skip != nil && o.options.Skip(app) {
			continue
		}
		if candidate.Foreground {
			inFront = &app
		} else if len(frame.Running) < 25 {
			frame.Running = append(frame.Running, app.Name)
		}
	}
	if inFront != nil && (o.app == nil || follow && o.app.ApplicationID != inFront.ApplicationID) {
		if err := o.options.Authorize(ctx, *inFront); err != nil {
			frame.App, frame.Problem = inFront.Name, "the user did not allow looking at this app"
			return frame, nil
		}
		o.release()
		o.app = inFront
	}
	if o.app == nil {
		frame.Problem = "no app window is in front; use open"
		return frame, nil
	}
	frame.App = o.app.Name
	if err := o.detail(ctx); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		o.latest = nil
		frame.Problem = err.Error()
		return frame, nil
	}
	o.planned = o.latest
	if frame.Image, err = encode(o.latest.visible()); err != nil {
		return nil, err
	}
	frame.MIME = "image/jpeg"
	frame.Width, frame.Height = o.latest.shown.Dx(), o.latest.shown.Dy()
	frame.Window = clip(o.window.Title, 120)
	frame.Controls, frame.Partial = o.latest.controls()
	return frame, nil
}

func (o *Operator) detail(ctx context.Context) error {
	if o.current() != "" {
		err := o.observe(ctx, cua.AccessibilityInteractive)
		if code(err) != cua.ErrorSessionUnavailable {
			return err
		}
		o.release()
	}
	if err := o.start(ctx, *o.app); err != nil {
		return err
	}
	return o.observe(ctx, cua.AccessibilityInteractive)
}
