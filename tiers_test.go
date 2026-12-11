package modelteam

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
	"github.com/Tim-Butterfield/modelcall/modelcalltest"
)

func mid(stdout string) step { return step{resp: served("medium", stdout)} }

func tiers(l *modelcalltest.Adapter, ws ...*modelcalltest.Adapter) Team {
	models := []string{"small", "medium"}
	tm := Team{Lead: Lead{Adapter: l, Model: "big"}}
	for i, w := range ws {
		tm.Workers = append(tm.Workers, Worker{Adapter: w, Model: models[i]})
	}
	return tm
}

func TestRejectionMovesToTheNextTier(t *testing.T) {
	w1 := queue(t, "w1", work("draft"))
	w2 := queue(t, "w2", mid("better"))
	l := queue(t, "l", reject("count the syllables"), accept())
	o, err := tiers(l, w1, w2).Run(context.Background(), brief)
	if err != nil || string(o.Output) != "better" || o.By != RoleWorker {
		t.Fatalf("err = %v, output %q by %s", err, o.Output, o.By)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead check, attempt 1", "worker 2 work, attempt 1", "lead check of worker 2, attempt 1")
	if len(o.Escalations) != 1 || o.Escalation() != nil {
		t.Fatalf("escalations = %+v", o.Escalations)
	}
	if e := o.Escalations[0]; e.Reason != ReasonRejected || e.Tier != 1 || e.Next != 2 || e.Feedback != "count the syllables" {
		t.Fatalf("escalation = %+v", e)
	}
	if p := w2.Calls()[0].Prompt; !strings.Contains(p, "count the syllables") || strings.Contains(p, "draft") {
		t.Fatalf("tier 2 prompt should carry the feedback, not the attempt:\n%s", p)
	}
	if o.Calls[3].Info.Tier != 2 {
		t.Fatalf("check info = %+v", o.Calls[3].Info)
	}
}

func TestEveryTierFailsThenTheLead(t *testing.T) {
	w2exit := mid("")
	w2exit.resp.ExitCode = 1
	l := queue(t, "l", lead("done"))
	tm := tiers(l, queue(t, "w1", exit(1, "")), queue(t, "w2", w2exit))
	var seen []string
	tm.Hooks.OnEscalate = func(_ context.Context, e Escalation) error {
		seen = append(seen, fmt.Sprintf("%s %d->%d", e.Reason, e.Tier, e.Next))
		return nil
	}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "done" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	if strings.Join(seen, "|") != "exit 1->2|exit 2->0" {
		t.Fatalf("OnEscalate saw %q", seen)
	}
	if e := o.Escalation(); e == nil || e.Tier != 2 {
		t.Fatalf("escalation to the lead = %+v", e)
	}
	wantSteps(t, o, "worker work, attempt 1", "worker 2 work, attempt 1", "lead takeover, attempt 1")

	// A refusal between tiers stops the run with the escalation recorded.
	tm = tiers(queue(t, "l2"), queue(t, "w3", exit(1, "")), queue(t, "w4"))
	refused := errors.New("no")
	tm.Hooks.OnEscalate = func(context.Context, Escalation) error { return refused }
	o, err = tm.Run(context.Background(), brief)
	if !errors.Is(err, refused) || len(o.Escalations) != 1 || o.Escalations[0].Next != 2 {
		t.Fatalf("err = %v, escalations %+v", err, o.Escalations)
	}
}

func TestFallbackStandsInForTheRestOfTheTier(t *testing.T) {
	w := queue(t, "w", exit(1, modelcall.SignalQuotaExhausted))
	f := queue(t, "f", step{resp: served("spare", "one")}, step{resp: served("spare", "two")})
	l := queue(t, "l", reject("no"), accept())
	tm := team(w, l)
	tm.Workers[0].Attempts = 2
	tm.Workers[0].PerAttempt = []Settings{{Effort: "high"}}
	tm.Workers[0].Fallbacks = []Seat{{Adapter: f, Model: "spare", Effort: "low"}}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "two" || len(o.Escalations) != 0 {
		t.Fatalf("err = %v, output %q, escalations %+v", err, o.Output, o.Escalations)
	}
	wantSteps(t, o,
		"worker work, attempt 1", "worker (fallback 1) work, attempt 1", "lead check, attempt 1",
		"worker (fallback 1) work, attempt 2", "lead check, attempt 2")
	// The fallback keeps its own settings; the worker's ladder does not apply to it.
	if got := efforts(f.Calls()); got != "low,low" {
		t.Fatalf("fallback efforts = %s", got)
	}
}

func TestFallbackOnUnavailableModel(t *testing.T) {
	w := queue(t, "w", step{err: fmt.Errorf("no such model: %w", modelcall.ErrModelUnavailable)})
	f := queue(t, "f", step{resp: served("spare", "a haiku")})
	tm := team(w, queue(t, "l", accept()))
	tm.Workers[0].Fallbacks = []Seat{{Adapter: f, Model: "spare"}}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "a haiku" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	if !errors.Is(o.Calls[0].Err, modelcall.ErrModelUnavailable) {
		t.Fatalf("first record = %+v", o.Calls[0])
	}
}

func TestNoFallbackAfterAMismatchOrOtherFailure(t *testing.T) {
	for name, s := range map[string]step{
		"mismatch":     {resp: served("other", "x")},
		"login":        exit(1, modelcall.SignalLoginRequired),
		"plain exit":   exit(1, ""),
		"other errors": {err: errors.New("could not start")},
	} {
		f := queue(t, "f")
		l := queue(t, "l", lead("done"))
		tm := team(queue(t, "w", s), l)
		tm.Workers[0].Fallbacks = []Seat{{Adapter: f, Model: "spare"}}
		_, err := tm.Run(context.Background(), brief)
		if len(f.Calls()) != 0 {
			t.Errorf("%s: the fallback was called", name)
		}
		if name == "mismatch" && !errors.Is(err, modelcall.ErrMismatch) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestFallbacksExhaustedEscalates(t *testing.T) {
	fr := served("spare", "")
	fr.ExitCode, fr.Signal = 1, modelcall.SignalModelInvalid
	f := queue(t, "f", step{resp: fr})
	tm := team(queue(t, "w", exit(1, modelcall.SignalQuotaExhausted)), queue(t, "l", lead("done")))
	tm.Workers[0].Fallbacks = []Seat{{Adapter: f, Model: "spare"}}
	o, err := tm.Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if e := o.Escalation(); e == nil || e.Reason != ReasonExit || e.Signal != modelcall.SignalModelInvalid {
		t.Fatalf("escalation = %+v", e)
	}
}

func TestRepeatAcrossTiers(t *testing.T) {
	l := queue(t, "l", reject("wrong"), lead("done"))
	o, err := tiers(l, queue(t, "w1", work("same")), queue(t, "w2", mid("same"))).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if e := o.Escalation(); e == nil || e.Reason != ReasonRepeated || e.Tier != 2 {
		t.Fatalf("escalation = %+v", e)
	}
}

func TestLeadOnlyBriefs(t *testing.T) {
	w := queue(t, "w", work("part one"))
	pr := lead(`{"briefs": [{"instructions": "one", "criteria": "c1"}, {"instructions": "two", "criteria": "c2", "lead": true}]}`)
	l := queue(t, "l", pr, accept(), lead("part two by the lead"), lead("merged"))
	tm := team(w, l)
	tm.MaxBriefs = 2
	tm.Lead.Steps = map[Step]Settings{StepDirect: {Effort: "high"}}
	got, err := tm.Do(context.Background(), goal)
	if err != nil || string(got.Output) != "merged" {
		t.Fatalf("err = %v, output %q", err, got.Output)
	}
	want := "lead plan|brief 1: worker work, attempt 1|brief 1: lead check, attempt 1|brief 2: lead direct|lead merge"
	if s := strings.Join(workSteps(got), "|"); s != want {
		t.Fatalf("calls = %s", s)
	}
	if !got.Plan.Briefs[1].LeadOnly || got.Outcomes[1].By != RoleLead || len(got.Outcomes[1].Escalations) != 0 {
		t.Fatalf("brief 2 = %+v, outcome %+v", got.Plan.Briefs[1], got.Outcomes[1])
	}
	if c := l.Calls()[2]; c.Effort != "high" || !strings.Contains(c.Prompt, "two") {
		t.Fatalf("direct call = %+v", c)
	}
	if !strings.Contains(l.Calls()[0].Prompt, `"lead": true`) {
		t.Fatalf("plan prompt does not offer lead-only briefs:\n%s", l.Calls()[0].Prompt)
	}
}
