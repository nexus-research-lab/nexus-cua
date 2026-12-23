package operate

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"math"
	"slices"
	"strings"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

const (
	maxControls   = 140
	maxLabel      = 60
	maxImageBytes = 32 << 20
	jpegQuality   = 82
	minShown      = 64
)

// Control is a named control with its center in image pixels.
type Control struct {
	Role, Name, Value string
	X, Y              int
	Focused, Disabled bool
}

// Frame is what the planner sees. Its content is transient: do not log it.
type Frame struct {
	Image         []byte
	MIME          string
	Width, Height int
	App, Window   string
	Controls      []Control
	// Partial means more controls exist than are listed.
	Partial bool
	// Running lists other open applications.
	Running []string
	// Problem explains a missing image, such as no open window.
	Problem string
}

// Outline is the text form of a frame.
func (f *Frame) Outline() string {
	var b strings.Builder
	if f.App != "" {
		fmt.Fprintf(&b, "App in front: %s", f.App)
		if f.Window != "" {
			fmt.Fprintf(&b, " — window %q", f.Window)
		}
		b.WriteByte('\n')
	}
	if f.Problem != "" {
		fmt.Fprintf(&b, "No picture: %s\n", f.Problem)
	} else {
		fmt.Fprintf(&b, "Image: %dx%d pixels, showing this app only. Empty areas belong to other apps.\n", f.Width, f.Height)
	}
	if len(f.Running) > 0 {
		fmt.Fprintf(&b, "Also open: %s\n", strings.Join(f.Running, ", "))
	}
	if len(f.Controls) > 0 {
		b.WriteString("Controls (role, name, center x,y):\n")
		for _, c := range f.Controls {
			fmt.Fprintf(&b, "%s %q %d,%d", c.Role, c.Name, c.X, c.Y)
			if c.Value != "" {
				fmt.Fprintf(&b, " value=%q", c.Value)
			}
			if c.Focused {
				b.WriteString(" focused")
			}
			if c.Disabled {
				b.WriteString(" disabled")
			}
			b.WriteByte('\n')
		}
		if f.Partial {
			b.WriteString("(more controls are not listed)\n")
		}
	}
	return b.String()
}

// view keeps one decoded frame with the geometry needed to act on it.
type view struct {
	id      cua.ObservationID
	pixels  image.Image
	mapping cua.ScreenshotMapping
	// shown is the part of pixels the planner sees and gives coordinates in.
	shown image.Rectangle
	named []cua.AccessibilityElement
}

func decode(data []byte) (image.Image, error) {
	if len(data) > maxImageBytes {
		return nil, fmt.Errorf("screenshot is larger than %d bytes", maxImageBytes)
	}
	picture, _, err := image.Decode(bytes.NewReader(data))
	return picture, err
}

func encode(picture image.Image) ([]byte, error) {
	var b bytes.Buffer
	err := jpeg.Encode(&b, picture, &jpeg.Options{Quality: jpegQuality})
	return b.Bytes(), err
}

