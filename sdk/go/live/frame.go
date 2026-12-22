package live

import (
	"encoding/hex"
	"math"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

// A turn retains one baseline and no pixels or paths. Pointer identity
// distinguishes A -> B -> A from a single unchanged frame.
type frameStamp struct {
	mapping cua.ScreenshotMapping
	digest  [32]byte
	bytes   uint64
	latest  cua.ObservationID
}

// Frame can only produce display geometry. It carries no action, element
// reference or public observation ID. Do not retain a frame after replacement.
type Frame struct {
	turn     *Turn
	stamp    *frameStamp
	artifact cua.ScreenshotArtifact
}

func (Frame) String() string     { return "live.Frame(private)" }
func (f Frame) GoString() string { return f.String() }

// Artifact returns transient screenshot metadata to a trusted host only.
// Verify the artifact under the supervisor's confined root, including size
// and digest, before use. Never forward its path or references to a model.
func (f *Frame) Artifact() cua.ScreenshotArtifact { return f.artifact }

// NextFrame requests one exact-window image with no AX content. A nil frame
// and nil error indicate an identical PNG and mapping. There is no timer,
// stream or implicit retry. Sampling cancels a pending semantic preview.
// Discard the previous marker and image on a new frame or any error.
func (t *Turn) NextFrame() (*Frame, error) {
	if err := t.enter(); err != nil {
		return nil, err
	}
	defer t.leave()
	if !t.session.target.AllowWindowCapture {
		return nil, ErrUnsupported
	}
	t.preview = nil
	artifact, same, err := t.capture()
	if err != nil || same {
		return nil, err
	}
	return &Frame{turn: t, stamp: t.frame, artifact: artifact}, nil
}

// capture runs inside the operation lane. A failed observation breaks the
// baseline, including when the same pixels eventually reappear.
func (t *Turn) capture() (cua.ScreenshotArtifact, bool, error) {
	prior := t.frame
	t.frame = nil
	obs, err := t.readWindow(t.ctx, cua.ObserveWindowInput{IncludeScreenshot: true, Accessibility: cua.AccessibilityDisabled})
	if err != nil {
		return cua.ScreenshotArtifact{}, false, err
	}
	a := obs.Screenshot
	if a == nil || a.ArtifactRef == "" || a.Path == "" || a.MIMEType != "image/png" || a.ByteLength == 0 || len(a.SHA256) != 64 ||
		!validRect(obs.WindowScreenBounds) || a.Mapping.ScreenBounds != obs.WindowScreenBounds ||
		a.Mapping.PixelSize.Width == 0 || a.Mapping.PixelSize.Height == 0 {
		return cua.ScreenshotArtifact{}, false, ErrChanged
	}
	next := &frameStamp{mapping: a.Mapping, bytes: a.ByteLength, latest: obs.ObservationID}
	if _, err := hex.Decode(next.digest[:], []byte(a.SHA256)); err != nil {
		return cua.ScreenshotArtifact{}, false, ErrChanged
	}
	if prior != nil {
		if prior.latest == next.latest {
			return cua.ScreenshotArtifact{}, false, ErrChanged
		}
		if prior.mapping == next.mapping && prior.digest == next.digest && prior.bytes == next.bytes {
			prior.latest = obs.ObservationID
			t.frame = prior
			return cua.ScreenshotArtifact{}, true, nil
		}
	}
	t.frame = next
	return *a, false, nil
}

// Outline rechecks the full image once before returning a marker for an
// inclusive pair of normalized corners. It never moves a pointer or stores
// a preview. A stale answer cannot displace a newer frame.
func (f *Frame) Outline(from, to cua.NormalizedPoint) (Marker, error) {
	if f == nil || f.turn == nil {
		return Marker{}, ErrChanged
	}
	t := f.turn
	if err := t.enter(); err != nil {
		return Marker{}, err
	}
	defer t.leave()
	if t.frame != f.stamp {
		return Marker{}, ErrChanged
	}
	mapping := f.stamp.mapping
	box, err := region(mapping, from, to)
	if err != nil {
		return Marker{}, err
	}
	_, same, err := t.capture()
	if err != nil {
		return Marker{}, err
	}
	if !same {
		// The new frame was not delivered. The next poll must emit it.
		t.frame = nil
		return Marker{}, ErrChanged
	}
	return Marker{Window: mapping.ScreenBounds, Control: box}, nil
}

func region(mapping cua.ScreenshotMapping, from, to cua.NormalizedPoint) (cua.ScreenRect, error) {
	if !(0 <= from.X && from.X <= to.X && to.X <= 1000 && 0 <= from.Y && from.Y <= to.Y && to.Y <= 1000) {
		return cua.ScreenRect{}, ErrBounds
	}
	// Match the protocol's normalized point to last-pixel conversion.
	// Include the far pixel in the displayed rectangle.
	axis := func(lo, hi, origin, extent float64, pixels uint32) (float64, float64) {
		n := float64(pixels)
		first := math.Round(lo * (n - 1) / 1000)
		end := math.Round(hi*(n-1)/1000) + 1
		return origin + first*extent/n, (end - first) * extent / n
	}
	bounds, size := mapping.ScreenBounds, mapping.PixelSize
	x, w := axis(from.X, to.X, bounds.X, bounds.Width, size.Width)
	y, h := axis(from.Y, to.Y, bounds.Y, bounds.Height, size.Height)
	box := cua.ScreenRect{X: x, Y: y, Width: w, Height: h}
	if !validRect(box) {
		return cua.ScreenRect{}, ErrBounds
	}
	return box, nil
}
