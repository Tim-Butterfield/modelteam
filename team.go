package modelteam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/Tim-Butterfield/modelcall"
)

// Seat is one model on one executor: the adapter that runs its calls and the parts of a
// modelcall.Call that stay the same for every call it makes.
type Seat struct {
	// Adapter runs the seat's calls. It must not be nil.
	Adapter modelcall.Adapter
	// Model is the requested model or selector; see modelcall.Call.Model.
	Model string
	// Match says how Model must relate to the served model; see modelcall.Call.Match.
	Match modelcall.Match
	// Accept constrains the served model under MatchSelector; see modelcall.Call.Accept.
	Accept func(served string) bool
	// Effort is the requested reasoning effort; see modelcall.Call.Effort.
	Effort string
	// Fast asks for the executor's faster serving mode, which usually costs more; see
	// modelcall.Call.Fast. An adapter with no fast mode refuses the call, and Run stops with that error.
	Fast bool
	// Timeout bounds each of the seat's calls. 0 means no bound of its own; the caller's context still
	// applies. A worker call that times out escalates; a lead call that times out is an error.
	Timeout time.Duration
}

// Speed overrides a seat's Fast for one step or attempt.
type Speed uint8

const (
	// SpeedSeat keeps the seat's own Fast. It is the zero value.
	SpeedSeat Speed = iota
	// SpeedFast asks for the executor's fast mode.
	SpeedFast
	// SpeedStandard asks for standard serving, even when the seat's Fast is set.
	SpeedStandard
)

// Settings are the call settings that may change from one step or attempt to the next. A zero field
// keeps the seat's own value.
type Settings struct {
	// Effort replaces the seat's Effort when not empty. modelcall passes it to the executor as a request;
	// no executor confirms the effort it used, and some refuse any effort at all.
	Effort string
	// Speed replaces the seat's Fast unless it is SpeedSeat.
	Speed Speed
	// Timeout replaces the seat's Timeout when not zero.
	Timeout time.Duration
}

func (s Seat) with(o Settings) Seat {
	if o.Effort != "" {
		s.Effort = o.Effort
	}
	switch o.Speed {
	case SpeedFast:
		s.Fast = true
	case SpeedStandard:
		s.Fast = false
	}
	if o.Timeout != 0 {
		s.Timeout = o.Timeout
	}
	return s
}

// Lead is the stronger model: it plans, checks worker results and does the work itself on an
// escalation. Its first seven fields are those of [Seat].
type Lead struct {
	Adapter modelcall.Adapter
	Model   string
	Match   modelcall.Match
	Accept  func(served string) bool
	Effort  string
	Fast    bool
	Timeout time.Duration
	// Steps changes the lead's settings for one kind of call, such as a low effort for StepCheck and a
	// high one for StepTakeover: any of StepCheck, StepTakeover, StepPlan, StepMerge, StepReview and
	// StepDirect. A step with no entry keeps the fields above, and a re-ask uses its step's entry.
	// StepWork is not a lead step and may not have an entry.
	Steps map[Step]Settings
}

func (l Lead) seat(step Step) Seat {
	return Seat{
		Adapter: l.Adapter, Model: l.Model, Match: l.Match, Accept: l.Accept,
		Effort: l.Effort, Fast: l.Fast, Timeout: l.Timeout,
	}.with(l.Steps[step])
}

// Worker is one tier of cheaper model that does the work before the lead. Its first seven fields are
// those of [Seat].
type Worker struct {
	Adapter modelcall.Adapter
	Model   string
	Match   modelcall.Match
	Accept  func(served string) bool
	Effort  string
	Fast    bool
	Timeout time.Duration
	// Attempts is the most attempts this worker makes at a brief before a rejection moves the work on.
	// 0 means 1.
	Attempts int
	// PerAttempt changes the worker's settings for successive attempts at a brief: PerAttempt[0] for
	// the first, PerAttempt[1] for the second, and the last entry for every attempt after it. A rising
	// effort makes each retry a stronger try before the work moves on.
	PerAttempt []Settings
	// Fallbacks stand in for this worker, in order, when its model cannot be had: the call fails with
	// modelcall.ErrModelUnavailable, or exits with SignalQuotaExhausted, SignalRateLimited,
	// SignalOverloaded or SignalModelInvalid. Another exit, such as SignalContextTooLong, moves the work
	// on to the next tier or the lead, which may have a larger context window. The attempt is made
	// again on the next fallback, which then serves the rest of this worker's attempts at the brief
	// with its own settings; PerAttempt does not apply to it. With no fallback left, an exit moves the
	// work on and an unavailable model is an error, as without fallbacks. Nothing falls back after a
	// wrong-model proof: that is an error.
	Fallbacks []Seat
}

