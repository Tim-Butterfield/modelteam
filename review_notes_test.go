package modelteam

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
)

// The tests in this file cover points from aimesh's review of modelteam.

func TestFallbackIsRecordedAndCanBeRefused(t *testing.T) {
	f := queue(t, "f", step{resp: served("spare", "a haiku")})
	tm := team(queue(t, "w", exit(1, modelcall.SignalQuotaExhausted)), queue(t, "l", accept()))
	tm.Workers[0].Fallbacks = []Seat{{Adapter: f, Model: "spare"}}
	var seen []Fallback
	tm.Hooks.OnFallback = func(_ context.Context, fb Fallback) error {
		seen = append(seen, fb)
		return nil
	}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || len(o.Escalations) != 0 {
		t.Fatalf("err = %v, escalations %+v", err, o.Escalations)
	}
	want := Fallback{Tier: 1, Attempt: 1, From: 0, To: 1, ExitCode: 1, Signal: modelcall.SignalQuotaExhausted}
	if len(seen) != 1 || seen[0] != want || len(o.Fallbacks) != 1 || o.Fallbacks[0] != want {
		t.Fatalf("hook saw %+v, outcome holds %+v, want %+v", seen, o.Fallbacks, want)
	}

	// A caller that will not let a quota exit change models refuses here, as it would an escalation.
	refused := errors.New("review seats do not fall back")
	f2 := queue(t, "f2")
	tm = team(queue(t, "w2", exit(1, modelcall.SignalQuotaExhausted)), queue(t, "l2"))
	tm.Workers[0].Fallbacks = []Seat{{Adapter: f2, Model: "spare"}}
	tm.Hooks.OnFallback = func(context.Context, Fallback) error { return refused }
	o, err = tm.Run(context.Background(), brief)
	if !errors.Is(err, refused) || len(o.Fallbacks) != 1 || len(f2.Calls()) != 0 || len(o.Escalations) != 0 {
		t.Fatalf("err = %v, fallbacks %+v, escalations %+v", err, o.Fallbacks, o.Escalations)
	}
}

func TestOnEscalateCanRefuseAQuotaExitToTheLead(t *testing.T) {
	tm := team(queue(t, "w", exit(1, modelcall.SignalLoginRequired)), queue(t, "l"))
	tm.Hooks.OnEscalate = func(_ context.Context, e Escalation) error {
		if e.Next == 0 && e.Reason == ReasonExit &&
			(e.Signal == modelcall.SignalQuotaExhausted || e.Signal == modelcall.SignalLoginRequired) {
			return errors.New("not for a review seat")
		}
		return nil
	}
	o, err := tm.Run(context.Background(), brief)
	if err == nil || o.Escalation() == nil || len(o.Calls) != 1 {
		t.Fatalf("err = %v, outcome %+v", err, o)
	}
}

// TestBeforeHookCanAskForSelfReportedIdentity covers an adapter whose model only reports its identity
// when asked: a Before hook adds the request to the lead's check prompt, and the verdict is still read
// whether the reply puts the identity in its own object or in the verdict object.
func TestBeforeHookCanAskForSelfReportedIdentity(t *testing.T) {
	const ask = "\nAlso state the model you are, as {\"model\": \"...\"}."
	for _, reply := range []string{
		`{"model": "big"} {"accept": true}`,
		`{"accept": true, "model": "big"}`,
	} {
		l := queue(t, "l", lead(reply))
		tm := team(queue(t, "w", work("a haiku")), l)
		tm.Hooks.Before = func(_ context.Context, info CallInfo, c *modelcall.Call) error {
			if info.Role == RoleLead {
				c.Prompt += ask
			}
			return nil
		}
		o, err := tm.Run(context.Background(), brief)
		if err != nil || string(o.Output) != "a haiku" {
			t.Fatalf("reply %s: err = %v, output %q", reply, err, o.Output)
		}
		if p := l.Calls()[0].Prompt; !strings.HasSuffix(p, ask) {
			t.Fatalf("check prompt lacks the identity request:\n%s", p)
		}
	}
}
