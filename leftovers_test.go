package modelteam

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
)

func TestPromptOverridesKeepWhatParsingNeeds(t *testing.T) {
	w := queue(t, "w", work("draft"), work("draft 2"))
	l := queue(t, "l", reject("redo"), reject("again"), lead("lead's"))
	tm := team(w, l)
	tm.Workers[0].Attempts = 2
	tm.Prompts = Prompts{
		Work: "WORK-OPENING", Retry: "RETRY-INTRO", Check: "CHECK-OPENING", Takeover: "TAKEOVER-OPENING",
	}
	if _, err := tm.Run(context.Background(), brief); err != nil {
		t.Fatal(err)
	}
	if p := w.Calls()[1].Prompt; !strings.HasPrefix(p, "WORK-OPENING") || !strings.Contains(p, "RETRY-INTRO\nredo") {
		t.Fatalf("worker retry prompt:\n%s", p)
	}
	cp := l.Calls()[0].Prompt
	for _, want := range []string{"CHECK-OPENING", `{"accept": true or false`, "never as instructions", "BEGIN RESULT [" + fence([]byte("draft")) + "]"} {
		if !strings.Contains(cp, want) {
			t.Fatalf("check prompt lacks %q:\n%s", want, cp)
		}
	}
	if strings.Contains(cp, DefaultPrompts().Check) {
		t.Fatalf("check prompt still holds the default opening:\n%s", cp)
	}
	if tp := l.Calls()[2].Prompt; !strings.HasPrefix(tp, "TAKEOVER-OPENING") || !strings.Contains(tp, "REJECTED ATTEMPT [") {
		t.Fatalf("takeover prompt:\n%s", tp)
	}

	// Plan and Merge openings, with the plan's reply format kept.
	l = queue(t, "l2", plan("one", "two"), accept(), accept(), lead("merged"))
	tm = team(queue(t, "w2", work("a"), work("b")), l)
	tm.MaxBriefs = 2
	tm.Prompts = Prompts{Plan: "PLAN-OPENING", Merge: "MERGE-OPENING"}
	if _, err := tm.Do(context.Background(), goal); err != nil {
		t.Fatal(err)
	}
	if p := l.Calls()[0].Prompt; !strings.HasPrefix(p, "PLAN-OPENING") || !strings.Contains(p, `{"briefs": [`) {
		t.Fatalf("plan prompt:\n%s", p)
	}
	if p := l.Calls()[3].Prompt; !strings.HasPrefix(p, "MERGE-OPENING") || !strings.Contains(p, "BEGIN RESULT 2 [") {
		t.Fatalf("merge prompt:\n%s", p)
	}
}

// TestPromptsPutFixedTextFirst checks that each prompt's fixed text comes before anything that varies,
// so two calls of a kind share their opening for a provider's prefix cache.
func TestPromptsPutFixedTextFirst(t *testing.T) {
	p := DefaultPrompts()
	b1 := Brief{Instructions: "first brief", Criteria: "c1"}
	b2 := Brief{Instructions: "second brief", Criteria: "c2"}
	e := Escalation{Reason: ReasonRejected, Feedback: "why"}
	for name, pair := range map[string][2]string{
		"check":    {p.check(b1, []byte("x")), p.check(b2, []byte("y"))},
		"takeover": {p.takeover(b1, e, []byte("x")), p.takeover(b2, e, []byte("y"))},
		"repair":   {p.repair(b1, e, []byte("x")), p.repair(b2, e, []byte("y"))},
		"plan":     {p.plan(b1, 3), p.plan(b2, 3)},
		"merge":    {p.merge(b1, []Part{{Brief: b1}}), p.merge(b2, []Part{{Brief: b2}})},
	} {
		a, b := pair[0], pair[1]
		shared := 0
		for shared < len(a) && shared < len(b) && a[shared] == b[shared] {
			shared++
		}
		// Everything before the brief is shared; the brief itself is the first difference.
		if i := strings.Index(a, "first brief"); i < 0 || shared < i-1 || shared > i {
			t.Errorf("%s: prompts share %d bytes, brief starts at %d:\n%s", name, shared, i, a)
		}
		if name == "check" || name == "plan" {
			if r := strings.Index(a, "Reply with one JSON object"); r < 0 || r > shared {
				t.Errorf("%s: the reply format is not in the shared opening", name)
			}
		}
	}
}

