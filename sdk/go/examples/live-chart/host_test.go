package main

import (
	"errors"
	"testing"
	"time"

	"github.com/nexus-research-lab/nexus-cua/sdk/go/live"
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

func TestReadOnlyQuestionsRequireOneDefiniteSelection(t *testing.T) {
	for _, query := range []string{"style", "legend"} {
		if !(command{Query: query}).valid() {
			t.Fatal("valid query rejected")
		}
		for _, msg := range []command{{Query: query, Edit: true}, {Query: query, Targets: []string{"bar"}}, {Query: query, ticket: ticket{Step: 1}}, {Query: "other"}} {
			if msg.valid() {
				t.Fatal("invalid query admitted")
			}
		}
	}
	on, off := live.ControlState{Checked: live.On}, live.ControlState{Selected: live.Off}
	for _, tc := range []struct {
		controls []live.ControlState
		want     int
		err      error
	}{
		{[]live.ControlState{off, off, on}, 2, nil},
		{[]live.ControlState{off, off}, 0, live.ErrMissing},
		{[]live.ControlState{off, on, on}, 0, live.ErrAmbiguous},
		{[]live.ControlState{on, {}}, 0, live.ErrUnsupported},
	} {
		if got, err := selection(tc.controls); got != tc.want || !errors.Is(err, tc.err) {
			t.Fatalf("got %d %v", got, err)
		}
	}
}
