package live

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"image"
	"image/png"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

const (
	tileSize    = 64
	maxRegions  = 32
	maxPNGBytes = 64 << 20
	maxPixels   = 1 << 24
)

var ErrImage = errors.New("live: unsupported or unverified window image")

// LoadPNG must confine access to the supervisor's private artifact root,
// respect cancellation and read at most ByteLength bytes (plus an EOF check).
// The returned buffer belongs to the caller. Never log artifact paths.
type LoadPNG func(context.Context, cua.ScreenshotArtifact) ([]byte, error)

// FrameDelta is a conservative list of half-open rectangles in image pixels,
// not screen coordinates. Base zero replaces the entire image. Frame is for
// the trusted host only and is never serialized.
type FrameDelta struct {
	Base     uint64            `json:"base"`
	Revision uint64            `json:"revision"`
	Regions  []image.Rectangle `json:"regions"`
	Frame    *Frame            `json:"-"`
}

// FrameTracker has one consumer. It retains only digests and mapping, not
// images. Use a new tracker if the recipient misses an update.
type FrameTracker struct {
	turn     *Turn
	load     LoadPNG
	last     *frameStamp
	tiles    [][32]byte
	revision uint64
}

// TrackFrames does not start capture or authorize any input.
func (t *Turn) TrackFrames(load LoadPNG) (*FrameTracker, error) {
	if err := t.check(false); err != nil {
		return nil, err
	}
	if !t.session.target.AllowWindowCapture || load == nil {
		return nil, ErrUnsupported
	}
	return &FrameTracker{turn: t, load: load}, nil
}

// Next takes one fresh sample. A duplicate needs no artifact read. Errors,
// other observers and geometry changes force a full refresh. Do not mix
// semantic previews with sampling on a turn.
func (w *FrameTracker) Next() (*FrameDelta, error) {
	t := w.turn
	if err := t.enter(); err != nil {
		return nil, err
	}
	t.preview = nil
	prior := w.last
	if t.frame != prior {
		prior = nil
		t.frame = nil
	}
	a, same, err := t.capture()
	stamp := t.frame
	t.leave()
	if err != nil || same {
		return nil, err
	}
	w.last = nil
	ctx, cancel := context.WithTimeout(t.ctx, callLimit)
	defer cancel()
	tiles, err := w.readTiles(ctx, a, stamp)
	if err != nil {
		return nil, err
	}
	if err := t.enter(); err != nil {
		return nil, err
	}
	defer t.leave()
	if t.frame != stamp {
		return nil, ErrChanged
	}
	size := a.Mapping.PixelSize
	bounds := image.Rect(0, 0, int(size.Width), int(size.Height))
	var regions []image.Rectangle
	if prior != nil && prior.mapping == stamp.mapping {
		regions = changedRegions(bounds, w.tiles, tiles)
	}
	base := w.revision
	if len(regions) == 0 {
		// A re-encoded PNG also invalidates the previous outline identity.
		// Refresh conservatively, even for changes outside the decoded samples.
		base = 0
		regions = []image.Rectangle{bounds}
	}
	w.last, w.tiles = stamp, tiles
	w.revision++
	return &FrameDelta{Base: base, Revision: w.revision, Regions: regions, Frame: &Frame{turn: t, stamp: stamp, artifact: a}}, nil
}

func (w *FrameTracker) readTiles(ctx context.Context, a cua.ScreenshotArtifact, stamp *frameStamp) ([][32]byte, error) {
	size := a.Mapping.PixelSize
	if a.ByteLength > maxPNGBytes || size.Width > 16384 || size.Height > 16384 || uint64(size.Width)*uint64(size.Height) > maxPixels {
		return nil, ErrImage
	}
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	data, err := w.load(ctx, a)
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if err != nil {
		return nil, ErrImage
	}
	if len(data) < 29 || uint64(len(data)) != a.ByteLength || sha256.Sum256(data) != stamp.digest {
		return nil, ErrImage
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	// Only 8-bit non-interlaced RGB/RGBA window captures. Bound decoded
	// allocation before decompression, including on malformed artifacts.
	if err != nil || config.Width != int(size.Width) || config.Height != int(size.Height) || data[24] != 8 || (data[25] != 2 && data[25] != 6) || data[28] != 0 {
		return nil, ErrImage
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrImage
	}
	return tileHashes(ctx, img)
}

func tileHashes(ctx context.Context, img image.Image) ([][32]byte, error) {
	bounds := img.Bounds()
	cols, rows := (bounds.Dx()+tileSize-1)/tileSize, (bounds.Dy()+tileSize-1)/tileSize
	hashes := make([][32]byte, 0, cols*rows)
	// The PNG decoder returns opaque RGBA for RGB, straight NRGBA for
	// RGBA. Hash byte rows directly, including transparent pixel values.
	var pix []byte
	var stride int
	switch src := img.(type) {
	case *image.RGBA:
		pix, stride = src.Pix, src.Stride
	case *image.NRGBA:
		pix, stride = src.Pix, src.Stride
	default:
		return nil, ErrImage
	}
	var scratch [4 * tileSize * tileSize]byte
	for y := 0; y < bounds.Dy(); y += tileSize {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		for x := 0; x < bounds.Dx(); x += tileSize {
			box := image.Rect(x, y, x+tileSize, y+tileSize).Intersect(bounds)
			n := 0
			for row := y; row < box.Max.Y; row++ {
				start := row*stride + x*4
				n += copy(scratch[n:], pix[start:start+4*box.Dx()])
			}
			hashes = append(hashes, sha256.Sum256(scratch[:n]))
		}
	}
	return hashes, nil
}

// Coalesce horizontal runs, then join matching runs on adjacent rows.
// Fragmentation beyond the output budget requests a full baseline.
func changedRegions(bounds image.Rectangle, old, next [][32]byte) []image.Rectangle {
	cols := (bounds.Dx() + tileSize - 1) / tileSize
	var out []image.Rectangle
	for i := 0; i < len(next); {
		if old[i] == next[i] {
			i++
			continue
		}
		x, y := i%cols*tileSize, i/cols*tileSize
		end := x
		for {
			i++
			end += tileSize
			if i%cols == 0 || i == len(next) || old[i] == next[i] {
				break
			}
		}
		r := image.Rect(x, y, end, y+tileSize).Intersect(bounds)
		merged := false
		for j := range out {
			p := &out[j]
			if p.Max.Y == r.Min.Y && p.Min.X == r.Min.X && p.Max.X == r.Max.X {
				p.Max.Y = r.Max.Y
				merged = true
				break
			}
		}
		if !merged {
			if len(out) == maxRegions {
				return nil
			}
			out = append(out, r)
		}
	}
	return out
}
