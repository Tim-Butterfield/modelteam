package modelteam

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
)

var goal = Brief{Instructions: "Document the package.", Criteria: "Every exported name is covered.", WorkDir: "/repo"}

func plan(briefs ...string) step {
	var parts []string
	for _, b := range briefs {
		parts = append(parts, `{"instructions": "`+b+`", "criteria": "criteria for `+b+`"}`)
	}
	return lead("Here is the plan:\n```json\n{\"briefs\": [" + strings.Join(parts, ", ") + "]}\n```")
}

func workSteps(w Work) []string {
	s := steps(Outcome{Calls: w.Plan.Calls})
	for _, o := range w.Outcomes {
		s = append(s, steps(o)...)
	}
	return append(s, steps(Outcome{Calls: w.Merge.Calls})...)
}

func TestDoPlansOneBrief(t *testing.T) {
	w := queue(t, "w", work("the docs"))
	l := queue(t, "l", plan("write doc comments"), accept())
	tm := team(w, l)
	var hookSaw []string
	tm.Hooks.Before = func(_ context.Context, info CallInfo, _ *modelcall.Call) error {
		hookSaw = append(hookSaw, info.String())
		return nil
	}
	got, err := tm.Do(context.Background(), goal)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"lead plan", "brief 1: worker work, attempt 1", "brief 1: lead check, attempt 1"}
	if s := workSteps(got); strings.Join(s, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", s, want)
	}
	if strings.Join(hookSaw, "|") != strings.Join(want, "|") {
		t.Fatalf("Before saw %q", hookSaw)
	}
	if len(got.Plan.Briefs) != 1 || len(got.Outcomes) != 1 || string(got.Output) != "the docs" || len(got.Merge.Calls) != 0 {
		t.Fatalf("work = %+v: want the one brief's output, with no merge", got)
	}
	b := got.Plan.Briefs[0]
	if b.Instructions != "write doc comments" || b.Criteria != "criteria for write doc comments" || b.WorkDir != "/repo" {
		t.Fatalf("brief = %+v", b)
	}
	pp := l.Calls()[0].Prompt
	if !strings.Contains(pp, goal.Instructions) || !strings.Contains(pp, goal.Criteria) || !strings.Contains(pp, "Write one brief") {
		t.Fatalf("plan prompt:\n%s", pp)
	}
	wp := w.Calls()[0].Prompt
	if !strings.Contains(wp, "write doc comments") || strings.Contains(wp, goal.Instructions) {
		t.Fatalf("worker prompt should hold the lead's brief, not the goal:\n%s", wp)
	}
	if cp := l.Calls()[1].Prompt; !strings.Contains(cp, "criteria for write doc comments") {
		t.Fatalf("check prompt lacks the lead's criteria:\n%s", cp)
	}
	for _, c := range append(w.Calls(), l.Calls()...) {
		if c.WorkDir != "/repo" {
			t.Fatalf("call WorkDir = %q, want the goal's", c.WorkDir)
		}
	}
}

func TestDoSplitsAndEscalatesPerBrief(t *testing.T) {
	w := queue(t, "w", work("part one"), exit(1, modelcall.SignalQuotaExhausted))
	pr := plan("one", "two")
	pr.resp.Usage = modelcall.Usage{CostUSD: 0.01, HasCost: true}
	l := queue(t, "l", pr, accept(), lead("part two by the lead"), lead("the whole answer"))
	tm := team(w, l)
	tm.MaxBriefs = 3
	got, err := tm.Do(context.Background(), goal)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Output) != "the whole answer" || string(got.Merge.Output) != "the whole answer" {
		t.Fatalf("output = %q, merge = %q", got.Output, got.Merge.Output)
	}
	mp := l.Calls()[3].Prompt
	for _, s := range []string{goal.Instructions, goal.Criteria, "PART 1 OF 2", "PART 2 OF 2", "part one", "part two by the lead", "criteria for two"} {
		if !strings.Contains(mp, s) {
			t.Fatalf("merge prompt lacks %q:\n%s", s, mp)
		}
	}
	if !strings.Contains(l.Calls()[0].Prompt, "between 1 and 3 briefs") {
		t.Fatalf("plan prompt does not offer a split:\n%s", l.Calls()[0].Prompt)
	}
	if len(got.Outcomes) != 2 || got.Outcomes[0].By != RoleWorker || got.Outcomes[1].By != RoleLead {
		t.Fatalf("outcomes = %+v", got.Outcomes)
	}
	if e := got.Outcomes[1].Escalation(); e == nil || e.Brief != 2 || e.Reason != ReasonExit {
		t.Fatalf("escalation = %+v", e)
	}
	want := []string{
		"lead plan",
		"brief 1: worker work, attempt 1", "brief 1: lead check, attempt 1",
		"brief 2: worker work, attempt 1", "brief 2: lead takeover, attempt 1",
		"lead merge",
	}
	if s := workSteps(got); strings.Join(s, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", s, want)
	}
	s := got.Spend()
	if s.Calls != 6 || s.CostReported != 1 || s.CostUSD != 0.01 || s.CostKnown() {
		t.Fatalf("spend = %+v: want the planning call's cost and five calls without one", s)
	}
	if ls := got.Spend(RoleLead); ls.Calls != 4 {
		t.Fatalf("lead spend = %+v", ls)
	}
}

