package live

import (
	"context"
	"errors"
	"testing"
	"time"

	cua "github.com/nexus-research-lab/nexus-cua/sdk/go"
)

func TestTakeoverSurvivesNewInstructionsAndAllowsReadback(t *testing.T) {
	recovery := "request_new_bounded_session"
	for _, tc := range []struct {
		code     cua.ErrorCode
		prohibit bool
	}{
		{cua.ErrorUserActive, true}, {cua.ErrorDriverFailure, true}, {cua.ErrorSessionUnavailable, true},
		{cua.ErrorBusy, false}, {cua.ErrorStaleObservation, false}, {cua.ErrorCapabilityDenied, false},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			d := &desktop{t: t}
			s := d.session()
			failure := &cua.CUAError{Code: tc.code, MutationStatus: cua.MutationNotDispatched}
			if tc.code == cua.ErrorDriverFailure || tc.code == cua.ErrorCapabilityDenied {
				failure.RecoveryAction = &recovery
			}
			d.perform = func(context.Context, cua.PerformActionInput) (cua.ActionOutput, *cua.ActionRequest, error) {
				// A late takeover belongs to the session even if a new
				// instruction interrupted this particular request already.
				s.Pause()
				return cua.ActionOutput{}, nil, failure
			}
			r, err := prepare(t, start(t, s)).Apply()
			if r.Dispatched || !errors.Is(err, failure) || errors.Is(err, ErrNewGrant) != tc.prohibit {
				t.Fatal("missing original outcome or incorrect authority", err)
			}
			next := start(t, s)
			if _, err := next.Guide(toggle); err != nil {
				t.Fatal("readback blocked locally", err)
			}
			if _, err := next.Prepare(Checked(toggle, true)); (tc.prohibit && !errors.Is(err, ErrNewGrant)) || (!tc.prohibit && err != nil) {
				t.Fatal("wrong preview admission", err)
			}
			if d.writes != 1 || (tc.prohibit && d.reads != 3) {
				t.Fatal("blocked preview consumed a new observation")
			}
		})
	}
}

type takeoverReport struct{ *desktop }

func (d *takeoverReport) ReconcileMutation(_ context.Context, id cua.RequestID, _, _ time.Duration) (cua.MutationReconciliation, error) {
	code := cua.ErrorUserActive
	return cua.MutationReconciliation{RequestID: id, Admission: cua.MutationAdmissionAdmitted, Disposition: cua.MutationDispositionNotDispatched, ErrorCode: &code}, nil
}

func TestTakeoverLearnedOnlyThroughReconciliation(t *testing.T) {
	client := &takeoverReport{&desktop{t: t}}
	s, err := Bind(client, Binding{SessionID: "session", WindowRef: "window"})
	if err != nil {
		t.Fatal(err)
	}
	s.pending = "lost-reply"
	if _, err := s.Reconcile(context.Background()); err != nil || s.Pending() != "" {
		t.Fatal("definite outcome did not reconcile", err)
	}
	if _, err := start(t, s).Prepare(Checked(toggle, true)); !errors.Is(err, ErrNewGrant) || client.reads != 0 {
		t.Fatal("reconciliation revived a taken-over grant", err)
	}
}

func TestLateReadReportsBothSupersessionAndTakeover(t *testing.T) {
	d := &desktop{t: t}
	s := d.session()
	current := start(t, s)
	var next *Turn
	d.observeErr = func(int) error {
		next = start(t, s)
		return &cua.CUAError{Code: cua.ErrorUserActive, MutationStatus: cua.MutationNotDispatched}
	}
	if _, err := current.Guide(toggle); !errors.Is(err, ErrNewGrant) || !errors.Is(err, ErrSuperseded) {
		t.Fatal("lost session-wide takeover on a canceled read", err)
	}
	if _, err := next.Prepare(Checked(toggle, true)); !errors.Is(err, ErrNewGrant) || d.reads != 1 || d.writes != 0 {
		t.Fatal("newer instruction acquired stale authority", err)
	}
}
