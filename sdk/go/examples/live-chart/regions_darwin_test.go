//go:build go1.24

package main

import (
	"context"
	"errors"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
)

// The test binary and its target are packaged together by --frame-test.
// Never opt the regular chart lab or an unrelated window into capture.
func TestChartRegions(t *testing.T) {
	if os.Getenv("NEXUS_CUA_FRAME_CHECK") != "1" {
		t.Skip("requires make live-frame-test-macos")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, filepath.Join(filepath.Dir(helper), "NexusLiveChart"))
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		input.Close()
		if err := child.Wait(); err != nil {
			t.Error("fixture exit", err)
		}
	}()
	await := func(code byte) {
		t.Helper()
		var buf [1]byte
		if _, err := io.ReadFull(output, buf[:]); err != nil || buf[0] != code {
			t.Fatal("fixture unavailable")
		}
	}
	await(1)
	session, err := openChart(ctx, false, true)
	if err != nil {
		t.Fatal(captureReason(err))
	}
	defer func() {
		if err := session.Stop(context.Background()); err != nil {
			t.Error(captureReason(err))
		}
	}()
	turn, err := session.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(os.Getenv("NEXUS_CUA_LIVE_ENDPOINT")), "artifacts")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal("private root unavailable")
	}
	defer root.Close()
	loads := 0
	frames, err := turn.TrackFrames(func(ctx context.Context, a cua.ScreenshotArtifact) ([]byte, error) {
		path, err := filepath.Rel(dir, a.Path)
		if err != nil || !filepath.IsLocal(path) || ctx.Err() != nil {
			return nil, live.ErrImage
		}
		file, err := root.Open(path)
		if err != nil {
			return nil, live.ErrImage
		}
		defer file.Close()
		loads++
		return io.ReadAll(io.LimitReader(file, int64(a.ByteLength)+1))
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := frames.Next()
	if err != nil || first == nil || first.Base != 0 || len(first.Regions) != 1 {
		t.Fatalf("missing baseline %s loads=%d image=%v", captureReason(err), loads, err == live.ErrImage)
	}
	full := first.Regions[0]
	if _, err := input.Write([]byte{1}); err != nil {
		t.Fatal("fixture disconnected")
	}
	await(2)
	delta, err := frames.Next()
	if err != nil || delta == nil || delta.Base != first.Revision {
		t.Fatal("missing local change", captureReason(err))
	}
	area := 0
	hit := false
	for _, r := range delta.Regions {
		area += r.Dx() * r.Dy()
		hit = hit || image.Pt(full.Dx()/2, full.Dy()/2).In(r)
	}
	if !hit || area >= full.Dx()*full.Dy()/4 {
		t.Fatal("unexpected change area")
	}
	// Compositor updates can follow the patch. Check the actual encoded
	// image, not a presumed frame number. Never retry failed observations.
	prior := delta
	for sample := 3; sample <= 6; sample++ {
		before := loads
		d, err := frames.Next()
		if err != nil {
			t.Fatal("settling capture failed", captureReason(err))
		}
		if d == nil {
			if loads != before {
				t.Fatal("duplicate decoded again")
			}
			t.Logf("samples=%d decoded=%d regions=%d changed_tiles_area=%.2f%% duplicate_skipped=true", sample, loads, len(delta.Regions), 100*float64(area)/float64(full.Dx()*full.Dy()))
			return
		}
		if d.Base != prior.Revision || d.Revision != prior.Revision+1 {
			t.Fatalf("unexpected baseline reset on sample %d", sample)
		}
		prior = d
	}
	t.Fatal("no duplicate during bounded settling interval")
}

func captureReason(err error) string {
	if err == nil {
		return "unexpected_delta"
	}
	var remote *cua.CUAError
	if errors.As(err, &remote) {
		for _, stage := range []string{"blank", "suspended", "conversion", "stream", "window", "target", "session", "capture", "permission"} {
			if strings.Contains(remote.Message, stage) {
				return string(remote.Code) + "/" + stage
			}
		}
	}
	return reason(err)
}
