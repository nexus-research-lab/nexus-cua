package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

type canvas struct {
	*desktop
	captures int
	change   func(int, *cua.WindowObservation)
}

func (c *canvas) ObserveWindow(ctx context.Context, in cua.ObserveWindowInput, limit time.Duration) (cua.WindowObservation, error) {
	if !in.IncludeScreenshot {
		return c.desktop.ObserveWindow(ctx, in, limit)
	}
	if in.SessionID != "session" || in.WindowRef != "window" || in.Accessibility != cua.AccessibilityDisabled || limit != callLimit {
		c.t.Fatal("wrong capture scope")
	}
	c.captures++
	n := c.captures
	bounds := cua.ScreenRect{X: -500, Y: -100, Width: 400, Height: 400}
	o := cua.WindowObservation{
		WindowScreenBounds: bounds, WindowRef: "window", ObservationID: cua.ObservationID(fmt.Sprint(n)),
		Screenshot: &cua.ScreenshotArtifact{
			ArtifactRef: cua.ArtifactRef(fmt.Sprintf("artifact-%d", n)), Path: fmt.Sprintf("private-path-%d", n), MIMEType: "image/png",
			ByteLength: 91, SHA256: strings.Repeat("ab", 32),
			Mapping: cua.ScreenshotMapping{ScreenBounds: bounds, PixelSize: cua.PixelSize{Width: 800, Height: 800}},
		},
	}
	if c.change != nil {
		c.change(n, &o)
	}
	return o, nil
}

func (c *canvas) open(allow bool) *Session {
	c.t.Helper()
	s, err := Bind(c, Binding{SessionID: "session", WindowRef: "window", AllowWindowCapture: allow})
	if err != nil {
		c.t.Fatal(err)
	}
	return s
}

func nextImage(t *testing.T, turn *Turn) *Frame {
	t.Helper()
	f, err := turn.NextFrame()
	if f == nil || err != nil {
		t.Fatal("missing expected frame", err)
	}
	return f
}

func TestWindowCaptureRequiresOptInAndProducesOnlyGeometry(t *testing.T) {
	c := &canvas{desktop: &desktop{t: t}}
	if f, err := start(t, c.open(false)).NextFrame(); !errors.Is(err, ErrUnsupported) || f != nil || c.captures != 0 {
		t.Fatal("unsolicited screenshot", err)
	}
	session := c.open(true)
	turn := start(t, session)
	p := prepare(t, turn)
	f := nextImage(t, turn)
	if _, err := p.Apply(); !errors.Is(err, ErrChanged) {
		t.Fatal("preview survived capture", err)
	}
	if f.Artifact().Path != "private-path-1" {
		t.Fatal("missing private metadata")
	}
	b, err := json.Marshal(f)
	if err != nil || string(b) != "{}" || strings.Contains(fmt.Sprintf("%+v %#v %+v %#v", f, f, *f, *f), "private-path") {
		t.Fatal("frame leaked private metadata")
	}
	for i := 0; i < 3; i++ {
		if next, err := turn.NextFrame(); next != nil || err != nil {
			t.Fatal("duplicate frame emitted", err)
		}
	}
	startPoint := cua.NormalizedPoint{}
	endPoint := cua.NormalizedPoint{X: 1000, Y: 1000}
	marker, err := f.Outline(startPoint, endPoint)
	if err != nil || marker.Window != marker.Control || c.captures != 5 {
		t.Fatal("full-frame mapping", marker, err)
	}
	edge, err := f.Outline(endPoint, endPoint)
	if err != nil || edge.Control != (cua.ScreenRect{X: -100.5, Y: 299.5, Width: 0.5, Height: 0.5}) {
		t.Fatal("Retina far edge", edge, err)
	}
	center, err := f.Outline(cua.NormalizedPoint{X: 499.9, Y: 500}, cua.NormalizedPoint{X: 500, Y: 500})
	if err != nil || center.Control != (cua.ScreenRect{X: -300.5, Y: 100, Width: 1, Height: 0.5}) {
		t.Fatal("fractional mapping", center, err)
	}
	for _, bad := range []cua.NormalizedPoint{{X: -1}, {Y: 1000.01}, {Y: math.NaN()}, {X: math.Inf(1)}} {
		if _, err := f.Outline(bad, endPoint); !errors.Is(err, ErrBounds) {
			t.Fatal("invalid region", err)
		}
	}
	if _, err := f.Outline(endPoint, startPoint); !errors.Is(err, ErrBounds) {
		t.Fatal("reversed region", err)
	}
	if _, err := turn.Guide(toggle); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Outline(startPoint, endPoint); !errors.Is(err, ErrChanged) || c.captures != 7 || c.writes != 0 {
		t.Fatal("semantic view kept a pixel target", err)
	}
}

