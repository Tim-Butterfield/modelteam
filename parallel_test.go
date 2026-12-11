package modelteam

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tim-Butterfield/modelcall"
	"github.com/Tim-Butterfield/modelcall/modelcalltest"
)

// leadByPrompt answers each lead call from what its prompt asks for, so calls may come in any order.
func leadByPrompt(plan string) *modelcalltest.Adapter {
	return &modelcalltest.Adapter{AdapterName: "l", Respond: func(_ context.Context, c modelcall.Call) (modelcalltest.Response, error) {
		switch {
		case strings.Contains(c.Prompt, "You are the lead planning"):
			return served("big", plan), nil
		case strings.Contains(c.Prompt, "You split the goal"):
			return served("big", "merged"), nil
		default:
			return served("big", `{"accept": true}`), nil
		}
	}}
}

const threeBriefs = `{"briefs": [{"instructions": "one"}, {"instructions": "two"}, {"instructions": "three"}]}`

// gauge counts the worker calls in flight and the most there were at once.
type gauge struct {
	mu        sync.Mutex
	now, most int
}

func (g *gauge) enter() {
	g.mu.Lock()
	g.now++
	g.most = max(g.most, g.now)
	g.mu.Unlock()
}

func (g *gauge) leave() {
	g.mu.Lock()
	g.now--
	g.mu.Unlock()
}

func TestParallelBriefs(t *testing.T) {
	for _, limit := range []int{3, 2} {
		var g gauge
		w := &modelcalltest.Adapter{AdapterName: "w", Respond: func(_ context.Context, c modelcall.Call) (modelcalltest.Response, error) {
			g.enter()
			defer g.leave()
			time.Sleep(30 * time.Millisecond) // long enough for the others to start
			return served("small", "done "+strings.Fields(c.Prompt)[0]), nil
		}}
		tm := team(w, leadByPrompt(threeBriefs))
		tm.MaxBriefs, tm.Parallel = 3, limit
		got, err := tm.Do(context.Background(), goal)
		if err != nil || string(got.Output) != "merged" {
			t.Fatalf("limit %d: err = %v, output %q", limit, err, got.Output)
		}
		if g.most != limit {
			t.Fatalf("limit %d: %d worker calls ran at once", limit, g.most)
		}
		for i, want := range []string{"done one", "done two", "done three"} {
			o := got.Outcomes[i]
			if string(o.Output) != want || o.Calls[0].Info.Brief != i+1 {
				t.Fatalf("limit %d: outcome %d = %q, calls %q", limit, i+1, o.Output, steps(o))
			}
		}
		if s := got.Spend(); s.Calls != 8 {
			t.Fatalf("limit %d: spend = %+v", limit, s)
		}
	}
}

func TestParallelFailureCancelsTheOthers(t *testing.T) {
	w := &modelcalltest.Adapter{AdapterName: "w", Respond: func(ctx context.Context, c modelcall.Call) (modelcalltest.Response, error) {
		if strings.HasPrefix(c.Prompt, "one") {
			time.Sleep(20 * time.Millisecond)
			return served("other", "x"), nil // a proven substitute
		}
		<-ctx.Done()
		return modelcalltest.Response{}, ctx.Err()
	}}
	tm := team(w, leadByPrompt(threeBriefs))
	tm.MaxBriefs, tm.Parallel = 3, 3
	got, err := tm.Do(context.Background(), goal)
	if !errors.Is(err, modelcall.ErrMismatch) || !strings.Contains(err.Error(), "brief 1 of 3") {
		t.Fatalf("err = %v", err)
	}
	if len(got.Outcomes) != 3 || got.Output != nil || len(got.Merge.Calls) != 0 {
		t.Fatalf("work = %+v", got)
	}
	for _, o := range got.Outcomes[1:] {
		if len(o.Escalations) != 0 || len(o.Calls) != 1 || !errors.Is(o.Calls[0].Err, context.Canceled) {
			t.Fatalf("cancelled brief: escalations %+v, calls %+v", o.Escalations, o.Calls)
		}
	}
}

func TestParallelBudgetIsShared(t *testing.T) {
	tm := team(queueless("w", "small", "done"), leadByPrompt(threeBriefs))
	tm.MaxBriefs, tm.Parallel = 3, 3
	tm.Budget.Calls = 4 // the plan and three worker calls; no check may follow
	_, err := tm.Do(context.Background(), goal)
	if !errors.Is(err, ErrBudget) {
		t.Fatalf("err = %v", err)
	}
}

func TestParallelValidate(t *testing.T) {
	tm := team(queue(t, "w"), queue(t, "l"))
	tm.Parallel = -1
	if _, err := tm.Do(context.Background(), goal); err == nil {
		t.Fatal("negative Parallel accepted")
	}
}

// queueless answers every call with the same output from model.
func queueless(name, model, out string) *modelcalltest.Adapter {
	return &modelcalltest.Adapter{AdapterName: name, Respond: func(context.Context, modelcall.Call) (modelcalltest.Response, error) {
		return served(model, out), nil
	}}
}
