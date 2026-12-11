package modelteam

import "math"

// Baseline estimates what one brief would have cost, in US dollars, had the lead done it alone with one
// call. It gets the brief's Outcome, whose Result is the call that produced the accepted output, and
// reports false when it cannot estimate. [TokenBaseline] builds one from the lead's token rates.
type Baseline func(o Outcome) (usd float64, ok bool)

// TokenBaseline prices a brief's lead-alone call at the lead's rates, in US dollars per token, from the
// tokens of the call that produced the accepted output: a lead doing the brief reads about the same
// brief and writes about the same result. It reports false when that call did not report both token
// counts.
func TokenBaseline(inputUSD, outputUSD float64) Baseline {
	return func(o Outcome) (float64, bool) {
		u := o.Result.Usage
		if !u.HasInputTokens || !u.HasOutputTokens {
			return 0, false
		}
		return float64(u.InputTokens)*inputUSD + float64(u.OutputTokens)*outputUSD, true
	}
}

// Savings compares what a run cost with what the lead alone would have cost.
//
// Both sides are estimates as good as their inputs. Spent counts each call's reported cost, or
// Team.Price's estimate when it reported none. LeadAlone counts, for each brief the lead ended up doing
// itself, what its producing call actually cost, and for each brief a worker did, the Baseline's
// estimate. Planning and merging calls count on both sides, since a lead working alone that splits
// the goal plans and merges too.
type Savings struct {
	// Briefs is the number of briefs that finished; ByWorker of them were done by a worker and ByLead
	// by the lead.
	Briefs, ByWorker, ByLead int
	// SpentUSD is the cost of every call made, reported or estimated. SpentCovered reports whether every
	// call had one.
	SpentUSD     float64
	SpentCovered bool
	// LeadAloneUSD is the estimated cost of the lead doing every finished brief alone.
	// LeadAloneCovered reports whether every brief, and every planning and merging call, had an
	// estimate.
	LeadAloneUSD     float64
	LeadAloneCovered bool
}

// SavedUSD is LeadAloneUSD less SpentUSD: what mixing saved, or, when negative, what it cost extra.
// It means little unless Known.
func (s Savings) SavedUSD() float64 { return s.LeadAloneUSD - s.SpentUSD }

// Known reports whether both sides cover everything they count, so SavedUSD rests on no missing figure.
func (s Savings) Known() bool { return s.SpentCovered && s.LeadAloneCovered }

// Savings compares the run's cost with the lead doing its brief alone; see [Savings]. A run that
// stopped with an error counts its calls as spent but has no finished brief.
func (o Outcome) Savings(b Baseline) Savings {
	s := Savings{SpentCovered: true, LeadAloneCovered: true} // nothing counted yet, so nothing missing
	s.addSpent(o.Calls)
	s.addBrief(o, b)
	return s
}

// Savings compares Do's cost with the lead doing every brief alone; see [Savings].
func (w Work) Savings(b Baseline) Savings {
	s := Savings{SpentCovered: true, LeadAloneCovered: true} // nothing counted yet, so nothing missing
	s.addSpent(w.Plan.Calls)
	s.addSpent(w.Merge.Calls)
	s.addOverhead(w.Plan.Calls)
	s.addOverhead(w.Merge.Calls)
	for _, o := range w.Outcomes {
		s.addSpent(o.Calls)
		s.addBrief(o, b)
	}
	return s
}

func cost(c CallRecord) (float64, bool) {
	switch {
	case c.Result.Usage.HasCost:
		return c.Result.Usage.CostUSD, true
	case c.HasEstimate:
		return c.EstimatedUSD, true
	}
	return 0, false
}

func (s *Savings) addSpent(calls []CallRecord) {
	for _, c := range calls {
		usd, ok := cost(c)
		s.SpentUSD += usd
		s.SpentCovered = s.SpentCovered && ok
	}
}

// addOverhead counts planning and merging calls on the lead-alone side too.
func (s *Savings) addOverhead(calls []CallRecord) {
	for _, c := range calls {
		usd, ok := cost(c)
		s.LeadAloneUSD += usd
		s.LeadAloneCovered = s.LeadAloneCovered && ok
	}
}

func (s *Savings) addBrief(o Outcome, b Baseline) {
	if o.Output == nil {
		return // the brief did not finish
	}
	s.Briefs++
	if o.By == RoleLead {
		s.ByLead++
		usd, ok := leadWorkCost(o.Calls)
		s.LeadAloneUSD += usd
		s.LeadAloneCovered = s.LeadAloneCovered && ok
		return
	}
	s.ByWorker++
	if b == nil {
		s.LeadAloneCovered = false
		return
	}
	usd, ok := b(o)
	ok = ok && usd >= 0 && !math.IsInf(usd, 0) && !math.IsNaN(usd)
	if ok {
		s.LeadAloneUSD += usd
	}
	s.LeadAloneCovered = s.LeadAloneCovered && ok
}

// leadWorkCost is the cost of the lead's call that did a brief: its takeover or direct call.
func leadWorkCost(calls []CallRecord) (float64, bool) {
	for i := len(calls) - 1; i >= 0; i-- {
		if c := calls[i]; c.Info.Role == RoleLead && (c.Info.Step == StepTakeover || c.Info.Step == StepDirect) {
			return cost(c)
		}
	}
	return 0, false
}