func (w Worker) seat(fallback, attempt int) Seat {
	if fallback > 0 {
		return w.Fallbacks[fallback-1]
	}
	s := Seat{
		Adapter: w.Adapter, Model: w.Model, Match: w.Match, Accept: w.Accept,
		Effort: w.Effort, Fast: w.Fast, Timeout: w.Timeout,
	}
	if n := len(w.PerAttempt); n > 0 {
		s = s.with(w.PerAttempt[min(attempt, n)-1])
	}
	return s
}

// Brief is one piece of work for a team.
type Brief struct {
	// Instructions is the work, as the worker receives it. It must not be empty or only whitespace.
	Instructions string
	// Criteria says what an acceptable result must satisfy. The lead checks worker results against it,
	// and both models see it. Empty means the lead judges against Instructions alone.
	Criteria string
	// WorkDir is the directory every call for this brief runs in; see modelcall.Call.WorkDir. A Before
	// hook may change it for one call.
	WorkDir string
	// LeadOnly has the lead do the brief itself with a StepDirect call, with no worker attempt: for work
	// a worker clearly cannot do. The lead sets it when it plans; the lead's result is not checked
	// unless Team.CheckLead or Team.CheckTakeover is set.
	LeadOnly bool
}

// Role says which seat makes a call.
type Role uint8

const (
	// RoleWorker is the worker seat. It is the zero value.
	RoleWorker Role = iota
	// RoleLead is the lead seat.
	RoleLead
)

// String returns "worker" or "lead".
func (r Role) String() string {
	switch r {
	case RoleWorker:
		return "worker"
	case RoleLead:
		return "lead"
	}
	return fmt.Sprintf("Role(%d)", r)
}

// Step says what a call is for.
type Step uint8

const (
	// StepWork is a worker attempt at the brief. It is the zero value.
	StepWork Step = iota
	// StepCheck is the lead checking one worker attempt.
	StepCheck
	// StepTakeover is the lead doing the brief itself after an escalation.
	StepTakeover
	// StepPlan is the lead writing the briefs for a goal.
	StepPlan
	// StepMerge is the lead combining several briefs' results into one answer for the goal.
	StepMerge
	// StepReview is the lead checking its own takeover, direct or merged answer, when Team.CheckLead is
	// set.
	StepReview
	// StepDirect is the lead doing a LeadOnly brief itself, with no worker attempt.
	StepDirect
)

// String returns "work", "check", "takeover", "plan", "merge", "review" or "direct".
func (s Step) String() string {
	switch s {
	case StepWork:
		return "work"
	case StepCheck:
		return "check"
	case StepTakeover:
		return "takeover"
	case StepPlan:
		return "plan"
	case StepMerge:
		return "merge"
	case StepReview:
		return "review"
	case StepDirect:
		return "direct"
	}
	return fmt.Sprintf("Step(%d)", s)
}

// CallInfo identifies one call within a run.
type CallInfo struct {
	Role Role
	Step Step
	// Tier is the worker tier, counted from 1 in Team.Workers: the tier making a StepWork call, or whose
	// attempt a StepCheck call checks. It is 0 for every other call.
	Tier int
	// Fallback is the worker's fallback making a StepWork call, counted from 1 in Worker.Fallbacks; 0
	// is the worker itself.
	Fallback int
	// Attempt is the worker attempt the call belongs to, counted from 1 within its tier: the attempt
	// itself for StepWork, the attempt being checked for StepCheck, and the number of attempts the tier
	// that escalated to the lead made for StepTakeover. It is 0 for every other step.
	Attempt int
	// Brief is the position of the call's brief in a plan, counted from 1, for a call made by
	// Team.Do. It is 0 for the planning and merging calls and for every call of a Team.Run on its own.
	Brief int
	// Reask marks the second try at a lead call: one whose first reply held no readable verdict or
	// plan, or, under Team.CheckTakeover, a takeover or direct call whose first result was rejected.
	Reask bool
}

// String describes the call, such as "worker work, attempt 1", "worker 2 (fallback 1) work, attempt
// 1", "brief 2: lead check of worker 2, attempt 1" or "lead plan, re-ask". Tier 1 is "worker".
func (i CallInfo) String() string {
	who := i.Role.String()
	if i.Role == RoleWorker && i.Tier > 1 {
		who = fmt.Sprintf("worker %d", i.Tier)
	}
	if i.Fallback > 0 {
		who += fmt.Sprintf(" (fallback %d)", i.Fallback)
	}
	s := fmt.Sprintf("%s %s", who, i.Step)
	if i.Step == StepCheck && i.Tier > 1 {
		s += fmt.Sprintf(" of worker %d", i.Tier)
	}
	if i.Step == StepWork || i.Step == StepCheck || i.Step == StepTakeover {
		s += fmt.Sprintf(", attempt %d", i.Attempt)
	}
	if i.Reask {
		s += ", re-ask"
	}
	if i.Brief > 0 {
		s = fmt.Sprintf("brief %d: %s", i.Brief, s)
	}
	return s
}

// Reason says why work moved on from a worker tier.
type Reason uint8

