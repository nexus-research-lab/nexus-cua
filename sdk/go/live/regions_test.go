package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

func encodeCanvas(t testing.TB, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFrameWatchReadsLatestAndResetsOnLostBaseline(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 191, 133))
	data := encodeCanvas(t, img)
	reads := 0
	c := &canvas{desktop: &desktop{t: t}}
	offset := 0.
	c.change = func(_ int, o *cua.WindowObservation) {
		o.WindowScreenBounds.X += offset
		a := o.Screenshot
		a.Mapping.ScreenBounds = o.WindowScreenBounds
		a.Mapping.PixelSize = cua.PixelSize{Width: 191, Height: 133}
		a.ByteLength = uint64(len(data))
		a.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	load := func(context.Context, cua.ScreenshotArtifact) ([]byte, error) { reads++; return data, nil }
	if _, err := start(t, c.open(false)).TrackFrames(load); !errors.Is(err, ErrUnsupported) || c.captures != 0 {
		t.Fatal("missing opt-in")
	}
	s := c.open(true)
	turn := start(t, s)
	frames, err := turn.TrackFrames(load)
	if err != nil {
		t.Fatal(err)
	}
	check := func(base, rev uint64, regions ...image.Rectangle) *Frame {
		t.Helper()
		d, err := frames.Next()
		if err != nil || d == nil || d.Base != base || d.Revision != rev || !slices.Equal(d.Regions, regions) {
			t.Fatal("incorrect regions", d, err)
		}
		b, err := json.Marshal(d)
		if err != nil || bytes.Contains(b, []byte("private-path")) {
			t.Fatal("leaked artifact")
		}
		return d.Frame
	}
	first := check(0, 1, img.Bounds())
	watch, _ := turn.Watch(time.Second, time.Second, 2)
	for i := range 1000 {
		img.SetNRGBA(65, 80, color.NRGBA{R: uint8(i), A: 255})
		watch.Notify()
	}
	img.SetNRGBA(190, 132, color.NRGBA{B: 1, A: 255})
	data = encodeCanvas(t, img)
	if ok, err := watch.Wait(); err != nil || !ok {
		t.Fatal(err)
	}
	check(1, 2, image.Rect(64, 64, 128, 128), image.Rect(128, 128, 191, 133))
	if _, err := first.Outline(cua.NormalizedPoint{}, cua.NormalizedPoint{}); !errors.Is(err, ErrChanged) {
		t.Fatal("stale frame accepted")
	}
	if d, err := frames.Next(); d != nil || err != nil || reads != 2 || c.captures != 3 {
		t.Fatal("redundant decode", err)
	}
	offset++
	check(0, 3, img.Bounds())
	if _, err := turn.Guide(toggle); err != nil {
		t.Fatal(err)
	}
	check(0, 4, img.Bounds())
	good := data
	data = []byte("malformed")
	if d, err := frames.Next(); d != nil || !errors.Is(err, ErrImage) {
		t.Fatal("invalid image", err)
	}
	data = good
	check(0, 5, img.Bounds())
	offset++
	frames.load = func(context.Context, cua.ScreenshotArtifact) ([]byte, error) { s.Pause(); return data, nil }
	if d, err := frames.Next(); d != nil || !errors.Is(err, ErrSuperseded) || c.writes != 0 {
		t.Fatal("late pixels", err)
	}
}

func TestFrameValidationAndConcurrentReplacement(t *testing.T) {
	data := encodeCanvas(t, image.NewRGBA(image.Rect(0, 0, 16, 16)))
	c := &canvas{desktop: &desktop{t: t}}
	size := cua.PixelSize{Width: 16, Height: 16}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	c.change = func(_ int, o *cua.WindowObservation) {
		o.Screenshot.Mapping.PixelSize = size
		o.Screenshot.ByteLength = uint64(len(data))
		o.Screenshot.SHA256 = digest
	}
	turn := start(t, c.open(true))
	loads := 0
	frames, _ := turn.TrackFrames(func(context.Context, cua.ScreenshotArtifact) ([]byte, error) { loads++; return data, nil })
	invalid := func() {
		t.Helper()
		if d, err := frames.Next(); d != nil || !errors.Is(err, ErrImage) {
			t.Fatal("expected invalid frame", err)
		}
	}
	size.Width = 1 << 30
	invalid()
	if loads != 0 {
		t.Fatal("oversized image loaded")
	}
	size.Width = 17
	invalid()
	size.Width = 16
	data[len(data)-1] ^= 1
	invalid()
	data[len(data)-1] ^= 1
	frames.load = func(context.Context, cua.ScreenshotArtifact) ([]byte, error) {
		if _, err := turn.Guide(toggle); err != nil {
			t.Fatal(err)
		}
		return data, nil
	}
	if d, err := frames.Next(); d != nil || !errors.Is(err, ErrChanged) {
		t.Fatal("intervening read", err)
	}
}

func TestRegionMergingAndBoundedFragmentation(t *testing.T) {
	old := make([][32]byte, 128)
	next := slices.Clone(old)
	for _, i := range []int{0, 1, 16, 17, 127} {
		next[i][0] = 1
	}
	box := image.Rect(0, 0, 1024, 512)
	if got := changedRegions(box, old, next); !slices.Equal(got, []image.Rectangle{image.Rect(0, 0, 128, 128), image.Rect(960, 448, 1024, 512)}) {
		t.Fatal(got)
	}
	for i := range next {
		next[i][0] = byte(i%2) ^ byte((i/16)%2)
	}
	if got := changedRegions(box, old, next); got != nil {
		t.Fatal("fragmentation exceeded budget")
	}
}

func BenchmarkWindowTiles1080p(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := tileHashes(context.Background(), img); err != nil {
			b.Fatal(err)
		}
	}
}