// crop leaves out the empty display around the app, so the planner reads and
// aims at a larger picture. Menus and dialogs outside the window stay in.
func (v *view) crop(window *cua.WindowSummary) {
	full := v.pixels.Bounds()
	v.shown = full
	corners := []int{luma(v.pixels, full.Min.X, full.Min.Y), luma(v.pixels, full.Max.X-1, full.Min.Y),
		luma(v.pixels, full.Min.X, full.Max.Y-1), luma(v.pixels, full.Max.X-1, full.Max.Y-1)}
	if window == nil || slices.Max(corners)-slices.Min(corners) > 2 {
		return
	}
	b := window.ScreenBounds
	left, top := v.pixel(b.X, b.Y)
	right, bottom := v.pixel(b.X+b.Width, b.Y+b.Height)
	used := image.Rect(left, top, right+1, bottom+1).Intersect(full)
	for y := full.Min.Y; y < full.Max.Y; y += 4 {
		for x := full.Min.X; x < full.Max.X; x += 4 {
			if image.Pt(x, y).In(used) {
				x = used.Max.X - 1
				continue
			}
			// Window shadows are fainter than this.
			if shade := luma(v.pixels, x, y) - corners[0]; shade > 90 || shade < -90 {
				used = used.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	used = used.Inset(-8).Intersect(full)
	if used.Dx() >= minShown && used.Dy() >= minShown {
		v.shown = used
	}
}

func (v *view) visible() image.Image {
	if part, ok := v.pixels.(interface {
		SubImage(r image.Rectangle) image.Image
	}); ok {
		return part.SubImage(v.shown)
	}
	return v.pixels
}

// screen turns a pixel of the shown picture into a global desktop position.
func (v *view) screen(x, y float64) (float64, float64) {
	b, p := v.mapping.ScreenBounds, v.mapping.PixelSize
	x, y = x+float64(v.shown.Min.X), y+float64(v.shown.Min.Y)
	return b.X + (x+0.5)*b.Width/float64(p.Width), b.Y + (y+0.5)*b.Height/float64(p.Height)
}

// pixel is a position in the full picture.
func (v *view) pixel(x, y float64) (int, int) {
	b, p := v.mapping.ScreenBounds, v.mapping.PixelSize
	return int((x - b.X) * float64(p.Width) / b.Width), int((y - b.Y) * float64(p.Height) / b.Height)
}

func (v *view) normalized(x, y float64) (cua.NormalizedPoint, bool) {
	b := v.mapping.ScreenBounds
	point := cua.NormalizedPoint{X: (x - b.X) * 1000 / b.Width, Y: (y - b.Y) * 1000 / b.Height}
	return point, point.X >= 0 && point.X <= 1000 && point.Y >= 0 && point.Y <= 1000
}

// at returns the smallest named control under a desktop position.
func (v *view) at(x, y float64) *cua.AccessibilityElement {
	var best *cua.AccessibilityElement
	for i := range v.named {
		e := &v.named[i]
		if e.ScreenBounds == nil || strings.TrimSpace(e.Name) == "" {
			continue
		}
		b := e.ScreenBounds
		if x < b.X || y < b.Y || x > b.X+b.Width || y > b.Y+b.Height {
			continue
		}
		if best == nil || b.Width*b.Height < best.ScreenBounds.Width*best.ScreenBounds.Height {
			best = e
		}
	}
	return best
}

func luma(picture image.Image, x, y int) int {
	r, g, b, _ := picture.At(x, y).RGBA()
	return int((299*r + 587*g + 114*b) / 1000 >> 8)
}

func differs(a, b image.Image, ax, ay, bx, by int) (bool, bool) {
	pa, pb := image.Pt(ax, ay), image.Pt(bx, by)
	if !pa.In(a.Bounds()) || !pb.In(b.Bounds()) {
		return false, false
	}
	return math.Abs(float64(luma(a, ax, ay)-luma(b, bx, by))) > 40, true
}

// sameAt compares what surrounds one desktop position in two frames.
// A blinking caret or a hover tint stays below the threshold.
func sameAt(old, now *view, x, y float64) bool {
	ax, ay := old.pixel(x, y)
	bx, by := now.pixel(x, y)
	changed, total := 0, 0
	for dy := -10; dy <= 10; dy += 2 {
		for dx := -24; dx <= 24; dx += 2 {
			if diff, ok := differs(old.pixels, now.pixels, ax+dx, ay+dy, bx+dx, by+dy); ok {
				total++
				if diff {
					changed++
				}
			}
		}
	}
	return total > 0 && changed*100 <= total*18
}

// sameScene samples the whole picture. Small changes such as a clock pass.
func sameScene(old, now *view) bool {
	if old == nil || now == nil || old.mapping != now.mapping {
		return false
	}
	bounds := old.pixels.Bounds()
	changed, total := 0, 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 6 {
		for x := bounds.Min.X; x < bounds.Max.X; x += 6 {
			if diff, ok := differs(old.pixels, now.pixels, x, y, x, y); ok {
				total++
				if diff {
					changed++
				}
			}
		}
	}
	return total > 0 && changed*1000 <= total*2
}

func clip(text string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(text), " "))
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return string(runes)
}

func (v *view) controls() ([]Control, bool) {
	result := make([]Control, 0, min(len(v.named), maxControls))
	for _, e := range v.named {
		name := clip(e.Name, maxLabel)
		if e.ScreenBounds == nil || e.ScreenBounds.Width <= 0 || e.ScreenBounds.Height <= 0 || (name == "" && !e.Focused) {
			continue
		}
		x, y := v.pixel(e.ScreenBounds.X+e.ScreenBounds.Width/2, e.ScreenBounds.Y+e.ScreenBounds.Height/2)
		if !image.Pt(x, y).In(v.shown) {
			continue
		}
		x, y = x-v.shown.Min.X, y-v.shown.Min.Y
		if len(result) == maxControls {
			return result, true
		}
		c := Control{Role: e.Role, Name: name, X: x, Y: y, Focused: e.Focused, Disabled: !e.Enabled}
		if e.Value != nil {
			c.Value = clip(*e.Value, maxLabel)
		}
		result = append(result, c)
	}
	return result, false
}
