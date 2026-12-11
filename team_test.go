package modelteam

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/Tim-Butterfield/modelcall"
	"github.com/Tim-Butterfield/modelcall/modelcalltest"
)

type step struct {
	resp modelcalltest.Response
	err  error
}

// queue returns a scripted adapter that answers each call with the next step and fails the test when
// it is called more times than scripted.
func queue(t *testing.T, name string, steps ...step) *modelcalltest.Adapter {
	t.Helper()
	i := 0
	return &modelcalltest.Adapter{AdapterName: name, Respond: func(context.Context, modelcall.Call) (modelcalltest.Response, error) {
		if i >= len(steps) {
			t.Errorf("%s: unexpected call %d", name, i+1)
			return modelcalltest.Response{}, errors.New("unscripted call")
		}
		s := steps[i]
		i++
		return s.resp, s.err
	}}
}

// served scripts proving evidence that model served the call.
func served(model string, stdout string) modelcalltest.Response {
	return modelcalltest.Response{
		Stdout: []byte(stdout),
		Observation: modelcall.Observation{
			Evidence: modelcall.EvidenceProving, Candidates: []modelcall.Candidate{{Model: model}}, Source: "test",
		},
	}
}

func work(stdout string) step { return step{resp: served("small", stdout)} }
func lead(stdout string) step { return step{resp: served("big", stdout)} }
func accept() step            { return lead(`{"accept": true, "feedback": ""}`) }
func reject(feedback string) step {
	return lead(fmt.Sprintf(`{"accept": false, "feedback": %q}`, feedback))
}
func exit(code int, s modelcall.Signal) step {
	r := served("small", "")
	r.ExitCode, r.Signal = code, s
	return step{resp: r}
}

func team(w, l *modelcalltest.Adapter) Team {
	return Team{Workers: []Worker{{Adapter: w, Model: "small"}}, Lead: Lead{Adapter: l, Model: "big"}}
}

var brief = Brief{Instructions: "Write a haiku about Go.", Criteria: "Three lines, 5-7-5."}

func steps(o Outcome) []string {
	var s []string
	for _, c := range o.Calls {
		s = append(s, c.Info.String())
	}
	return s
}