func TestDoMergeFailures(t *testing.T) {
	r := served("big", "")
	r.ExitCode = 1
	for name, mergeStep := range map[string]step{
		"lead exit":     {resp: r},
		"lead mismatch": {resp: served("other", "merged")},
	} {
		tm := team(queue(t, "w", work("a"), work("b")), queue(t, "l", plan("one", "two"), accept(), accept(), mergeStep))
		tm.MaxBriefs = 2
		got, err := tm.Do(context.Background(), goal)
		if err == nil || got.Output != nil || got.Merge.Output != nil || len(got.Merge.Calls) != 1 || len(got.Outcomes) != 2 {
			t.Errorf("%s: err = %v, work = %+v", name, err, got)
		}
		if name == "lead mismatch" && !errors.Is(err, modelcall.ErrMismatch) {
			t.Errorf("%s: err = %v, want a mismatch", name, err)
		}
		if name == "lead exit" && !errors.Is(err, ErrLeadFailed) {
			t.Errorf("%s: err = %v, want ErrLeadFailed", name, err)
		}
	}
}

func TestMergeOnItsOwn(t *testing.T) {
	l := queue(t, "l", lead("combined"))
	tm := team(queue(t, "w"), l)
	parts := []Part{{Brief: Brief{Instructions: "first"}, Output: []byte("A")}, {Brief: Brief{Instructions: "second"}, Output: []byte("B")}}
	m, err := tm.Merge(context.Background(), goal, parts)
	if err != nil || string(m.Output) != "combined" || len(m.Calls) != 1 || m.Calls[0].Info.String() != "lead merge" {
		t.Fatalf("merge = %+v, %v", m, err)
	}
	if c := l.Calls()[0]; c.WorkDir != "/repo" || !strings.Contains(c.Prompt, "BEGIN RESULT 2") {
		t.Fatalf("merge call = %+v", c)
	}
	if _, err := tm.Merge(context.Background(), goal, nil); err == nil {
		t.Fatal("merged nothing")
	}
}

func TestDoStopsAtFirstFailedBrief(t *testing.T) {
	w := queue(t, "w", step{resp: served("other", "x")}) // brief 1's worker is a proven substitute
	l := queue(t, "l", plan("one", "two"))
	tm := team(w, l)
	tm.MaxBriefs = 2
	got, err := tm.Do(context.Background(), goal)
	if !errors.Is(err, modelcall.ErrMismatch) || !strings.Contains(err.Error(), "brief 1 of 2") {
		t.Fatalf("err = %v", err)
	}
	if len(got.Outcomes) != 1 || got.Outcomes[0].Escalation() != nil || len(got.Outcomes[0].Calls) != 1 {
		t.Fatalf("outcomes = %+v: want only brief 1's failed worker call", got.Outcomes)
	}
}

func TestPlanRefusesBadPlans(t *testing.T) {
	for name, reply := range map[string]string{
		"too many":        `{"briefs": [{"instructions": "a"}, {"instructions": "b"}]}`,
		"none":            `{"briefs": []}`,
		"no instructions": `{"briefs": [{"instructions": " ", "criteria": "c"}]}`,
		"not a plan":      `I would split this into two parts.`,
		"two plans":       `{"briefs": [{"instructions": "a"}]} or {"briefs": [{"instructions": "b"}]}`,
		"briefs not list": `{"briefs": "a"}`,
	} {
		w := queue(t, "w")
		got, err := team(w, queue(t, "l", lead(reply), lead(reply))).Do(context.Background(), goal)
		if !errors.Is(err, ErrPlan) {
			t.Errorf("%s: err = %v, want ErrPlan", name, err)
		}
		want := "lead plan|lead plan, re-ask"
		if s := strings.Join(workSteps(got), "|"); s != want || len(got.Outcomes) != 0 || len(w.Calls()) != 0 {
			t.Errorf("%s: want only the planning call and its re-ask, got %q", name, s)
		}
	}
}

func TestPlanReaskRecovers(t *testing.T) {
	l := queue(t, "l", lead("I would split it."), plan("one"))
	p, err := team(queue(t, "w"), l).Plan(context.Background(), goal)
	if err != nil || len(p.Briefs) != 1 || len(p.Calls) != 2 {
		t.Fatalf("plan = %+v, %v", p, err)
	}
}

func TestPlanCallFailures(t *testing.T) {
	_, err := team(queue(t, "w"), queue(t, "l", step{resp: served("other", `{"briefs": [{"instructions": "a"}]}`)})).
		Plan(context.Background(), goal)
	if !errors.Is(err, modelcall.ErrMismatch) {
		t.Fatalf("lead mismatch: err = %v", err)
	}
	r := served("big", "")
	r.ExitCode = 1
	_, err = team(queue(t, "w"), queue(t, "l", step{resp: r})).Plan(context.Background(), goal)
	if !errors.Is(err, ErrLeadFailed) {
		t.Fatalf("lead exit: err = %v", err)
	}
	tm := team(queue(t, "w"), queue(t, "l"))
	tm.MaxBriefs = -1
	if _, err := tm.Plan(context.Background(), goal); err == nil {
		t.Fatal("negative MaxBriefs accepted")
	}
}