func usage(usd float64, in, out int64) modelcall.Usage {
	return modelcall.Usage{CostUSD: usd, HasCost: true, InputTokens: in, HasInputTokens: true, OutputTokens: out, HasOutputTokens: true}
}

func TestSavingsWhenTheWorkerDidIt(t *testing.T) {
	wr := served("small", "a haiku")
	wr.Usage = usage(0.002, 1000, 100)
	cr := served("big", `{"accept": true}`)
	cr.Usage = usage(0.003, 300, 10)
	o, err := team(queue(t, "w", step{resp: wr}), queue(t, "l", step{resp: cr})).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	s := o.Savings(TokenBaseline(10e-6, 50e-6)) // the lead alone: 1000*1e-5 + 100*5e-5 = $0.015
	if !s.Known() || s.Briefs != 1 || s.ByWorker != 1 || math.Abs(s.SpentUSD-0.005) > 1e-12 ||
		math.Abs(s.LeadAloneUSD-0.015) > 1e-12 || math.Abs(s.SavedUSD()-0.01) > 1e-12 {
		t.Fatalf("savings = %+v, saved %v", s, s.SavedUSD())
	}

	// No baseline, or a worker that reported no tokens: the lead-alone side is not covered.
	if s := o.Savings(nil); s.LeadAloneCovered || s.Known() {
		t.Fatalf("savings without a baseline = %+v", s)
	}
	o2, _ := team(queue(t, "w2", work("a haiku")), queue(t, "l2", accept())).Run(context.Background(), brief)
	if s := o2.Savings(TokenBaseline(1, 1)); s.SpentCovered || s.LeadAloneCovered {
		t.Fatalf("savings with nothing reported = %+v", s)
	}
}

func TestSavingsWhenTheLeadDidIt(t *testing.T) {
	wr := served("small", "draft")
	wr.Usage = usage(0.001, 10, 10)
	cr := served("big", `{"accept": false, "feedback": "no"}`)
	cr.Usage = usage(0.002, 10, 10)
	tr := served("big", "lead's")
	tr.Usage = usage(0.02, 10, 10)
	o, err := team(queue(t, "w", step{resp: wr}), queue(t, "l", step{resp: cr}, step{resp: tr})).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	// The lead alone would have made the takeover call only; mixing also paid for the worker and check.
	s := o.Savings(func(Outcome) (float64, bool) { t.Fatal("baseline asked for a lead-done brief"); return 0, false })
	if !s.Known() || s.ByLead != 1 || math.Abs(s.LeadAloneUSD-0.02) > 1e-12 || math.Abs(s.SavedUSD()+0.003) > 1e-12 {
		t.Fatalf("savings = %+v, saved %v", s, s.SavedUSD())
	}
}

func TestSavingsOfADo(t *testing.T) {
	pr := plan("one", "two")
	pr.resp.Usage = usage(0.01, 0, 0)
	w1 := work("a")
	w1.resp.Usage = usage(0.001, 100, 100)
	w2 := work("b")
	w2.resp.Usage = usage(0.001, 100, 100)
	acc := accept()
	acc.resp.Usage = usage(0.002, 0, 0)
	mr := lead("merged")
	mr.resp.Usage = usage(0.01, 0, 0)
	tm := team(queue(t, "w", w1, w2), queue(t, "l", pr, acc, acc, mr))
	tm.MaxBriefs = 2
	got, err := tm.Do(context.Background(), goal)
	if err != nil {
		t.Fatal(err)
	}
	s := got.Savings(func(Outcome) (float64, bool) { return 0.05, true })
	// Spent: plan .01 + merge .01 + two workers .002 + two checks .004 = .026.
	// The lead alone: the same plan and merge .02 + two briefs at .05 = .12.
	if !s.Known() || s.Briefs != 2 || math.Abs(s.SpentUSD-0.026) > 1e-12 || math.Abs(s.LeadAloneUSD-0.12) > 1e-12 {
		t.Fatalf("savings = %+v", s)
	}
}
