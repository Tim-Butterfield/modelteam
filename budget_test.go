package modelteam

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Tim-Butterfield/modelcall"
	"github.com/Tim-Butterfield/modelcall/modelcalltest"
)

func costly(s step, usd float64, tokens int64) step {
	s.resp.Usage = modelcall.Usage{
		CostUSD: usd, HasCost: true,
		InputTokens: tokens, HasInputTokens: true, OutputTokens: 0, HasOutputTokens: true,
	}
	return s
}

func TestBudgetCalls(t *testing.T) {
	tm := team(queue(t, "w", work("draft")), queue(t, "l", reject("no")))
	tm.Budget.Calls = 2
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "lead takeover, attempt 1") {
		t.Fatalf("err = %v", err)
	}
	if len(o.Calls) != 2 || o.Escalation() == nil || o.Output != nil {
		t.Fatalf("outcome = %+v", o)
	}

	// A budget refusal of a worker call halts; it does not escalate.
	tm = team(queue(t, "w2", work("a"), work("b")), queue(t, "l2", reject("no")))
	tm.Workers[0].Attempts = 2
	tm.Budget.Calls = 2
	o, err = tm.Run(context.Background(), brief)
	if !errors.Is(err, ErrBudget) || len(o.Escalations) != 0 {
		t.Fatalf("err = %v, escalations %+v", err, o.Escalations)
	}
}

func TestBudgetCostAndTokens(t *testing.T) {
	// The worker reports $0.60, the check $0.50: the takeover is refused once $1 is spent.
	tm := team(queue(t, "w", costly(work("draft"), 0.6, 10)), queue(t, "l", costly(reject("no"), 0.5, 10)))
	tm.Budget.USD = 1
	if _, err := tm.Run(context.Background(), brief); !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "$1.1000 spent") {
		t.Fatalf("err = %v", err)
	}

	// An estimate counts toward the limit.
	tm = team(queue(t, "w2", work("draft")), queue(t, "l2", reject("no")))
	tm.Budget.USD = 1
	tm.Price = func(CallInfo, modelcall.Result) (float64, bool) { return 2, true }
	if _, err := tm.Run(context.Background(), brief); !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "$2.0000 spent") {
		t.Fatalf("estimate: err = %v", err)
	}

	tm = team(queue(t, "w3", costly(work("draft"), 0, 70)), queue(t, "l3", costly(reject("no"), 0, 40)))
	tm.Budget.Tokens = 100
	if _, err := tm.Run(context.Background(), brief); !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "110 tokens") {
		t.Fatalf("tokens: err = %v", err)
	}
}

func TestBudgetUnknownFigures(t *testing.T) {
	// A CLI worker reports nothing, so a cost limit cannot be enforced: the run stops before the check.
	tm := team(queue(t, "w", work("a haiku")), queue(t, "l"))
	tm.Budget.USD = 1
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "cannot be enforced") || len(o.Calls) != 1 {
		t.Fatalf("err = %v, calls %q", err, steps(o))
	}

	tm = team(queue(t, "w2", work("a haiku")), queue(t, "l2"))
	tm.Budget.Tokens = 1000
	if _, err := tm.Run(context.Background(), brief); !errors.Is(err, ErrBudget) {
		t.Fatalf("tokens: err = %v", err)
	}

	// AllowUnknown counts the missing figures as zero.
	tm = team(queue(t, "w3", work("a haiku")), queue(t, "l3", accept()))
	tm.Budget = Budget{USD: 1, Tokens: 1000, AllowUnknown: true}
	if _, err := tm.Run(context.Background(), brief); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetCoversAWholeDo(t *testing.T) {
	tm := team(queue(t, "w", work("the docs")), queue(t, "l", plan("one")))
	tm.Budget.Calls = 2
	got, err := tm.Do(context.Background(), goal)
	if !errors.Is(err, ErrBudget) || !strings.Contains(err.Error(), "brief 1: lead check") {
		t.Fatalf("err = %v", err)
	}
	if s := strings.Join(workSteps(got), "|"); s != "lead plan|brief 1: worker work, attempt 1" {
		t.Fatalf("calls = %s", s)
	}
}

func TestBudgetValidate(t *testing.T) {
	for _, b := range []Budget{{Calls: -1}, {Tokens: -1}, {USD: -0.5}} {
		tm := team(queue(t, "w"), queue(t, "l"))
		tm.Budget = b
		if _, err := tm.Run(context.Background(), brief); err == nil {
			t.Errorf("budget %+v accepted", b)
		}
	}
	tm := team(queue(t, "w"), queue(t, "l"))
	tm.LeadReserve = -time.Second
	if _, err := tm.Run(context.Background(), brief); err == nil {
		t.Error("negative LeadReserve accepted")
	}
}

// hang is an adapter whose calls run until their context ends, as a stuck executor's would.
func hang(name string) *modelcalltest.Adapter {
	return &modelcalltest.Adapter{AdapterName: name, Respond: func(ctx context.Context, _ modelcall.Call) (modelcalltest.Response, error) {
		<-ctx.Done()
		return modelcalltest.Response{ExitCode: modelcall.ExitCodeTimeout, Signal: modelcall.SignalTimeout}, fmt.Errorf("killed: %w", ctx.Err())
	}}
}

func TestWorkerTimeoutSetting(t *testing.T) {
	tm := team(hang("w"), queue(t, "l", lead("done")))
	tm.Workers[0].PerAttempt = []Settings{{Timeout: 20 * time.Millisecond}}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "done" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	if e := o.Escalation(); e == nil || e.Reason != ReasonTimeout {
		t.Fatalf("escalation = %+v", e)
	}
	if d := o.Calls[0].Duration; d < 20*time.Millisecond {
		t.Fatalf("worker call took %s, want at least its timeout", d)
	}
	if s := o.Spend(RoleWorker); s.CallTime != o.Calls[0].Duration {
		t.Fatalf("worker call time = %s", s.CallTime)
	}
}

func TestLeadTimeoutIsAnError(t *testing.T) {
	tm := team(queue(t, "w", work("a haiku")), hang("l"))
	tm.Lead.Steps = map[Step]Settings{StepCheck: {Timeout: 20 * time.Millisecond}}
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, context.DeadlineExceeded) || len(o.Escalations) != 0 {
		t.Fatalf("err = %v, escalations %+v", err, o.Escalations)
	}
}

func TestLeadReserve(t *testing.T) {
	// The worker hangs; the reserve stops it in time for the lead, skipping tier 2.
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	l := queue(t, "l", lead("done"))
	tm := tiers(l, hang("w1"), queue(t, "w2"))
	tm.LeadReserve = 300 * time.Millisecond
	o, err := tm.Run(ctx, brief)
	if err != nil || string(o.Output) != "done" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	if e := o.Escalation(); e == nil || e.Reason != ReasonTimeout || e.Tier != 1 {
		t.Fatalf("escalations = %+v", o.Escalations)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead takeover, attempt 1")

	// With no more than the reserve left, no worker call starts at all.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	tm = team(queue(t, "w3"), queue(t, "l3", lead("done")))
	tm.LeadReserve = time.Second
	o, err = tm.Run(ctx2, brief)
	if err != nil || o.By != RoleLead {
		t.Fatalf("err = %v, by %s", err, o.By)
	}
	if e := o.Escalation(); e == nil || e.Reason != ReasonTimeout || e.Attempts != 0 {
		t.Fatalf("escalation = %+v", e)
	}
}