const (
	// ReasonRejected means the check rejected every one of the tier's attempts.
	ReasonRejected Reason = iota + 1
	// ReasonExit means the worker's executor exited non-zero, and no fallback stood in.
	ReasonExit
	// ReasonTimeout means the worker call's own deadline fired while the caller's context was live, or
	// that only Team.LeadReserve was left of the caller's deadline.
	ReasonTimeout
	// ReasonRepeated means a worker attempt repeated an attempt already rejected, so more attempts were
	// unlikely to help. The repeat is not checked again.
	ReasonRepeated
)

// String returns "rejected", "exit", "timeout" or "repeated".
func (r Reason) String() string {
	switch r {
	case ReasonRepeated:
		return "repeated"
	case ReasonRejected:
		return "rejected"
	case ReasonExit:
		return "exit"
	case ReasonTimeout:
		return "timeout"
	}
	return fmt.Sprintf("Reason(%d)", r)
}

// Escalation records why work moved on from a worker tier: to the next tier, or to the lead.
type Escalation struct {
	Reason Reason
	// Brief is the position of the escalated brief in a plan, as in CallInfo.Brief; 0 outside Do.
	Brief int
	// Tier is the worker tier the work left, counted from 1.
	Tier int
	// Next is the tier the work moved to, or 0 when it moved to the lead.
	Next int
	// Attempts is the number of attempts the tier made before escalating.
	Attempts int
	// ExitCode is the tier's last attempt's exit code.
	ExitCode int
	// Signal is the tier's last attempt's failure signal, when modelcall could classify it.
	Signal modelcall.Signal
	// Feedback is the check's feedback on the last rejected worker attempt, for ReasonRejected and
	// ReasonRepeated, with any criteria it found unmet.
	Feedback string
}

// Verdict is a check's judgement of one result.
type Verdict struct {
	// Accept reports whether the result is good enough to return. A verdict that accepts while marking
	// one of its Criteria unmet counts as a rejection.
	Accept bool
	// Feedback says what must change. The next worker attempt receives it, with the unmet Criteria.
	Feedback string
	// Criteria judges each acceptance criterion on its own, when the check gave such detail. The lead's
	// check gives one entry for each criterion it reads in the brief's Criteria.
	Criteria []CriterionVerdict
}

// CriterionVerdict is a check's judgement of one acceptance criterion.
type CriterionVerdict struct {
	// Criterion names the criterion.
	Criterion string
	Met       bool
	// Note says why the criterion is not met, or anything else the check adds.
	Note string
}

// settled applies the rule that an accept with an unmet criterion is a rejection.
func (v Verdict) settled() Verdict {
	for _, c := range v.Criteria {
		if !c.Met {
			v.Accept = false
		}
	}
	return v
}

// feedback is what the next attempt is told: the verdict's feedback and every unmet criterion.
func (v Verdict) feedback() string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(v.Feedback))
	for _, c := range v.Criteria {
		if c.Met {
			continue
		}
		sb.WriteString("\nNot met: ")
		sb.WriteString(strings.TrimSpace(c.Criterion))
		if n := strings.TrimSpace(c.Note); n != "" {
			sb.WriteString(": ")
			sb.WriteString(n)
		}
	}
	return strings.TrimSpace(sb.String())
}

// Check judges a result against a brief: a worker's, or the lead's own under Team.CheckLead or
// Team.CheckTakeover. An error halts the run.
type Check func(ctx context.Context, b Brief, output []byte) (Verdict, error)

// Hooks carry the caller's policy. Any of them may be nil. An error from any hook halts the run, and
// Run returns it wrapped.
type Hooks struct {
	// Before runs before each call is sent. It may change the call (its WorkDir, say) or refuse it.
	Before func(ctx context.Context, info CallInfo, c *modelcall.Call) error
	// After runs after each call returns, with the call's result and error, including a mismatch. Run
	// returns the call's own error joined to After's, so a mismatch stays visible to errors.Is.
	After func(ctx context.Context, info CallInfo, res modelcall.Result, err error) error
	// OnEscalate runs on every escalation, before the next worker tier or the lead gets the work.
	// Refusing stops the run with the escalation recorded on the Outcome. A LeadOnly brief goes to the
	// lead without an escalation.
	OnEscalate func(ctx context.Context, e Escalation) error
	// OnFallback runs before one of Worker.Fallbacks stands in for a worker whose model could not be
	// had. A fallback is not an escalation, so OnEscalate does not see it; refusing it here stops the
	// run with the fallback recorded on the Outcome, the same way OnEscalate refuses an escalation.
	OnFallback func(ctx context.Context, f Fallback) error
}

// Fallback records one of Worker.Fallbacks standing in for a worker, or for an earlier fallback,
// whose model could not be had.
type Fallback struct {
	// Brief is the position of the brief in a plan, as in CallInfo.Brief; 0 outside Do.
	Brief int
	// Tier is the worker tier, counted from 1.
	Tier int
	// Attempt is the attempt being made again on the fallback.
	Attempt int
	// From is the seat that failed: 0 for the worker itself, else its fallback counted from 1. To is
	// the fallback that stands in, counted from 1.
	From, To int
	// ExitCode and Signal are the failed call's, for a fallback after an exit.
	ExitCode int
	Signal   modelcall.Signal
	// Err is the failed call's error, for a fallback after modelcall.ErrModelUnavailable.
	Err error
}