func TestLateWindowGuidanceNeverDisplacesAnotherFrame(t *testing.T) {
	c := &canvas{desktop: &desktop{t: t}, change: func(n int, o *cua.WindowObservation) {
		if n == 2 || n == 5 {
			o.Screenshot.SHA256 = strings.Repeat("cd", 32)
		}
	}}
	s := c.open(true)
	turn := start(t, s)
	first := nextImage(t, turn)
	point := cua.NormalizedPoint{X: 100, Y: 100}
	if _, err := first.Outline(point, point); !errors.Is(err, ErrChanged) {
		t.Fatal("changed image accepted")
	}
	last := nextImage(t, turn)
	if _, err := first.Outline(point, point); !errors.Is(err, ErrChanged) || c.captures != 3 {
		t.Fatal("stale identity recovered")
	}
	if _, err := last.Outline(point, point); err != nil {
		t.Fatal(err)
	}
	next := nextImage(t, turn)
	if _, err := last.Outline(point, point); !errors.Is(err, ErrChanged) || c.captures != 5 {
		t.Fatal("stale outline displaced current view")
	}
	if _, err := s.StartInput(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := next.Outline(point, point); !errors.Is(err, ErrSuperseded) || c.captures != 5 || c.writes != 0 {
		t.Fatal("new input did not retire frame", err)
	}
}

func TestInvalidOrInterruptedCaptureClearsTheBaseline(t *testing.T) {
	for name, change := range map[string]func(*cua.WindowObservation){
		"missing":            func(o *cua.WindowObservation) { o.Screenshot = nil },
		"wrong window":       func(o *cua.WindowObservation) { o.WindowRef = "elsewhere" },
		"invalid digest":     func(o *cua.WindowObservation) { o.Screenshot.SHA256 = strings.Repeat("zz", 32) },
		"stale response":     func(o *cua.WindowObservation) { o.ObservationID = "1" },
		"mismatched surface": func(o *cua.WindowObservation) { o.Screenshot.Mapping.ScreenBounds.Width++ },
		"empty image":        func(o *cua.WindowObservation) { o.Screenshot.Mapping.PixelSize.Height = 0 },
		"no bytes":           func(o *cua.WindowObservation) { o.Screenshot.ByteLength = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			c := &canvas{desktop: &desktop{t: t}, change: func(n int, o *cua.WindowObservation) {
				if n == 2 {
					change(o)
				}
			}}
			turn := start(t, c.open(true))
			nextImage(t, turn)
			if f, err := turn.NextFrame(); f != nil || !errors.Is(err, ErrChanged) {
				t.Fatal("bad frame returned", err)
			}
			nextImage(t, turn)
		})
	}
	c := &canvas{desktop: &desktop{t: t}}
	s := c.open(true)
	c.change = func(int, *cua.WindowObservation) { s.Pause() }
	if f, err := start(t, s).NextFrame(); f != nil || !errors.Is(err, ErrSuperseded) {
		t.Fatal("late frame escaped", err)
	}
}

func TestWindowCaptureTreatsGeometryOrScaleAsVisualChanges(t *testing.T) {
	c := &canvas{desktop: &desktop{t: t}, change: func(n int, o *cua.WindowObservation) {
		if n >= 2 {
			o.WindowScreenBounds.X++
			o.Screenshot.Mapping.ScreenBounds = o.WindowScreenBounds
		}
		if n >= 3 {
			o.Screenshot.Mapping.PixelSize.Width = 400
		}
	}}
	turn := start(t, c.open(true))
	for range 3 {
		nextImage(t, turn)
	}
	if f, err := turn.NextFrame(); err != nil || f != nil || c.captures != 4 || c.writes != 0 {
		t.Fatal("expected stable geometry and no edits")
	}
}
