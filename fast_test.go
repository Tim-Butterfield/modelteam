package modelteam

import (
	"context"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
)

// fasts lists whether each call asked for fast mode, as "f" or "s".
func fasts(calls []modelcall.Call) string {
	var s []string
	for _, c := range calls {
		if c.Fast {
			s = append(s, "f")
		} else {
			s = append(s, "s")
		}
	}
	return strings.Join(s, ",")
}

func TestFastBySeatStepAndAttempt(t *testing.T) {
	w := queue(t, "w", work("one"), work("two"))
	l := queue(t, "l", reject("no"), accept())
	tm := team(w, l)
	tm.Workers[0].Attempts = 2
	tm.Workers[0].PerAttempt = []Settings{{}, {Speed: SpeedFast}}
	tm.Lead.Fast = true
	tm.Lead.Steps = map[Step]Settings{StepCheck: {Speed: SpeedStandard, Effort: "low"}}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "two" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	// The worker's second attempt is fast; the lead's checks are not, though the lead seat is.
	if got := fasts(w.Calls()); got != "s,f" {
		t.Fatalf("worker fast = %s", got)
	}
	if got := fasts(l.Calls()); got != "s,s" {
		t.Fatalf("lead fast = %s", got)
	}
	if !o.Calls[2].Fast || o.Calls[0].Fast || o.Calls[1].Fast {
		t.Fatalf("records = %+v", o.Calls)
	}

	// A takeover with no step entry keeps the lead seat's Fast.
	l = queue(t, "l2", lead("done"))
	tm = team(queue(t, "w2", exit(1, "")), l)
	tm.Lead.Fast = true
	if _, err := tm.Run(context.Background(), brief); err != nil {
		t.Fatal(err)
	}
	if got := fasts(l.Calls()); got != "f" {
		t.Fatalf("takeover fast = %s", got)
	}
}

func TestBeforeHookMayChangeFast(t *testing.T) {
	w := queue(t, "w", work("x"))
	tm := team(w, queue(t, "l", accept()))
	tm.Workers[0].Fast = true
	tm.Hooks.Before = func(_ context.Context, info CallInfo, c *modelcall.Call) error {
		c.Fast = false
		return nil
	}
	o, err := tm.Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if fasts(w.Calls()) != "s" || o.Calls[0].Fast {
		t.Fatalf("the record must show the call as sent: %+v", o.Calls[0])
	}
}

func TestFallbackOnCapacitySignals(t *testing.T) {
	for _, sig := range []modelcall.Signal{modelcall.SignalOverloaded, modelcall.SignalRateLimited} {
		f := queue(t, "f", step{resp: served("spare", "a haiku")})
		tm := team(queue(t, "w", exit(1, sig)), queue(t, "l", accept()))
		tm.Workers[0].Fallbacks = []Seat{{Adapter: f, Model: "spare"}}
		o, err := tm.Run(context.Background(), brief)
		if err != nil || string(o.Output) != "a haiku" || len(o.Escalations) != 0 {
			t.Fatalf("%s: err = %v, output %q, escalations %+v", sig, err, o.Output, o.Escalations)
		}
		if len(o.Fallbacks) != 1 || o.Fallbacks[0].Signal != sig {
			t.Fatalf("%s: fallbacks = %+v", sig, o.Fallbacks)
		}
	}
}

func TestContextTooLongEscalatesInsteadOfFallingBack(t *testing.T) {
	f := queue(t, "f")
	tm := team(queue(t, "w", exit(1, modelcall.SignalContextTooLong)), queue(t, "l", lead("done")))
	tm.Workers[0].Fallbacks = []Seat{{Adapter: f, Model: "spare"}}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || o.By != RoleLead || len(f.Calls()) != 0 {
		t.Fatalf("err = %v, by %s, fallback calls %d", err, o.By, len(f.Calls()))
	}
	if e := o.Escalation(); e == nil || e.Reason != ReasonExit || e.Signal != modelcall.SignalContextTooLong {
		t.Fatalf("escalation = %+v", e)
	}
}
