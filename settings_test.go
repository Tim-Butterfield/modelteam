package modelteam

import (
	"context"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
)

func efforts(calls []modelcall.Call) string {
	var s []string
	for _, c := range calls {
		s = append(s, c.Effort)
	}
	return strings.Join(s, ",")
}

func TestLeadEffortPerStep(t *testing.T) {
	w := queue(t, "w", work("a"), work("b"))
	l := queue(t, "l", plan("one", "two"), accept(), reject("no"), lead("b by the lead"), lead("merged"))
	tm := team(w, l)
	tm.MaxBriefs = 2
	tm.Lead.Effort = "medium"
	tm.Lead.Steps = map[Step]Settings{StepCheck: {Effort: "low"}, StepTakeover: {Effort: "high"}, StepPlan: {}}
	if _, err := tm.Do(context.Background(), goal); err != nil {
		t.Fatal(err)
	}
	// plan (empty entry keeps medium), check, check, takeover, merge (no entry).
	if got := efforts(l.Calls()); got != "medium,low,low,high,medium" {
		t.Fatalf("lead efforts = %s", got)
	}
}

func TestWorkerEffortLadder(t *testing.T) {
	w := queue(t, "w", work("1"), work("2"), work("3"))
	l := queue(t, "l", reject("x"), reject("y"), accept())
	tm := team(w, l)
	tm.Workers[0].Attempts = 3
	tm.Workers[0].Effort = "minimal"
	tm.Workers[0].PerAttempt = []Settings{{}, {Effort: "medium"}}
	o, err := tm.Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	// The first entry is empty, so attempt 1 keeps the seat's effort; the last entry covers attempt 3.
	if got := efforts(w.Calls()); got != "minimal,medium,medium" {
		t.Fatalf("worker efforts = %s", got)
	}
	if got := efforts(l.Calls()); got != ",," {
		t.Fatalf("lead efforts = %s: a worker ladder must not reach the lead", got)
	}
	if o.Calls[2].Effort != "medium" {
		t.Fatalf("record of attempt 2 = %+v", o.Calls[2])
	}
}

func TestCallRecordShowsWhatWasSent(t *testing.T) {
	w := queue(t, "w", work("a"))
	l := queue(t, "l", accept())
	tm := team(w, l)
	tm.Workers[0].Effort = "low"
	tm.Hooks.Before = func(_ context.Context, info CallInfo, c *modelcall.Call) error {
		if info.Role == RoleWorker {
			c.Effort, c.WorkDir = "high", "/copy"
		}
		return nil
	}
	o, err := tm.Run(context.Background(), Brief{Instructions: "x", WorkDir: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	wr, lr := o.Calls[0], o.Calls[1]
	if wr.Adapter != "w" || wr.Model != "small" || wr.Effort != "high" || wr.WorkDir != "/copy" {
		t.Fatalf("worker record = %+v", wr)
	}
	if lr.Adapter != "l" || lr.Model != "big" || lr.Effort != "" || lr.WorkDir != "/repo" {
		t.Fatalf("lead record = %+v", lr)
	}
}

func TestLeadStepsRejectsStepWork(t *testing.T) {
	tm := team(queue(t, "w"), queue(t, "l"))
	tm.Lead.Steps = map[Step]Settings{StepWork: {Effort: "high"}}
	if _, err := tm.Run(context.Background(), brief); err == nil {
		t.Fatal("a lead setting for StepWork was accepted")
	}
}