// Team is a lead and its workers with the rules that join them. A Team holds no state between runs,
// so Run is safe for concurrent use when its adapters, hooks and checks are.
type Team struct {
	Lead Lead
	// Workers are the worker tiers, cheapest first; there must be at least one. Work goes to the first
	// tier and moves to the next on an escalation, and from the last tier to the lead. Feedback on a
	// rejected attempt goes with the work to the next tier.
	Workers []Worker
	// PreCheck is the caller's own check, such as running tests or a linter. It judges every result
	// before Check or the lead does, and a rejection from it is final for that result, so the lead is not
	// paid to find what a test already found. Nil means no pre-check.
	PreCheck Check
	// Check judges results that PreCheck accepted. Nil means the lead checks them with a call of its own.
	Check Check
	// Repair has the lead, on a takeover after rejections, correct the worker's last attempt instead of
	// doing the brief afresh. It is cheaper when the attempt is close, and may keep the attempt's
	// mistakes when it is not. A takeover after an exit or a timeout has no attempt and always starts
	// afresh.
	Repair bool
	// CheckLead has the lead's own results checked as worker results are: a takeover's against its
	// brief and a merged answer against the goal, through PreCheck and then Check or a StepReview lead
	// call. A rejection stops the run with an error wrapping ErrLeadRejected, since there is no one
	// higher to escalate to. It costs a call per lead result when Check is nil, and the lead then judges
	// its own work, so PreCheck or Check gives the more independent check.
	CheckLead bool
	// CheckTakeover checks the lead's takeover and direct (LeadOnly) results through PreCheck and then
	// Check, with no StepReview lead call unless CheckLead is also set, and gives the lead one more try
	// when the check rejects: the same call again, marked Reask, with the rejected result and the
	// feedback added to its prompt. A second rejection stops the run with an error wrapping
	// ErrLeadRejected. A merged answer is not affected; CheckLead alone governs it. Run refuses a team
	// with CheckTakeover set and nothing to check with: no PreCheck, no Check and no CheckLead.
	CheckTakeover bool
	Hooks         Hooks
	// Price estimates the cost of a call whose executor reported none. Nil means no estimates.
	Price Price
	// MaxBriefs is the most briefs the lead may split a goal into when it plans (Plan and Do). 0 means
	// 1: the lead writes one brief for the whole goal.
	MaxBriefs int
	// Prompts replaces the instructions in modelteam's prompts; the zero Prompts keeps them all.
	Prompts Prompts
	// Parallel is the most briefs Do runs at once. 0 or 1 runs them one at a time, in plan order. Above
	// 1, the hooks, checks, Price and adapters are called from several goroutines at once and must be
	// safe for that, and the order of calls between briefs is not fixed; each Outcome still holds its
	// own brief's calls in order.
	Parallel int
	// Budget limits the calls, tokens and cost of a run. The zero Budget sets no limit.
	Budget Budget
	// LeadReserve keeps time for the lead when the caller's context has a deadline: no worker call may
	// run past the deadline less LeadReserve, and once no more than LeadReserve is left, no further
	// worker attempt starts. A tier cut short that way escalates with ReasonTimeout, and any escalation
	// made then, whatever its reason, goes straight to the lead, skipping the remaining tiers. 0 keeps
	// no time back.
	LeadReserve time.Duration
}

// Price estimates the cost of one call, in US dollars, from what the call reported: usually its token
// counts in res.Usage and the model in res.Identity (Served when known, else Requested). It reports
// false when it cannot estimate, such as for a model it has no rate for or a call that reported no
// tokens. Run calls it only for a call that reported no cost, so an estimate never replaces a reported
// cost, and it ignores a negative, infinite or NaN estimate. It must be safe for concurrent use when
// Run is used concurrently.
type Price func(info CallInfo, res modelcall.Result) (usd float64, ok bool)

// CallRecord is one call made during a run.
type CallRecord struct {
	Info CallInfo
	// Adapter is the name of the adapter that ran the call.
	Adapter string
	// Model, Effort, Fast and WorkDir are as the call was sent, after the Before hook: the settings the
	// executor was asked for. Result.Identity says which model served it, and Result.Usage.Speed the
	// speed, where the executor reports it; no executor reports the effort it used.
	Model   string
	Effort  string
	Fast    bool
	WorkDir string
	Result  modelcall.Result
	Err     error
	// Duration is how long the call took, from sending it to its result.
	Duration time.Duration
	// EstimatedUSD is Team.Price's estimate of the call's cost; meaningful only when HasEstimate. A
	// call that reported its own cost is never estimated.
	EstimatedUSD float64
	// HasEstimate reports whether the call's cost was estimated.
	HasEstimate bool
}

