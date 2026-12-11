package modelteam

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

// ErrBudget is wrapped by the error returned when Team.Budget refuses a call: a limit is reached, or a
// limit cannot be enforced because a call did not report the figure it needs.
var ErrBudget = errors.New("modelteam: budget")

// Budget limits what a run may spend: one Run, or one Do from planning to merging, with Plan and Merge
// each counting on their own. A zero field sets no limit. A refused call stops the run with an error
// wrapping ErrBudget; it never escalates.
//
// Calls is exact: a call takes its place in the count before it is sent, so no more than Calls calls
// are ever sent, with briefs running in parallel too. Tokens and USD are known only once a call
// returns, so the budget is checked before each call against the calls that have returned: a run
// stops once a limit is reached, not before the call that would pass it, and the last call may go
// beyond it. With Team.Parallel above 1, every call already in flight may go beyond it too.
type Budget struct {
	// Calls is the most calls.
	Calls int
	// Tokens is the most input and output tokens, together.
	Tokens int64
	// USD is the most cost in US dollars: reported cost plus Team.Price's estimates.
	USD float64
	// AllowUnknown says what to do when a call reports no figure that a limit needs: no tokens, or no
	// cost that was reported or estimated. False, the default, stops the run before its next call, since
	// the limit can no longer be enforced. True counts the missing figure as zero, so the limit bounds
	// only the calls that reported it. A call that failed because its model could not be had (the
	// failures a fallback stands in for) and reported nothing counts as zero either way, since the
	// provider refused it without doing the work.
	AllowUnknown bool
}

func (b Budget) validate() error {
	if b.Calls < 0 || b.Tokens < 0 || b.USD < 0 || math.IsNaN(b.USD) || math.IsInf(b.USD, 0) {
		return fmt.Errorf("modelteam: invalid team: Budget %+v has a negative, infinite or NaN limit", b)
	}
	return nil
}

// ledger keeps the running totals a Budget is checked against. One ledger covers a Run or a whole Do,
// whose briefs may run at once, so it is safe for concurrent use.
type ledger struct {
	mu           sync.Mutex
	calls        int
	tokens       int64
	usd          float64
	unknownToken bool
	unknownCost  bool
}

// add records a returned call's tokens and cost. Its place in the call count was taken by allow.
func (l *ledger) add(rec CallRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := rec.Result.Usage
	refused := unavailable(rec.Result, rec.Err) && !u.HasInputTokens && !u.HasOutputTokens && !u.HasCost
	l.tokens += u.InputTokens + u.OutputTokens
	if (!u.HasInputTokens || !u.HasOutputTokens) && !refused {
		l.unknownToken = true
	}
	switch {
	case u.HasCost:
		l.usd += u.CostUSD
	case rec.HasEstimate:
		l.usd += rec.EstimatedUSD
	case !refused:
		l.unknownCost = true
	}
}

// allow reports whether b lets one more call be made and, when it does, counts the call, so calls
// checked at once cannot all pass on the same count.
func (l *ledger) allow(b Budget) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case b.Calls > 0 && l.calls >= b.Calls:
		return fmt.Errorf("%w: %d calls made, limit %d", ErrBudget, l.calls, b.Calls)
	case b.Tokens > 0 && l.tokens >= b.Tokens:
		return fmt.Errorf("%w: %d tokens used, limit %d", ErrBudget, l.tokens, b.Tokens)
	case b.Tokens > 0 && l.unknownToken && !b.AllowUnknown:
		return fmt.Errorf("%w: a call reported no token count, so the token limit cannot be enforced", ErrBudget)
	case b.USD > 0 && l.usd >= b.USD:
		return fmt.Errorf("%w: $%.4f spent, limit $%.4f", ErrBudget, l.usd, b.USD)
	case b.USD > 0 && l.unknownCost && !b.AllowUnknown:
		return fmt.Errorf("%w: a call reported no cost and Price gave no estimate, so the cost limit cannot be enforced", ErrBudget)
	}
	l.calls++
	return nil
}

// outOfTime reports whether the caller's deadline leaves no more than Team.LeadReserve, the time kept
// for the lead, so no further worker call may start.
func (r *run) outOfTime(ctx context.Context) bool {
	dl, ok := ctx.Deadline()
	return r.t.LeadReserve > 0 && ok && time.Until(dl) <= r.t.LeadReserve
}

// callContext bounds one call: by the seat's Timeout and, for a worker call, by the caller's deadline
// less Team.LeadReserve.
func (r *run) callContext(ctx context.Context, role Role, s Seat) (context.Context, context.CancelFunc) {
	dl, hasDeadline := ctx.Deadline() // the caller's, before any bound of the seat's own
	cancels := []context.CancelFunc{}
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.Timeout)
		cancels = append(cancels, cancel)
	}
	if hasDeadline && role == RoleWorker && r.t.LeadReserve > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, dl.Add(-r.t.LeadReserve))
		cancels = append(cancels, cancel)
	}
	return ctx, func() {
		for _, c := range cancels {
			c()
		}
	}
}
