package operate

import (
	"context"
	"math"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

const (
	// reactions bounds how long a first click may take to show an effect.
	reactions = 4
	sameSpot  = 12
)

var reactionInterval = 200 * time.Millisecond

// clicks remembers how one application takes clicks that are delivered to it
// directly, without the user's pointer.
type clicks struct {
	app string
	// accepts and refuses are mutually exclusive; neither means unknown.
	accepts, refuses bool
	// missed is the last direct click that showed no effect where it landed.
	missed *spot
}

type spot struct {
	do   string
	x, y float64
}

func (s *spot) matches(do string, x, y float64) bool {
	return s != nil && s.do == do && math.Abs(s.x-x) <= sameSpot && math.Abs(s.y-y) <= sameSpot
}

// click leaves the user's pointer alone and borrows it only for applications
// that do not react. A click that may have worked is never repeated here: only
// the planner can ask again, and that second click uses the pointer.
func (o *Operator) click(ctx context.Context, step Step, x, y float64, risky bool) error {
	if o.clicks.refuses || o.clicks.missed.matches(step.Do, x, y) {
		o.clicks.missed = nil
		before := o.latest
		if _, err := o.dispatch(ctx, step, 0, x, y, 0, 0); err != nil {
			return err
		}
		if !o.clicks.accepts && o.latest != nil && changed(before, o.latest, x, y) == reactedHere {
			o.clicks.refuses = true
		}
		return nil
	}
	o.clicks.missed = nil
	direct := step
	direct.direct = true
	before := o.latest
	if _, err := o.dispatch(ctx, direct, 0, x, y, 0, 0); err != nil {
		if code(err) != cua.ErrorUnsupported || uncertain(err) {
			return err
		}
		// This may be one open menu, so the next click tries directly again.
		_, err = o.dispatch(ctx, step, 0, x, y, 0, 0)
		return err
	}
	seen := o.reaction(ctx, before, x, y)
	if seen == reactedHere {
		o.clicks.accepts = true
		return nil
	}
	o.clicks.missed = &spot{step.Do, x, y}
	if seen == reactedElsewhere || o.clicks.accepts {
		// It probably worked. The next picture lets the planner decide.
		return nil
	}
	if risky {
		return &stop{Uncertain, "the click showed no effect; check the screen before clicking again"}
	}
	before = o.latest
	if _, err := o.dispatch(ctx, step, 0, x, y, 0, 0); err != nil {
		return err
	}
	o.clicks.missed = nil
	o.clicks.refuses = o.reaction(ctx, before, x, y) != unmoved
	return nil
}

// reaction waits for an effect only while the application is still unknown.
// Whatever prevents looking, such as a window that closed or a new
// instruction, counts as an effect so that the click is not repeated.
func (o *Operator) reaction(ctx context.Context, before *view, x, y float64) change {
	for attempt := 0; ; attempt++ {
		if o.latest == nil {
			if err := o.observe(ctx, cua.AccessibilityDisabled); err != nil {
				o.latest = nil
				return reactedElsewhere
			}
		}
		seen := changed(before, o.latest, x, y)
		if seen == reactedHere || o.clicks.accepts || attempt == reactions {
			return seen
		}
		if sleep(ctx, reactionInterval) != nil || o.redirected(ctx) != nil {
			return reactedElsewhere
		}
		o.latest = nil
	}
}

type change int

const (
	unmoved change = iota
	reactedElsewhere
	reactedHere
)

// changed is stricter than sameScene: a ticked box or a new caret counts.
func changed(old, now *view, x, y float64) change {
	if old == nil || now == nil || old.mapping != now.mapping {
		return reactedElsewhere
	}
	differ := func(x, y int) bool {
		if delta := luma(old.pixels, x, y) - luma(now.pixels, x, y); delta > 12 || delta < -12 {
			return true
		}
		return false
	}
	bounds := old.pixels.Bounds()
	cx, cy := now.pixel(x, y)
	near := 0
	for py := max(cy-40, bounds.Min.Y); py < min(cy+40, bounds.Max.Y); py++ {
		for px := max(cx-120, bounds.Min.X); px < min(cx+120, bounds.Max.X); px++ {
			if differ(px, py) {
				if near++; near >= 4 {
					return reactedHere
				}
			}
		}
	}
	for py := bounds.Min.Y; py < bounds.Max.Y; py += 3 {
		for px := bounds.Min.X; px < bounds.Max.X; px += 3 {
			if differ(px, py) {
				return reactedElsewhere
			}
		}
	}
	return unmoved
}
