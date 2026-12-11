package modelteam

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
)

// rejectUntil is a check that rejects every result but good, with feedback naming what it saw.
func rejectUntil(good string, seen *[]string) Check {
	return func(_ context.Context, _ Brief, out []byte) (Verdict, error) {
		*seen = append(*seen, string(out))
		if string(out) == good {
			return Verdict{Accept: true}, nil
		}
		return Verdict{Feedback: "edits do not parse: " + string(out)}, nil
	}
}

func TestCheckTakeoverReasksOnce(t *testing.T) {
	l := queue(t, "l", lead("broken edits"), lead("fixed edits"))
	tm := team(queue(t, "w", exit(1, "")), l)
	tm.CheckTakeover = true
	tm.Lead.Steps = map[Step]Settings{StepTakeover: {Effort: "high"}}
	var seen []string
	tm.PreCheck = rejectUntil("fixed edits", &seen)
	var before []CallInfo
	tm.Hooks.Before = func(_ context.Context, info CallInfo, _ *modelcall.Call) error {
		before = append(before, info)
		return nil
	}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "fixed edits" || o.By != RoleLead {
		t.Fatalf("err = %v, output %q, by %s", err, o.Output, o.By)
	}
	// No StepReview call: the caller's check judged both results.
	wantSteps(t, o, "worker work, attempt 1", "lead takeover, attempt 1", "lead takeover, attempt 1, re-ask")
	if strings.Join(seen, "|") != "broken edits|fixed edits" {
		t.Fatalf("PreCheck saw %q", seen)
	}
	first, second := l.Calls()[0].Prompt, l.Calls()[1].Prompt
	if !strings.HasPrefix(second, first) {
		t.Fatalf("re-ask does not repeat the first prompt as its prefix:\n%s", second)
	}
	rest := second[len(first):]
	if !strings.Contains(rest, DefaultPrompts().Redo) || !strings.Contains(rest, "YOUR REJECTED RESULT") ||
		!strings.Contains(rest, "broken edits") || !strings.Contains(rest, "edits do not parse") {
		t.Fatalf("re-ask addition:\n%s", rest)
	}
	for _, c := range o.Calls[1:] {
		if c.Effort != "high" {
			t.Fatalf("%s effort = %q, want the step's", c.Info, c.Effort)
		}
	}
	if len(before) != 3 || !before[2].Reask || before[2].Step != StepTakeover {
		t.Fatalf("Before saw %+v", before)
	}
	if s := o.Spend(); s.Calls != 3 {
		t.Fatalf("spend counts %d calls, want 3", s.Calls)
	}
}

func TestCheckTakeoverSecondRejectionIsFinal(t *testing.T) {
	tm := team(queue(t, "w", exit(1, "")), queue(t, "l", lead("bad"), lead("worse")))
	tm.CheckTakeover = true
	var seen []string
	tm.PreCheck = rejectUntil("good", &seen)
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, ErrLeadRejected) || o.Output != nil {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	if !strings.Contains(err.Error(), "lead takeover, attempt 1, re-ask") || !strings.Contains(err.Error(), "edits do not parse: worse") {
		t.Fatalf("err = %v", err)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead takeover, attempt 1", "lead takeover, attempt 1, re-ask")
}

func TestCheckTakeoverDirectWithCheck(t *testing.T) {
	tm := team(queue(t, "w"), queue(t, "l", lead("v1"), lead("v2")))
	tm.CheckTakeover = true
	var seen []string
	tm.Check = rejectUntil("v2", &seen)
	b := brief
	b.LeadOnly = true
	o, err := tm.Run(context.Background(), b)
	if err != nil || string(o.Output) != "v2" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	wantSteps(t, o, "lead direct", "lead direct, re-ask")
}

func TestCheckTakeoverWithCheckLeadReviews(t *testing.T) {
	l := queue(t, "l", lead("first"), reject("misses line 3"), lead("second"), accept())
	tm := team(queue(t, "w", exit(1, "")), l)
	tm.CheckTakeover, tm.CheckLead = true, true
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "second" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead takeover, attempt 1", "lead review",
		"lead takeover, attempt 1, re-ask", "lead review")
	if p := l.Calls()[2].Prompt; !strings.Contains(p, "misses line 3") {
		t.Fatalf("re-ask prompt:\n%s", p)
	}
}

func TestCheckTakeoverReaskRespectsBudget(t *testing.T) {
	tm := team(queue(t, "w", exit(1, "")), queue(t, "l", lead("bad")))
	tm.CheckTakeover = true
	tm.Budget = Budget{Calls: 2}
	var seen []string
	tm.PreCheck = rejectUntil("good", &seen)
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("err = %v", err)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead takeover, attempt 1")
}

func TestCheckTakeoverCustomRedoPrompt(t *testing.T) {
	l := queue(t, "l", lead("bad"), lead("good"))
	tm := team(queue(t, "w", exit(1, "")), l)
	tm.CheckTakeover = true
	tm.Prompts.Redo = "Try that again."
	var seen []string
	tm.PreCheck = rejectUntil("good", &seen)
	if _, err := tm.Run(context.Background(), brief); err != nil {
		t.Fatal(err)
	}
	p := l.Calls()[1].Prompt
	if !strings.Contains(p, "Try that again.") || strings.Contains(p, DefaultPrompts().Redo) || !strings.Contains(p, "YOUR REJECTED RESULT") {
		t.Fatalf("re-ask prompt:\n%s", p)
	}
}

func TestCheckTakeoverNeedsSomethingToCheckWith(t *testing.T) {
	tm := team(queue(t, "w"), queue(t, "l"))
	tm.CheckTakeover = true
	if _, err := tm.Run(context.Background(), brief); err == nil || !strings.Contains(err.Error(), "CheckTakeover") {
		t.Fatalf("err = %v", err)
	}
}