// Outcome is the result of one run.
type Outcome struct {
	// Output is the accepted work: the producing call's Payload when it has one, else its Stdout. It is
	// nil when Run returns an error, and never nil, though it may be empty, when Run succeeds.
	Output []byte
	// By is the role whose call produced Output.
	By Role
	// Result is the producing call's full result.
	Result modelcall.Result
	// Escalations is every move of the work from one worker tier to the next or to the lead, in order,
	// including one that OnEscalate refused.
	Escalations []Escalation
	// Fallbacks is every fallback that stood in for a worker, in order, including one that OnFallback
	// refused.
	Fallbacks []Fallback
	// Calls is every call made, in order, including those of a run that stopped with an error.
	Calls []CallRecord
}

// Escalation returns the escalation that moved the work to the lead, or nil when there was none.
func (o Outcome) Escalation() *Escalation {
	if n := len(o.Escalations); n > 0 && o.Escalations[n-1].Next == 0 {
		e := o.Escalations[n-1] // a copy, so changing it leaves the Outcome as it was
		return &e
	}
	return nil
}

// ErrLeadFailed is wrapped by the error Run returns when a lead call's executor exits non-zero.
var ErrLeadFailed = errors.New("modelteam: lead call failed")

// ErrLeadRejected is wrapped by the error returned when the check that Team.CheckLead or
// Team.CheckTakeover sets up rejects the lead's own result for good.
var ErrLeadRejected = errors.New("modelteam: lead result rejected")

// Run does the work in b with the team. It returns an error, with every call made so far in the
// Outcome, when the team or brief is invalid or the run cannot finish: a call error (a mismatch above
// all), a lead exit ([ErrLeadFailed]), an unreadable lead verdict ([ErrVerdict]), a rejected lead
// result ([ErrLeadRejected]), a budget refusal ([ErrBudget]), or an error from a hook or a check.
func (t Team) Run(ctx context.Context, b Brief) (Outcome, error) {
	if err := t.validate(b); err != nil {
		return Outcome{}, err
	}
	return t.run(ctx, &ledger{}, b, 0)
}

// run does one validated brief; index is its position in a plan, or 0 outside Do.
func (t Team) run(ctx context.Context, led *ledger, b Brief, index int) (Outcome, error) {
	r := &run{t: t, led: led, b: b, brief: index}
	err := r.do(ctx)
	if err != nil {
		r.out.Output, r.out.Result = nil, modelcall.Result{}
	}
	return r.out, err
}

func (t Team) validate(b Brief) error {
	switch {
	case t.Lead.Adapter == nil:
		return errors.New("modelteam: invalid team: Lead.Adapter is nil")
	case len(t.Workers) == 0:
		return errors.New("modelteam: invalid team: no Workers")
	case t.MaxBriefs < 0:
		return fmt.Errorf("modelteam: invalid team: MaxBriefs is %d", t.MaxBriefs)
	case t.Parallel < 0:
		return fmt.Errorf("modelteam: invalid team: Parallel is %d", t.Parallel)
	case t.LeadReserve < 0:
		return fmt.Errorf("modelteam: invalid team: LeadReserve is %s", t.LeadReserve)
	case t.CheckTakeover && t.PreCheck == nil && t.Check == nil && !t.CheckLead:
		return errors.New("modelteam: invalid team: CheckTakeover is set but there is no PreCheck, Check or CheckLead to check with")
	case strings.TrimSpace(b.Instructions) == "":
		return errors.New("modelteam: invalid brief: empty Instructions")
	}
	if _, ok := t.Lead.Steps[StepWork]; ok {
		return errors.New("modelteam: invalid team: Lead.Steps has an entry for StepWork, which the lead never makes")
	}
	if err := t.Budget.validate(); err != nil {
		return err
	}
	if t.Lead.Timeout < 0 {
		return fmt.Errorf("modelteam: invalid team: Lead.Timeout is %s", t.Lead.Timeout)
	}
	for step, s := range t.Lead.Steps {
		if step > StepDirect {
			return fmt.Errorf("modelteam: invalid team: Lead.Steps has an entry for unknown %s", step)
		}
		if err := s.validate(fmt.Sprintf("Lead.Steps[%s]", step)); err != nil {
			return err
		}
	}
	for i, w := range t.Workers {
		switch {
		case w.Adapter == nil:
			return fmt.Errorf("modelteam: invalid team: Workers[%d].Adapter is nil", i)
		case w.Attempts < 0:
			return fmt.Errorf("modelteam: invalid team: Workers[%d].Attempts is %d", i, w.Attempts)
		case w.Timeout < 0:
			return fmt.Errorf("modelteam: invalid team: Workers[%d].Timeout is %s", i, w.Timeout)
		}
		for j, s := range w.PerAttempt {
			if err := s.validate(fmt.Sprintf("Workers[%d].PerAttempt[%d]", i, j)); err != nil {
				return err
			}
		}
		for j, f := range w.Fallbacks {
			switch {
			case f.Adapter == nil:
				return fmt.Errorf("modelteam: invalid team: Workers[%d].Fallbacks[%d].Adapter is nil", i, j)
			case f.Timeout < 0:
				return fmt.Errorf("modelteam: invalid team: Workers[%d].Fallbacks[%d].Timeout is %s", i, j, f.Timeout)
			}
		}
	}
	return nil
}