func wantSteps(t *testing.T, o Outcome, want ...string) {
	t.Helper()
	if got := steps(o); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestWorkerAccepted(t *testing.T) {
	w := queue(t, "w", work("a haiku"))
	l := queue(t, "l", accept())
	o, err := team(w, l).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if string(o.Output) != "a haiku" || o.By != RoleWorker || o.Escalation() != nil {
		t.Fatalf("outcome = %q by %s, escalation %v", o.Output, o.By, o.Escalation())
	}
	wantSteps(t, o, "worker work, attempt 1", "lead check, attempt 1")
	if !o.Result.Identity.Verified() {
		t.Fatalf("producing call identity = %s, want verified", o.Result.Identity.Status())
	}
	wp := w.Calls()[0].Prompt
	if !strings.Contains(wp, brief.Instructions) || !strings.Contains(wp, brief.Criteria) {
		t.Fatalf("worker prompt lacks the brief:\n%s", wp)
	}
	cp := l.Calls()[0].Prompt
	if !strings.Contains(cp, "a haiku") || !strings.Contains(cp, brief.Criteria) {
		t.Fatalf("check prompt lacks the result or criteria:\n%s", cp)
	}
}

func TestRetryWithFeedbackThenAccept(t *testing.T) {
	w := queue(t, "w", work("draft"), work("better"))
	l := queue(t, "l", reject("count the syllables"), accept())
	tm := team(w, l)
	tm.Workers[0].Attempts = 2
	o, err := tm.Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if string(o.Output) != "better" || o.By != RoleWorker || o.Escalation() != nil {
		t.Fatalf("outcome = %q by %s, escalation %v", o.Output, o.By, o.Escalation())
	}
	wantSteps(t, o, "worker work, attempt 1", "lead check, attempt 1", "worker work, attempt 2", "lead check, attempt 2")
	if p := w.Calls()[1].Prompt; !strings.Contains(p, "count the syllables") {
		t.Fatalf("retry prompt lacks the feedback:\n%s", p)
	}
}

func TestRejectedEscalates(t *testing.T) {
	w := queue(t, "w", work("draft"))
	l := queue(t, "l", reject("wrong form"), lead("the lead's haiku"))
	o, err := team(w, l).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if string(o.Output) != "the lead's haiku" || o.By != RoleLead {
		t.Fatalf("outcome = %q by %s", o.Output, o.By)
	}
	e := o.Escalation()
	if e == nil || e.Reason != ReasonRejected || e.Attempts != 1 || e.Feedback != "wrong form" {
		t.Fatalf("escalation = %+v", e)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead check, attempt 1", "lead takeover, attempt 1")
	tp := l.Calls()[1].Prompt
	for _, s := range []string{brief.Instructions, "draft", "wrong form"} {
		if !strings.Contains(tp, s) {
			t.Fatalf("takeover prompt lacks %q:\n%s", s, tp)
		}
	}
}

func TestExitEscalatesWithoutRetryOrCheck(t *testing.T) {
	w := queue(t, "w", exit(1, modelcall.SignalQuotaExhausted))
	l := queue(t, "l", lead("done"))
	tm := team(w, l)
	tm.Workers[0].Attempts = 3
	o, err := tm.Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	e := o.Escalation()
	if e == nil || e.Reason != ReasonExit || e.ExitCode != 1 || e.Signal != modelcall.SignalQuotaExhausted {
		t.Fatalf("escalation = %+v", e)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead takeover, attempt 1")
	if strings.Contains(l.Calls()[0].Prompt, "REJECTED ATTEMPT") {
		t.Fatal("takeover after an exit shows a rejected attempt")
	}
}

func TestWorkerTimeoutEscalates(t *testing.T) {
	w := queue(t, "w", step{
		resp: modelcalltest.Response{ExitCode: modelcall.ExitCodeTimeout, Signal: modelcall.SignalTimeout},
		err:  fmt.Errorf("call timed out: %w", context.DeadlineExceeded),
	})
	l := queue(t, "l", lead("done"))
	o, err := team(w, l).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if e := o.Escalation(); e == nil || e.Reason != ReasonTimeout || e.Signal != modelcall.SignalTimeout {
		t.Fatalf("escalation = %+v", e)
	}
}

func TestCallerDeadlineDoesNotEscalate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w := &modelcalltest.Adapter{Respond: func(context.Context, modelcall.Call) (modelcalltest.Response, error) {
		cancel()
		return modelcalltest.Response{}, fmt.Errorf("killed: %w", context.DeadlineExceeded)
	}}
	l := queue(t, "l")
	o, err := team(w, l).Run(ctx, brief)
	if !errors.Is(err, context.DeadlineExceeded) || o.Escalation() != nil {
		t.Fatalf("err = %v, escalation %v", err, o.Escalation())
	}
}

func TestOtherWorkerErrorDoesNotEscalate(t *testing.T) {
	w := queue(t, "w", step{err: fmt.Errorf("no such model: %w", modelcall.ErrModelUnavailable)})
	l := queue(t, "l")
	o, err := team(w, l).Run(context.Background(), brief)
	if !errors.Is(err, modelcall.ErrModelUnavailable) || o.Escalation() != nil {
		t.Fatalf("err = %v, escalation %v", err, o.Escalation())
	}
}

func TestWorkerMismatchIsAnErrorNotAnEscalation(t *testing.T) {
	w := queue(t, "w", step{resp: served("other", "a haiku")})
	l := queue(t, "l")
	var afterErr error
	tm := team(w, l)
	tm.Hooks.After = func(_ context.Context, _ CallInfo, _ modelcall.Result, err error) error {
		afterErr = err
		return nil
	}
	o, err := tm.Run(context.Background(), brief)
	var me *modelcall.MismatchError
	if !errors.As(err, &me) || o.Escalation() != nil || o.Output != nil {
		t.Fatalf("err = %v, escalation %v, output %q", err, o.Escalation(), o.Output)
	}
	if !errors.Is(afterErr, modelcall.ErrMismatch) {
		t.Fatalf("After hook saw %v, want the mismatch", afterErr)
	}
	if len(o.Calls) != 1 {
		t.Fatalf("calls = %q, want only the worker's", steps(o))
	}
}

func TestLeadMismatchIsAnError(t *testing.T) {
	w := queue(t, "w", work("a haiku"))
	l := queue(t, "l", step{resp: served("other", `{"accept": true}`)})
	_, err := team(w, l).Run(context.Background(), brief)
	if !errors.Is(err, modelcall.ErrMismatch) {
		t.Fatalf("err = %v, want a mismatch", err)
	}
}

func TestMismatchSurvivesAfterHookError(t *testing.T) {
	w := queue(t, "w", step{resp: served("other", "x")})
	tm := team(w, queue(t, "l"))
	hookErr := errors.New("audit failed")
	tm.Hooks.After = func(context.Context, CallInfo, modelcall.Result, error) error { return hookErr }
	_, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, hookErr) || !errors.Is(err, modelcall.ErrMismatch) {
		t.Fatalf("err = %v, want both the hook error and the mismatch", err)
	}
}

func TestAfterHookHaltsOnTimeoutInsteadOfEscalating(t *testing.T) {
	w := queue(t, "w", step{err: fmt.Errorf("timed out: %w", context.DeadlineExceeded)})
	tm := team(w, queue(t, "l"))
	hookErr := errors.New("stop")
	tm.Hooks.After = func(context.Context, CallInfo, modelcall.Result, error) error { return hookErr }
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, hookErr) || o.Escalation() != nil {
		t.Fatalf("err = %v, escalation %v", err, o.Escalation())
	}
}

