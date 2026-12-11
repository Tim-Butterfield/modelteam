package modelteam

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Plan is the lead's plan for a goal: the briefs the worker will do.
type Plan struct {
	// Briefs are the briefs the lead wrote, in the order they run. Each inherits the goal's WorkDir.
	Briefs []Brief
	// Calls holds the planning call, also when Plan returns an error after making it.
	Calls []CallRecord
}

// Plan has the lead write briefs for goal: one by default, or up to Team.MaxBriefs when it chooses to
// split the goal. goal.Instructions states what to achieve and goal.Criteria what the whole must
// satisfy. The lead writes each brief's own instructions and criteria, which the lead's check later
// judges the worker against. It returns an error wrapping ErrPlan when the reply holds no usable plan,
// and stops on a call error (a mismatch above all), a lead exit or a hook error as Run does.
func (t Team) Plan(ctx context.Context, goal Brief) (Plan, error) {
	if err := t.validate(goal); err != nil {
		return Plan{}, err
	}
	return t.plan(ctx, &ledger{}, goal)
}

func (t Team) plan(ctx context.Context, led *ledger, goal Brief) (Plan, error) {
	r := &run{t: t, led: led, b: goal}
	maxBriefs := max(t.MaxBriefs, 1)
	var briefs []Brief
	err := r.leadJSON(ctx, CallInfo{Role: RoleLead, Step: StepPlan}, t.Prompts.resolved().plan(goal, maxBriefs), func(reply []byte) (err error) {
		briefs, err = parsePlan(reply, goal, maxBriefs)
		return err
	})
	p := Plan{Calls: r.out.Calls}
	if err != nil {
		return p, err
	}
	p.Briefs = briefs
	return p, nil
}

// Part is one done brief, as Merge combines it.
type Part struct {
	Brief  Brief
	Output []byte
}

// Merged is the result of Merge.
type Merged struct {
	// Output is the lead's combined answer: the merging call's Payload when it has one, else its
	// Stdout. It is nil when Merge returns an error.
	Output []byte
	// Calls holds the merging call, also when Merge returns an error after making it.
	Calls []CallRecord
}

// Merge has the lead combine the results of several briefs into one answer for goal. Do calls it
// when a plan has more than one brief; a caller that runs a plan's briefs itself with Run may call it
// too. The lead's answer is checked against goal only when Team.CheckLead is set. Merge stops on a
// call error (a mismatch above all), a lead exit or a hook error as Run does. Every part's result goes
// into one prompt, so the lead's context window bounds how much a merge can take.
func (t Team) Merge(ctx context.Context, goal Brief, parts []Part) (Merged, error) {
	if err := t.validate(goal); err != nil {
		return Merged{}, err
	}
	if len(parts) == 0 {
		return Merged{}, errors.New("modelteam: nothing to merge")
	}
	return t.merge(ctx, &ledger{}, goal, parts)
}

func (t Team) merge(ctx context.Context, led *ledger, goal Brief, parts []Part) (Merged, error) {
	r := &run{t: t, led: led, b: goal}
	info := CallInfo{Role: RoleLead, Step: StepMerge}
	res, err := r.call(ctx, info, t.Lead.seat(StepMerge), t.Prompts.resolved().merge(goal, parts))
	if err == nil && res.ExitCode != 0 {
		err = leadExit(info, res)
	}
	if err == nil {
		err = r.review(ctx, info, goal, output(res))
	}
	m := Merged{Calls: r.out.Calls}
	if err != nil {
		return m, err
	}
	m.Output = output(res)
	return m, nil
}

// Work is the result of Do.
type Work struct {
	// Output is the answer for the whole goal: the lead's merged answer when the plan had several
	// briefs, else the one brief's output. It is nil when Do returns an error.
	Output []byte
	Plan   Plan
	// Outcomes holds one Outcome per brief run, in plan order. When Do stops with an error, it holds
	// every brief that started: those that finished, the one that failed, whose Calls show how far it
	// got, and, with Team.Parallel above 1, any stopped part-way because another failed.
	Outcomes []Outcome
	// Merge is the merging step, made only when the plan had several briefs. Its Calls are empty
	// otherwise.
	Merge Merged
}

// Spend totals the usage of every call Do made, the planning and merging calls included, by the given
// roles or by every role when none is given. See Spend for how unreported figures are kept apart.
func (w Work) Spend(roles ...Role) Spend {
	calls := slices.Clone(w.Plan.Calls)
	for _, o := range w.Outcomes {
		calls = append(calls, o.Calls...)
	}
	calls = append(calls, w.Merge.Calls...)
	return spendOf(calls, roles)
}

// Do has the lead plan goal into briefs, runs each brief as Run does (the workers first, checked,
// escalating to the lead when needed) and, when there were several, has the lead merge their results
// into one answer. Briefs run one at a time in plan order, or up to Team.Parallel at once. Every
// brief's call carries its position in CallInfo.Brief, and Team.Budget covers the whole Do. Do stops at
// the first error and returns it with the Work done so far: no further brief starts, and with
// Parallel above 1 the briefs still running are cancelled.
func (t Team) Do(ctx context.Context, goal Brief) (Work, error) {
	if err := t.validate(goal); err != nil {
		return Work{}, err
	}
	led := &ledger{}
	p, err := t.plan(ctx, led, goal)
	w := Work{Plan: p}
	if err != nil {
		return w, err
	}
	w.Outcomes, err = t.runBriefs(ctx, led, p.Briefs)
	if err != nil {
		return w, err
	}
	parts := make([]Part, len(p.Briefs))
	for i, b := range p.Briefs {
		parts[i] = Part{Brief: b, Output: w.Outcomes[i].Output}
	}
	if len(parts) == 1 {
		w.Output = parts[0].Output
		return w, nil
	}
	w.Merge, err = t.merge(ctx, led, goal, parts)
	if err != nil {
		return w, err
	}
	w.Output = w.Merge.Output
	return w, nil
}

// runBriefs runs a plan's briefs, up to Team.Parallel at once, and returns the outcome of every brief
// that started, in plan order. On the first error it starts no more briefs and cancels those running.
func (t Team) runBriefs(ctx context.Context, led *ledger, briefs []Brief) ([]Outcome, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	outs := make([]Outcome, len(briefs))
	started := 0
	slots := make(chan struct{}, max(t.Parallel, 1))
	for i, b := range briefs {
		slots <- struct{}{}
		mu.Lock()
		stop := firstErr != nil
		mu.Unlock()
		if stop {
			break
		}
		started++
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			o, err := t.run(ctx, led, b, i+1)
			mu.Lock()
			defer mu.Unlock()
			outs[i] = o
			if err != nil && firstErr == nil {
				firstErr = fmt.Errorf("modelteam: brief %d of %d: %w", i+1, len(briefs), err)
				cancel()
			}
		}()
	}
	wg.Wait()
	return outs[:started], firstErr
}
