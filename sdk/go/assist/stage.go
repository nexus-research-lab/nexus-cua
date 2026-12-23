// INPUT: bounded drawing requests in logical screen points.
// OUTPUT: a supervised helper process with correlated replies.
// POS: Go client for nexus.assist.stage.v1.
package assist

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

const (
	protocolVersion = 1
	maxPending      = 64
	maxReply        = 4096
	callLimit       = 3 * time.Second
)

var (
	ErrClosed     = errors.New("assist: stage is closed")
	ErrHidden     = errors.New("assist: the target is covered, moved or off screen")
	ErrSuperseded = errors.New("assist: a newer pointer move replaced this one")
	ErrRejected   = errors.New("assist: stage rejected the request")
)

type Shape string

const (
	Ring      Shape = "ring"
	Box       Shape = "box"
	Spotlight Shape = "spotlight"
	Arrow     Shape = "arrow"
	Label     Shape = "label"
)

// Mark is one annotation. Drawing the same Key replaces it. When Window is set
// the mark disappears as soon as that window moves, is covered or is clicked.
type Mark struct {
	Key    string
	Shape  Shape
	Rect   cua.ScreenRect
	Window *cua.ScreenRect
	Text   string
	TTL    time.Duration
}

// Pointer is one move of the agent's own pointer. The user's is never touched.
type Pointer struct {
	X, Y float64
	// Text is a short caption beside the pointer.
	Text string
	// Press plays that many click ripples on arrival.
	Press int
	// Held shows a pressed pointer, for the travel part of a drag.
	Held bool
	// Duration overrides the distance-based travel time.
	Duration *time.Duration
	TTL      time.Duration
}

type Options struct {
	// Path is the helper executable shipped with this SDK's release.
	Path string
	// Capturable lets screen recordings include the drawings. It is off so that
	// a model never mistakes its own marks for application content.
	Capturable bool
}

type request struct {
	ID         uint64          `json:"id"`
	Op         string          `json:"op"`
	Version    int             `json:"version,omitempty"`
	Capturable bool            `json:"capturable,omitempty"`
	X          *float64        `json:"x,omitempty"`
	Y          *float64        `json:"y,omitempty"`
	DurationMS *int64          `json:"duration_ms,omitempty"`
	Press      int             `json:"press,omitempty"`
	Held       bool            `json:"held,omitempty"`
	Key        string          `json:"key,omitempty"`
	Shape      Shape           `json:"shape,omitempty"`
	Rect       *cua.ScreenRect `json:"rect,omitempty"`
	Window     *cua.ScreenRect `json:"window,omitempty"`
	Text       string          `json:"text,omitempty"`
	TTLMS      int64           `json:"ttl_ms,omitempty"`
}

type reply struct {
	ID      uint64 `json:"id"`
	OK      bool   `json:"ok"`
	Version int    `json:"version"`
	Error   string `json:"error"`
}

// Stage is safe for concurrent use. A newer pointer move supersedes an older one.
type Stage struct {
	cmd     *exec.Cmd
	input   io.WriteCloser
	mu      sync.Mutex
	next    uint64
	pending map[uint64]chan reply
	done    chan struct{}
}

// Start launches the helper and agrees on a protocol version. The helper exits
// when its pipe closes, so it cannot outlive this process.
func Start(ctx context.Context, options Options) (*Stage, error) {
	if options.Path == "" {
		return nil, errors.New("assist: helper path is required")
	}
	cmd := exec.Command(options.Path)
	// The helper needs a login session, never credentials from its owner.
	for _, key := range []string{"HOME", "LANG", "TMPDIR", "USER", "LOGNAME", "__CF_USER_TEXT_ENCODING"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("assist: start helper: %w", err)
	}
	s := &Stage{cmd: cmd, input: input, pending: make(map[uint64]chan reply), done: make(chan struct{})}
	go s.read(output)
	hello, err := s.call(ctx, request{Op: "hello", Version: protocolVersion, Capturable: options.Capturable})
	if err == nil && hello.Version != protocolVersion {
		err = fmt.Errorf("assist: helper speaks version %d, want %d", hello.Version, protocolVersion)
	}
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// Done is closed when the helper exits for any reason.
func (s *Stage) Done() <-chan struct{} { return s.done }

// Point moves the agent pointer and returns when it arrives, so an action can
// be dispatched exactly as the pointer lands.
func (s *Stage) Point(ctx context.Context, p Pointer) error {
	r := request{Op: "cursor", X: &p.X, Y: &p.Y, Text: p.Text, Press: p.Press, Held: p.Held, TTLMS: p.TTL.Milliseconds()}
	if p.Duration != nil {
		ms := p.Duration.Milliseconds()
		r.DurationMS = &ms
	}
	_, err := s.call(ctx, r)
	return err
}

// Draw places or replaces one annotation. ErrHidden means nothing was drawn.
func (s *Stage) Draw(ctx context.Context, m Mark) error {
	_, err := s.call(ctx, request{Op: "draw", Key: m.Key, Shape: m.Shape, Rect: &m.Rect, Window: m.Window,
		Text: m.Text, TTLMS: m.TTL.Milliseconds()})
	return err
}

// Clear removes one annotation.
func (s *Stage) Clear(ctx context.Context, key string) error {
	if key == "" {
		return errors.New("assist: key is required, use ClearAll to remove everything")
	}
	_, err := s.call(ctx, request{Op: "clear", Key: key})
	return err
}

// ClearAll removes every annotation and the pointer.
func (s *Stage) ClearAll(ctx context.Context) error {
	_, err := s.call(ctx, request{Op: "clear"})
	return err
}

// Close ends the helper. Everything it drew disappears with it.
func (s *Stage) Close() error {
	_ = s.input.Close()
	select {
	case <-s.done:
	case <-time.After(time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done
	}
	return nil
}

func (s *Stage) call(ctx context.Context, r request) (reply, error) {
	ctx, cancel := context.WithTimeout(ctx, callLimit)
	defer cancel()
	answer := make(chan reply, 1)
	s.mu.Lock()
	if len(s.pending) >= maxPending {
		s.mu.Unlock()
		return reply{}, errors.New("assist: too many pending requests")
	}
	s.next++
	r.ID = s.next
	line, err := json.Marshal(r)
	if err != nil {
		s.mu.Unlock()
		return reply{}, err
	}
	s.pending[r.ID] = answer
	_, err = s.input.Write(append(line, '\n'))
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, r.ID)
		s.mu.Unlock()
	}()
	if err != nil {
		return reply{}, ErrClosed
	}
	select {
	case value := <-answer:
		if value.OK {
			return value, nil
		}
		switch value.Error {
		case "hidden":
			return value, ErrHidden
		case "superseded":
			return value, ErrSuperseded
		}
		return value, fmt.Errorf("%w: %s", ErrRejected, value.Error)
	case <-s.done:
		return reply{}, ErrClosed
	case <-ctx.Done():
		return reply{}, ctx.Err()
	}
}

func (s *Stage) read(output io.Reader) {
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 0, 512), maxReply)
	for scanner.Scan() {
		var value reply
		if json.Unmarshal(scanner.Bytes(), &value) != nil {
			break
		}
		s.mu.Lock()
		answer := s.pending[value.ID]
		delete(s.pending, value.ID)
		s.mu.Unlock()
		if answer != nil {
			answer <- value
		}
	}
	_ = s.input.Close()
	// A helper that stopped following the protocol is not left on screen.
	_ = s.cmd.Process.Kill()
	_ = s.cmd.Wait()
	close(s.done)
}