func TestLeadExitIsAnError(t *testing.T) {
	w := queue(t, "w", work("a haiku"))
	r := served("big", "")
	r.ExitCode, r.Signal = 1, modelcall.SignalLoginRequired
	l := queue(t, "l", step{resp: r})
	_, err := team(w, l).Run(context.Background(), brief)
	if !errors.Is(err, ErrLeadFailed) || !strings.Contains(err.Error(), "login_required") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnreadableVerdictIsAnError(t *testing.T) {
	w := queue(t, "w", work("a haiku"))
	l := queue(t, "l", lead("Looks good to me."), lead("Still fine."))
	o, err := team(w, l).Run(context.Background(), brief)
	if !errors.Is(err, ErrVerdict) || !strings.Contains(err.Error(), "re-ask") {
		t.Fatalf("err = %v, want ErrVerdict after the re-ask", err)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead check, attempt 1", "lead check, attempt 1, re-ask")
	if p := l.Calls()[1].Prompt; !strings.Contains(p, "could not be read") || !strings.Contains(p, "a haiku") {
		t.Fatalf("re-ask prompt:\n%s", p)
	}
}

func TestReaskRecoversAVerdict(t *testing.T) {
	w := queue(t, "w", work("a haiku"))
	l := queue(t, "l", lead("Looks good to me."), accept())
	o, err := team(w, l).Run(context.Background(), brief)
	if err != nil || string(o.Output) != "a haiku" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	wantSteps(t, o, "worker work, attempt 1", "lead check, attempt 1", "lead check, attempt 1, re-ask")
}

func TestBeforeHookChangesAndRefusesCalls(t *testing.T) {
	w := queue(t, "w", work("a haiku"))
	l := queue(t, "l", accept())
	tm := team(w, l)
	var seen []string
	tm.Hooks.Before = func(_ context.Context, info CallInfo, c *modelcall.Call) error {
		seen = append(seen, info.String())
		c.WorkDir = "/isolated/" + info.Role.String()
		return nil
	}
	if _, err := tm.Run(context.Background(), Brief{Instructions: "x", WorkDir: "/repo"}); err != nil {
		t.Fatal(err)
	}
	if got := w.Calls()[0].WorkDir; got != "/isolated/worker" {
		t.Fatalf("worker WorkDir = %q", got)
	}
	if got := l.Calls()[0].WorkDir; got != "/isolated/lead" {
		t.Fatalf("lead WorkDir = %q", got)
	}
	if len(seen) != 2 {
		t.Fatalf("Before saw %q", seen)
	}

	refused := errors.New("outside the allowed roots")
	tm = team(queue(t, "w2"), queue(t, "l2"))
	tm.Hooks.Before = func(context.Context, CallInfo, *modelcall.Call) error { return refused }
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, refused) || len(o.Calls) != 0 {
		t.Fatalf("err = %v, calls %q", err, steps(o))
	}
}

func TestOnEscalateRefusal(t *testing.T) {
	w := queue(t, "w", exit(1, ""))
	l := queue(t, "l")
	tm := team(w, l)
	refused := errors.New("over budget")
	tm.Hooks.OnEscalate = func(_ context.Context, e Escalation) error {
		if e.Reason != ReasonExit {
			t.Errorf("OnEscalate saw %s", e.Reason)
		}
		return refused
	}
	o, err := tm.Run(context.Background(), brief)
	if !errors.Is(err, refused) || o.Escalation() == nil || o.Escalation().Reason != ReasonExit {
		t.Fatalf("err = %v, escalation %v", err, o.Escalation())
	}
}

func TestCustomCheck(t *testing.T) {
	w := queue(t, "w", work("one"), work("two"))
	l := queue(t, "l")
	tm := team(w, l)
	tm.Workers[0].Attempts = 2
	tm.Check = func(_ context.Context, _ Brief, out []byte) (Verdict, error) {
		return Verdict{Accept: string(out) == "two", Feedback: "not yet"}, nil
	}
	o, err := tm.Run(context.Background(), brief)
	if err != nil || string(o.Output) != "two" {
		t.Fatalf("err = %v, output %q", err, o.Output)
	}
	wantSteps(t, o, "worker work, attempt 1", "worker work, attempt 2")

	checkErr := errors.New("checker down")
	tm = team(queue(t, "w2", work("x")), queue(t, "l2"))
	tm.Check = func(context.Context, Brief, []byte) (Verdict, error) { return Verdict{}, checkErr }
	if _, err := tm.Run(context.Background(), brief); !errors.Is(err, checkErr) {
		t.Fatalf("err = %v", err)
	}
}

func TestSpendKeepsUnreportedApart(t *testing.T) {
	wr := served("small", "a haiku") // a CLI worker that reports nothing
	lr := served("big", `{"accept": true}`)
	lr.Usage = modelcall.Usage{CostUSD: 0.02, HasCost: true, OutputTokens: 9, HasOutputTokens: true}
	w := queue(t, "w", step{resp: wr})
	l := queue(t, "l", step{resp: lr})
	o, err := team(w, l).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	all := o.Spend()
	if all.Calls != 2 || all.CostReported != 1 || all.CostUSD != 0.02 || all.CostKnown() {
		t.Fatalf("total spend = %+v", all)
	}
	if ls := o.Spend(RoleLead); !ls.CostKnown() || ls.OutputTokens != 9 {
		t.Fatalf("lead spend = %+v", ls)
	}
	if ws := o.Spend(RoleWorker); ws.Calls != 1 || ws.CostKnown() {
		t.Fatalf("worker spend = %+v", ws)
	}
}

func TestSpendMixedProviders(t *testing.T) {
	// The worker reports nothing (a CLI), the check call reports tokens only, and the takeover call
	// reports cost and tokens (a hosted API).
	wr := served("small", "draft")
	cr := served("big", `{"accept": false, "feedback": "redo"}`)
	cr.Usage = modelcall.Usage{InputTokens: 100, HasInputTokens: true, OutputTokens: 10, HasOutputTokens: true}
	tr := served("big", "final")
	tr.Usage = modelcall.Usage{
		CostUSD: 0.05, HasCost: true, InputTokens: 200, HasInputTokens: true, OutputTokens: 50, HasOutputTokens: true,
	}
	o, err := team(queue(t, "w", step{resp: wr}), queue(t, "l", step{resp: cr}, step{resp: tr})).Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	want := Spend{
		Calls: 3, CostUSD: 0.05, CostReported: 1,
		InputTokens: 300, InputReported: 2, OutputTokens: 60, OutputReported: 2,
	}
	all := o.Spend()
	all.CallTime = 0
	if all != want || all.CostKnown() || all.InputKnown() || all.OutputKnown() {
		t.Fatalf("total spend = %+v, want %+v, none complete", all, want)
	}
	ls := o.Spend(RoleLead)
	if ls.Calls != 2 || ls.CostReported != 1 || ls.CostKnown() || !ls.InputKnown() || !ls.OutputKnown() {
		t.Fatalf("lead spend = %+v: want tokens complete and cost not", ls)
	}
	ws := o.Spend(RoleWorker)
	ws.CallTime = 0
	if ws != (Spend{Calls: 1}) || ws.CostKnown() {
		t.Fatalf("worker spend = %+v, want one call reporting nothing", ws)
	}
}

func TestPriceEstimatesOnlyUnreportedCost(t *testing.T) {
	// Worker: reports nothing, so Price cannot estimate it. Check: tokens only, so it is estimated.
	// Takeover: reports its own cost, so Price is never asked.
	wr := served("small", "draft")
	cr := served("big", `{"accept": false, "feedback": "redo"}`)
	cr.Usage = modelcall.Usage{InputTokens: 1000, HasInputTokens: true, OutputTokens: 100, HasOutputTokens: true}
	tr := served("big", "final")
	tr.Usage = modelcall.Usage{CostUSD: 0.05, HasCost: true, OutputTokens: 50, HasOutputTokens: true}
	tm := team(queue(t, "w", step{resp: wr}), queue(t, "l", step{resp: cr}, step{resp: tr}))
	var asked []string
	tm.Price = func(info CallInfo, res modelcall.Result) (float64, bool) {
		asked = append(asked, info.String())
		u := res.Usage
		if res.Identity.Served() != "big" || !u.HasInputTokens || !u.HasOutputTokens {
			return 0, false
		}
		return float64(u.InputTokens)*3e-6 + float64(u.OutputTokens)*15e-6, true
	}
	o, err := tm.Run(context.Background(), brief)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(asked, "|") != "worker work, attempt 1|lead check, attempt 1" {
		t.Fatalf("Price asked for %q, want the two calls without a reported cost", asked)
	}
	if c := o.Calls[1]; !c.HasEstimate || math.Abs(c.EstimatedUSD-0.0045) > 1e-12 {
		t.Fatalf("check call estimate = %v, %v", c.EstimatedUSD, c.HasEstimate)
	}
	if o.Calls[0].HasEstimate || o.Calls[2].HasEstimate {
		t.Fatal("estimated a call that Price refused or that reported its own cost")
	}
	all := o.Spend()
	if all.CostUSD != 0.05 || all.CostReported != 1 || all.Estimated != 1 || math.Abs(all.EstimatedUSD-0.0045) > 1e-12 {
		t.Fatalf("spend = %+v: reported and estimated cost must stay apart", all)
	}
	if all.CostKnown() || all.CostCovered() {
		t.Fatalf("spend = %+v: the worker call has neither a cost nor an estimate", all)
	}
	if ls := o.Spend(RoleLead); !ls.CostCovered() || ls.CostKnown() {
		t.Fatalf("lead spend = %+v: covered by an estimate, not fully reported", ls)
	}
}

func TestPriceInvalidEstimatesAreIgnored(t *testing.T) {
	for _, usd := range []float64{-1, math.NaN(), math.Inf(1)} {
		tm := team(queue(t, "w", work("a haiku")), queue(t, "l", accept()))
		tm.Price = func(CallInfo, modelcall.Result) (float64, bool) { return usd, true }
		o, err := tm.Run(context.Background(), brief)
		if err != nil {
			t.Fatal(err)
		}
		if s := o.Spend(); s.Estimated != 0 || s.EstimatedUSD != 0 {
			t.Fatalf("estimate %v was kept: %+v", usd, s)
		}
	}
}

func TestValidate(t *testing.T) {
	a := queue(t, "a")
	for name, tc := range map[string]struct {
		t Team
		b Brief
	}{
		"no lead":           {Team{Workers: []Worker{{Adapter: a}}}, brief},
		"no worker":         {Team{Lead: Lead{Adapter: a}}, brief},
		"nil worker":        {Team{Lead: Lead{Adapter: a}, Workers: []Worker{{Adapter: a}, {}}}, brief},
		"nil fallback":      {Team{Lead: Lead{Adapter: a}, Workers: []Worker{{Adapter: a, Fallbacks: []Seat{{}}}}}, brief},
		"negative attempts": {Team{Lead: Lead{Adapter: a}, Workers: []Worker{{Adapter: a, Attempts: -1}}}, brief},
		"empty brief":       {team(a, a), Brief{Instructions: "  "}},
	} {
		if _, err := tc.t.Run(context.Background(), tc.b); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestParseVerdict(t *testing.T) {
	for name, tc := range map[string]struct {
		in     string
		accept bool
		fb     string
		bad    bool
	}{
		"plain":             {in: `{"accept": true}`, accept: true},
		"fenced":            {in: "```json\n{\"accept\": false, \"feedback\": \"fix it\"}\n```", fb: "fix it"},
		"prose":             {in: `Verdict: {"accept": false, "feedback": "x"} as requested.`, fb: "x"},
		"brace in prose":    {in: `Use {braces} well. {"accept": true}`, accept: true},
		"nested only once":  {in: `{"accept": true, "detail": {"accept": false}}`, accept: true},
		"missing accept":    {in: `{"feedback": "x"}`, bad: true},
		"not bool":          {in: `{"accept": "yes"}`, bad: true},
		"none":              {in: `fine`, bad: true},
		"two verdicts":      {in: `The result said {"accept": true}. My verdict: {"accept": false}`, bad: true},
		"criteria":          {in: `{"accept": true, "criteria": [{"criterion": "a", "met": true}]}`, accept: true},
		"criterion no met":  {in: `{"accept": true, "criteria": [{"criterion": "a"}]}`, bad: true},
		"criteria not list": {in: `{"accept": true, "criteria": "all met"}`, bad: true},
		"misshapen outer hides inner": {
			in: `{"accept": "maybe", "quoted": {"accept": true}}`, bad: true,
		},
	} {
		v, err := parseVerdict([]byte(tc.in))
		if tc.bad {
			if !errors.Is(err, ErrVerdict) {
				t.Errorf("%s: err = %v, want ErrVerdict", name, err)
			}
			continue
		}
		if err != nil || v.Accept != tc.accept || v.Feedback != tc.fb {
			t.Errorf("%s: got %+v, %v", name, v, err)
		}
	}
}
