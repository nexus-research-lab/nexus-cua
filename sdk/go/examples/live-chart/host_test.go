package main

import (
	"testing"
	"time"
)

func TestOnlyFixtureTargetsAndOrderedPairs(t *testing.T) {
	for _, pair := range [][]string{{"line"}, {"right"}, {"bar", "below"}, {"line", "above"}} {
		if !validPlan(pair) {
			t.Error("valid plan rejected", pair)
		}
	}
	for _, pair := range [][]string{nil, {"unknown"}, {"line", "line"}, {"below", "bar"}, {"below", "right"}, {"bar", "below", "right"}} {
		if validPlan(pair) {
			t.Error("accepted invalid plan", pair)
		}
	}
}

func TestAcknowledgementIsBoundToOneDisplayedStep(t *testing.T) {
	var a approval
	key := ticket{ID: 3, Version: 2, Step: 1}
	a.accept(key)
	wait := a.arm(key)
	for _, wrong := range []ticket{{ID: 2, Version: 2, Step: 1}, {ID: 3, Version: 1, Step: 1}, {ID: 3, Version: 2, Step: 0}} {
		a.accept(wrong)
		select {
		case <-wait:
			t.Fatal("accepted premature or stale acknowledgement")
		default:
		}
	}
	a.accept(key)
	a.accept(key)
	select {
	case <-wait:
	case <-time.After(time.Second):
		t.Fatal("missing acknowledgement")
	}
}