func (s Settings) validate(where string) error {
	switch {
	case s.Timeout < 0:
		return fmt.Errorf("modelteam: invalid team: %s.Timeout is %s", where, s.Timeout)
	case s.Speed > SpeedStandard:
		return fmt.Errorf("modelteam: invalid team: %s.Speed is %d", where, s.Speed)
	}
	return nil
}

type run struct {
	t     Team
	led   *ledger // shared by every run of one Do
	b     Brief
	brief int // the brief's position in a plan, set on every CallInfo; 0 outside Do
	out   Outcome

	feedback string            // the last rejection's feedback, for the next attempt in any tier
	lastOut  []byte            // the last rejected attempt, for the lead's takeover
	rejected map[string]string // each rejected attempt's output, trimmed, to its feedback
}

func (r *run) do(ctx context.Context) error {
	if r.b.LeadOnly {
		info := CallInfo{Role: RoleLead, Step: StepDirect}
		return r.leadResult(ctx, info, r.t.Prompts.resolved().work(r.b, ""))
	}
	r.rejected = map[string]string{}
	for k := range r.t.Workers {
		e, err := r.tier(ctx, k+1)
		if err != nil || e == nil {
			return err
		}
		if k+1 < len(r.t.Workers) && !r.outOfTime(ctx) {
			e.Next = k + 2
		}
		e.Brief = r.brief
		r.out.Escalations = append(r.out.Escalations, *e)
		if h := r.t.Hooks.OnEscalate; h != nil {
			if err := h(ctx, *e); err != nil {
				return &callHalt{fmt.Errorf("modelteam: escalation (%s) from worker tier %d refused: %w", e.Reason, e.Tier, err)}
			}
		}
		if e.Next == 0 {
			return r.takeover(ctx, *e)
		}
	}
	panic("unreachable: the last tier escalates to the lead")
}

// tier makes one worker tier's attempts at the brief. It returns nil and no error when an attempt was
// accepted, and otherwise the escalation that moves the work on.
func (r *run) tier(ctx context.Context, tier int) (*Escalation, error) {
	w := r.t.Workers[tier-1]
	attempts := max(w.Attempts, 1)
	fallback := 0
	for n := 1; n <= attempts; n++ {
		if r.outOfTime(ctx) {
			return &Escalation{Reason: ReasonTimeout, Tier: tier, Attempts: n - 1}, nil
		}
		info := CallInfo{Role: RoleWorker, Step: StepWork, Tier: tier, Attempt: n}
		var res modelcall.Result
		var err error
		for {
			info.Fallback = fallback
			res, err = r.call(ctx, info, w.seat(fallback, n), r.t.Prompts.resolved().work(r.b, r.feedback))
			if fallback == len(w.Fallbacks) || !unavailable(res, err) {
				break
			}
			fb := Fallback{
				Brief: r.brief, Tier: tier, Attempt: n, From: fallback, To: fallback + 1,
				ExitCode: res.ExitCode, Signal: res.Signal, Err: unwrapOnce(err),
			}
			r.out.Fallbacks = append(r.out.Fallbacks, fb)
			if h := r.t.Hooks.OnFallback; h != nil {
				if herr := h(ctx, fb); herr != nil {
					return nil, &callHalt{fmt.Errorf("modelteam: %s: fallback refused: %w", info, herr)}
				}
			}
			fallback++
		}
		if err != nil {
			if escalates(ctx, err) {
				return &Escalation{Reason: ReasonTimeout, Tier: tier, Attempts: n, ExitCode: res.ExitCode, Signal: res.Signal}, nil
			}
			return nil, err
		}
		if res.ExitCode != 0 {
			return &Escalation{Reason: ReasonExit, Tier: tier, Attempts: n, ExitCode: res.ExitCode, Signal: res.Signal}, nil
		}
		out := output(res)
		key := string(bytes.TrimSpace(out))
		if fb, seen := r.rejected[key]; seen {
			r.lastOut = out
			return &Escalation{Reason: ReasonRepeated, Tier: tier, Attempts: n, Feedback: fb}, nil
		}
		v, err := r.verdict(ctx, info, r.b, out, CallInfo{Role: RoleLead, Step: StepCheck, Tier: tier, Attempt: n})
		if err != nil {
			return nil, err
		}
		if v.Accept {
			r.out.Output, r.out.By, r.out.Result = out, RoleWorker, res
			return nil, nil
		}
		r.feedback, r.lastOut = v.feedback(), out
		r.rejected[key] = r.feedback
	}
	return &Escalation{Reason: ReasonRejected, Tier: tier, Attempts: attempts, Feedback: r.feedback}, nil
}

