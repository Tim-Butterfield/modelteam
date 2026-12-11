package modelteam

import (
	"slices"
	"time"
)

// Spend totals the usage that a run's calls reported. Executors differ, and may go on differing: some
// report cost and tokens, some only tokens, some nothing. Each figure is therefore totalled only over
// the calls that reported it, never by counting a missing figure as zero, and comes with how many calls
// did report it: a total is complete only when that count equals Calls. Which calls lacked a figure is
// on the Outcome's CallRecords, in each Result.Usage.
type Spend struct {
	// Calls is the number of calls made.
	Calls int
	// CostUSD is the sum of the costs reported, in US dollars.
	CostUSD float64
	// CostReported is the number of calls that reported a cost.
	CostReported int
	// EstimatedUSD is the sum of Team.Price's estimates for calls that reported no cost. It is kept
	// apart from CostUSD and never included in it.
	EstimatedUSD float64
	// Estimated is the number of calls whose cost was estimated.
	Estimated int
	// InputTokens is the sum of the input tokens reported.
	InputTokens int64
	// InputReported is the number of calls that reported input tokens.
	InputReported int
	// OutputTokens is the sum of the output tokens reported.
	OutputTokens int64
	// OutputReported is the number of calls that reported output tokens.
	OutputReported int
	// CallTime is the sum of the calls' durations. Calls that ran at once each count in full, so it
	// can exceed the time the run took.
	CallTime time.Duration
}

// CostKnown reports whether every call reported a cost, so CostUSD is the whole cost. When it is false,
// CostUSD is a lower bound covering CostReported of the Calls.
func (s Spend) CostKnown() bool { return s.CostReported == s.Calls }

// CostCovered reports whether every call has either a reported or an estimated cost, so
// CostUSD+EstimatedUSD covers the whole run.
func (s Spend) CostCovered() bool { return s.CostReported+s.Estimated == s.Calls }

// InputKnown reports whether every call reported its input tokens.
func (s Spend) InputKnown() bool { return s.InputReported == s.Calls }

// OutputKnown reports whether every call reported its output tokens.
func (s Spend) OutputKnown() bool { return s.OutputReported == s.Calls }

// Spend totals the usage of the run's calls made by the given roles, or by every role when none is
// given.
func (o Outcome) Spend(roles ...Role) Spend { return spendOf(o.Calls, roles) }

func spendOf(calls []CallRecord, roles []Role) Spend {
	var s Spend
	for _, c := range calls {
		if len(roles) > 0 && !slices.Contains(roles, c.Info.Role) {
			continue
		}
		u := c.Result.Usage
		s.Calls++
		s.CallTime += c.Duration
		if u.HasCost {
			s.CostUSD += u.CostUSD
			s.CostReported++
		} else if c.HasEstimate {
			s.EstimatedUSD += c.EstimatedUSD
			s.Estimated++
		}
		if u.HasInputTokens {
			s.InputTokens += u.InputTokens
			s.InputReported++
		}
		if u.HasOutputTokens {
			s.OutputTokens += u.OutputTokens
			s.OutputReported++
		}
	}
	return s
}
