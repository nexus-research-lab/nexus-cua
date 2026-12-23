// INPUT: a scripted helper, and the native one when NEXUS_CUA_STAGE is set.
// OUTPUT: assertions on correlation, limits, exit and arrival timing.
// POS: contract tests for nexus.assist.stage.v1.
package assist

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

// TestMain doubles as the scripted helper, so no shell or interpreter is needed.
func TestMain(m *testing.M) {
	if os.Getenv("NEXUS_CUA_STAGE") == "" && len(os.Args) == 1 {
		scripted()
		return
	}
	os.Exit(m.Run())
}

func scripted() {
	in := bufio.NewScanner(os.Stdin)
	var held uint64
	for in.Scan() {
		var r request
		if json.Unmarshal(in.Bytes(), &r) != nil {
			os.Exit(2)
		}
		switch {
		case r.Op == "hello":
			fmt.Printf(`{"id":%d,"ok":true,"version":%d}`+"\n", r.ID, r.Version)
		case r.Key == "hidden" || r.Key == "limit":
			fmt.Printf(`{"id":%d,"ok":false,"error":%q}`+"\n", r.ID, r.Key)
		case r.Key == "crash":
			os.Exit(1)
		case r.Op == "cursor" && r.Text == "slow":
			held = r.ID
		default:
			if held != 0 {
				fmt.Printf(`{"id":%d,"ok":false,"error":"superseded"}`+"\n", held)
				held = 0
			}
			fmt.Printf(`{"id":%d,"ok":true}`+"\n", r.ID)
		}
	}
}

func start(t *testing.T) *Stage {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	stage, err := Start(context.Background(), Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stage.Close() })
	return stage
}

func TestRepliesReachTheirOwnCaller(t *testing.T) {
	if os.Getenv("NEXUS_CUA_STAGE") != "" {
		t.Skip("scripted helper only")
	}
	stage, ctx := start(t), context.Background()
	slow := make(chan error, 1)
	go func() { slow <- stage.Point(ctx, Pointer{Text: "slow"}) }()
	for {
		stage.mu.Lock()
		waiting := len(stage.pending) == 1
		stage.mu.Unlock()
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := stage.Point(ctx, Pointer{X: 1}); err != nil {
		t.Fatal(err)
	}
	if err := <-slow; !errors.Is(err, ErrSuperseded) {
		t.Fatalf("older move = %v", err)
	}
	if err := stage.Draw(ctx, Mark{Key: "hidden"}); !errors.Is(err, ErrHidden) {
		t.Fatalf("hidden = %v", err)
	}
	if err := stage.Draw(ctx, Mark{Key: "limit"}); !errors.Is(err, ErrRejected) {
		t.Fatalf("limit = %v", err)
	}
}

func TestHelperExitFailsPendingAndLaterCalls(t *testing.T) {
	if os.Getenv("NEXUS_CUA_STAGE") != "" {
		t.Skip("scripted helper only")
	}
	stage, ctx := start(t), context.Background()
	if err := stage.Draw(ctx, Mark{Key: "crash"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("pending call = %v", err)
	}
	<-stage.Done()
	if err := stage.ClearAll(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("later call = %v", err)
	}
}

// TestNativeStage draws briefly on the real desktop.
func TestNativeStage(t *testing.T) {
	path := os.Getenv("NEXUS_CUA_STAGE")
	if path == "" {
		t.Skip("set NEXUS_CUA_STAGE to the built helper")
	}
	ctx := context.Background()
	stage, err := Start(ctx, Options{Path: path, Capturable: os.Getenv("NEXUS_CUA_STAGE_CAPTURE") != ""})
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if err := stage.Point(ctx, Pointer{X: 300, Y: 300, Text: "正在查找"}); err != nil {
		t.Fatal(err)
	}
	travel := 300 * time.Millisecond
	began := time.Now()
	if err := stage.Point(ctx, Pointer{X: 700, Y: 420, Press: 1, Text: "点击「导出」", Duration: &travel}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < travel || took > travel+150*time.Millisecond {
		t.Fatalf("arrival reported after %v, want about %v", took, travel)
	}
	for i, shape := range []Shape{Ring, Box, Arrow, Label} {
		rect := cua.ScreenRect{X: 360 + float64(i)*190, Y: 560, Width: 90, Height: 36}
		if err := stage.Draw(ctx, Mark{Key: string(shape), Shape: shape, Rect: rect, Text: string(shape) + " 标注"}); err != nil {
			t.Fatalf("%s: %v", shape, err)
		}
	}
	gone := &cua.ScreenRect{X: -9000, Y: -9000, Width: 400, Height: 400}
	if err := stage.Draw(ctx, Mark{Key: "bound", Shape: Box, Rect: cua.ScreenRect{X: -8900, Y: -8900, Width: 10, Height: 10}, Window: gone}); !errors.Is(err, ErrHidden) {
		t.Fatalf("mark for a missing window = %v", err)
	}
	if err := stage.Draw(ctx, Mark{Key: "bad", Shape: Box}); !errors.Is(err, ErrRejected) {
		t.Fatalf("empty rectangle = %v", err)
	}
	if os.Getenv("NEXUS_CUA_STAGE_CAPTURE") != "" {
		time.Sleep(1500 * time.Millisecond)
	}
	if err := stage.ClearAll(ctx); err != nil {
		t.Fatal(err)
	}
}