// unavailable reports whether a worker call failed because its model cannot be had, so a fallback may
// stand in. A hook's error and a mismatch never count.
func unavailable(res modelcall.Result, err error) bool {
	if err != nil {
		var h *callHalt
		return !errors.As(err, &h) && !errors.Is(err, modelcall.ErrMismatch) && errors.Is(err, modelcall.ErrModelUnavailable)
	}
	if res.ExitCode == 0 {
		return false
	}
	switch res.Signal {
	case modelcall.SignalQuotaExhausted, modelcall.SignalRateLimited, modelcall.SignalOverloaded, modelcall.SignalModelInvalid:
		return true
	}
	return false
}

// escalates reports whether a worker call error is the call's own timeout, the one call error that
// escalates. err is the wrapped error r.call returned; a hook error is wrapped as a callHalt and never
// escalates, and neither does a mismatch or a deadline on the caller's own context.
func escalates(ctx context.Context, err error) bool {
	var h *callHalt
	return !errors.As(err, &h) && !errors.Is(err, modelcall.ErrMismatch) && ctx.Err() == nil &&
		errors.Is(err, context.DeadlineExceeded)
}

// verdict judges out, which the call of made, against b: Team.PreCheck first, then Team.Check or, when
// that is nil, a lead call described by by. A verdict that accepts while marking a criterion unmet
// counts as a rejection.
func (r *run) verdict(ctx context.Context, of CallInfo, b Brief, out []byte, by CallInfo) (Verdict, error) {
	if v, decided, err := r.callerVerdict(ctx, of, b, out); err != nil || decided {
		return v, err
	}
	var v Verdict
	err := r.leadJSON(ctx, by, r.t.Prompts.resolved().check(b, out), func(reply []byte) (err error) {
		v, err = parseVerdict(reply)
		return err
	})
	return v.settled(), err
}

// callerVerdict judges out with the caller's own checks: Team.PreCheck, then Team.Check. decided is
// false when neither settled it (no PreCheck rejection and no Check), and v then accepts.
func (r *run) callerVerdict(ctx context.Context, of CallInfo, b Brief, out []byte) (v Verdict, decided bool, err error) {
	of.Brief = r.brief
	if pc := r.t.PreCheck; pc != nil {
		v, err := pc(ctx, b, out)
		if err != nil {
			return Verdict{}, true, fmt.Errorf("modelteam: pre-check of %s: %w", of, err)
		}
		if v = v.settled(); !v.Accept {
			return v, true, nil
		}
	}
	if c := r.t.Check; c != nil {
		v, err := c(ctx, b, out)
		if err != nil {
			return Verdict{}, true, fmt.Errorf("modelteam: check of %s: %w", of, err)
		}
		return v.settled(), true, nil
	}
	return Verdict{Accept: true}, false, nil
}

// leadJSON makes a lead call whose reply parse must read, asking once more when it cannot. The re-ask
// repeats the prompt with a note, since an executor keeps no memory of the first reply.
func (r *run) leadJSON(ctx context.Context, info CallInfo, prompt string, parse func([]byte) error) error {
	for {
		p := prompt
		if info.Reask {
			p += reaskNote
		}
		res, err := r.call(ctx, info, r.t.Lead.seat(info.Step), p)
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return leadExit(info, res)
		}
		err = parse(output(res))
		if err == nil {
			return nil
		}
		if info.Reask {
			info.Brief = r.brief
			return fmt.Errorf("modelteam: %s: %w", info, err)
		}
		info.Reask = true
	}
}

// takeover has the lead do the brief after e moved the work to it.
func (r *run) takeover(ctx context.Context, e Escalation) error {
	info := CallInfo{Role: RoleLead, Step: StepTakeover, Attempt: e.Attempts}
	prompt := r.t.Prompts.resolved().takeover(r.b, e, r.lastOut)
	if r.t.Repair && shownAttempt(e, r.lastOut) {
		prompt = r.t.Prompts.resolved().repair(r.b, e, r.lastOut)
	}
	return r.leadResult(ctx, info, prompt)
}

// leadResult makes a takeover or direct lead call whose output is the run's result. The result is
// checked when Team.CheckLead or Team.CheckTakeover is set, and under CheckTakeover a rejected result
// gets one more call with the rejection added to the prompt.
func (r *run) leadResult(ctx context.Context, info CallInfo, prompt string) error {
	p := prompt
	for {
		res, err := r.call(ctx, info, r.t.Lead.seat(info.Step), p)
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return leadExit(info, res)
		}
		out := output(res)
		v, err := r.leadVerdict(ctx, info, r.b, out, r.t.CheckTakeover)
		if err != nil {
			return err
		}
		if v.Accept {
			r.out.Output, r.out.By, r.out.Result = out, RoleLead, res
			return nil
		}
		if !r.t.CheckTakeover || info.Reask {
			return r.rejectedLead(info, v)
		}
		info.Reask = true
		p = prompt + r.t.Prompts.resolved().redo(out, v.feedback())
	}
}

// review checks a lead result that has no second try, such as a merged answer, when Team.CheckLead is
// set, and returns an error wrapping ErrLeadRejected when the check rejects it.
func (r *run) review(ctx context.Context, of CallInfo, b Brief, out []byte) error {
	v, err := r.leadVerdict(ctx, of, b, out, false)
	if err != nil || v.Accept {
		return err
	}
	return r.rejectedLead(of, v)
}

// leadVerdict judges a lead result: fully, with a StepReview lead call when needed, when
// Team.CheckLead is set; else with the caller's checks only when callerOnly is set. A result nothing
// checks is accepted.
func (r *run) leadVerdict(ctx context.Context, of CallInfo, b Brief, out []byte, callerOnly bool) (Verdict, error) {
	switch {
	case r.t.CheckLead:
		return r.verdict(ctx, of, b, out, CallInfo{Role: RoleLead, Step: StepReview})
	case callerOnly:
		v, _, err := r.callerVerdict(ctx, of, b, out)
		return v, err
	}
	return Verdict{Accept: true}, nil
}

// rejectedLead is the error for a lead result the check rejected for good.
func (r *run) rejectedLead(of CallInfo, v Verdict) error {
	of.Brief = r.brief
	if fb := v.feedback(); fb != "" {
		return fmt.Errorf("modelteam: %s: %w: %s", of, ErrLeadRejected, fb)
	}
	return fmt.Errorf("modelteam: %s: %w", of, ErrLeadRejected)
}

// call runs one call through the hooks and records it. The error it returns is already wrapped with
// the call's description; a hook's error is a *callHalt joined to the call's own error.
func (r *run) call(ctx context.Context, info CallInfo, s Seat, prompt string) (modelcall.Result, error) {
	info.Brief = r.brief
	if err := r.led.allow(r.t.Budget); err != nil {
		return modelcall.Result{}, &callHalt{fmt.Errorf("modelteam: %s: %w", info, err)}
	}
	c := modelcall.Call{
		Model: s.Model, Match: s.Match, Accept: s.Accept, Effort: s.Effort, Fast: s.Fast,
		Prompt: prompt, WorkDir: r.b.WorkDir,
	}
	if h := r.t.Hooks.Before; h != nil {
		if err := h(ctx, info, &c); err != nil {
			return modelcall.Result{}, &callHalt{fmt.Errorf("modelteam: %s: Before hook: %w", info, err)}
		}
	}
	callCtx, cancel := r.callContext(ctx, info.Role, s)
	start := time.Now()
	res, callErr := modelcall.Invoke(callCtx, s.Adapter, c)
	took := time.Since(start)
	cancel()
	rec := CallRecord{
		Info: info, Adapter: s.Adapter.Name(), Model: c.Model, Effort: c.Effort, Fast: c.Fast, WorkDir: c.WorkDir,
		Result: res, Err: callErr, Duration: took,
	}
	if p := r.t.Price; p != nil && !res.Usage.HasCost {
		if usd, ok := p(info, res); ok && usd >= 0 && !math.IsInf(usd, 0) && !math.IsNaN(usd) {
			rec.EstimatedUSD, rec.HasEstimate = usd, true
		}
	}
	r.out.Calls = append(r.out.Calls, rec)
	r.led.add(rec)
	if callErr != nil {
		callErr = fmt.Errorf("modelteam: %s: %w", info, callErr)
	}
	if h := r.t.Hooks.After; h != nil {
		if err := h(ctx, info, res, unwrapOnce(callErr)); err != nil {
			return res, errors.Join(&callHalt{fmt.Errorf("modelteam: %s: After hook: %w", info, err)}, callErr)
		}
	}
	return res, callErr
}

// callHalt marks an error that came from a hook or the budget, so it never counts as an escalating
// timeout or an unavailable model.
type callHalt struct{ err error }

func (h *callHalt) Error() string { return h.err.Error() }
func (h *callHalt) Unwrap() error { return h.err }

func unwrapOnce(err error) error {
	if err == nil {
		return nil
	}
	return errors.Unwrap(err)
}

func leadExit(info CallInfo, res modelcall.Result) error {
	if res.Signal != "" {
		return fmt.Errorf("modelteam: %s: %w: exit code %d, signal %s", info, ErrLeadFailed, res.ExitCode, res.Signal)
	}
	return fmt.Errorf("modelteam: %s: %w: exit code %d", info, ErrLeadFailed, res.ExitCode)
}

// output returns the semantic content of a result: Payload when the executor wrapped one, else Stdout.
// It is never nil, so an accepted empty result stays apart from the nil Output of a run that failed.
func output(res modelcall.Result) []byte {
	switch {
	case res.Payload != nil:
		return res.Payload
	case res.Stdout != nil:
		return res.Stdout
	}
	return []byte{}
}
