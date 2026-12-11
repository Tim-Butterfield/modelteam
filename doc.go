// Package modelteam mixes a lead model with cheaper worker models. The workers do the work in a
// [Brief]; the lead checks their results and, when the work escalates, does it itself.
//
// Every call goes through modelcall, which runs one call and judges which model served it. modelteam
// adds the sequence around those calls: who is called, with what prompt and settings, and when work
// moves from a worker to the next worker or to the lead. It depends on the standard library and
// modelcall only.
//
// # Flow
//
// [Team.Run] gives the brief to the first of [Team.Workers]. A worker result that completes is
// checked: first by the caller's own [Team.PreCheck] (tests or a linter, say), whose rejection is
// final for that result, then by [Team.Check] or, by default, by the [Lead], which reads it against
// the brief and answers with a verdict that may judge each criterion on its own. An accepted result
// ends the run. A rejected one goes back to the worker with the check's feedback, up to
// [Worker.Attempts] attempts. The work then moves to the next worker tier, and from the last tier to
// the lead, which does the brief itself, when:
//
//   - every attempt the tier made was rejected ([ReasonRejected]);
//   - an attempt repeated one already rejected ([ReasonRepeated]), which is not checked again;
//   - the worker exited non-zero ([ReasonExit]), which modelcall reports with a nil error;
//   - the worker call's own deadline fired while the caller's context was still live, or only
//     [Team.LeadReserve] was left of the caller's deadline ([ReasonTimeout]).
//
// A non-zero exit or a timeout moves the work on at once, without another attempt by the same worker.
// When the worker's model cannot be had at all (quota exhausted, rate limited, overloaded, model
// unavailable), one of [Worker.Fallbacks] stands in for it instead, and no escalation happens. A
// prompt too long for the worker's context window is an exit like any other and moves the work on.
//
// On a takeover the lead redoes the brief, or with [Team.Repair] corrects the last rejected attempt.
// The lead's own result is not checked unless [Team.CheckLead] or [Team.CheckTakeover] is set.
// CheckLead checks it as a worker's result is checked, with a StepReview lead call when there is no
// Check, and a rejection is an error wrapping [ErrLeadRejected], since there is no one higher to
// escalate to. CheckTakeover checks a takeover or direct result with PreCheck and Check alone, and gives
// the lead one more try, marked Reask, with the rejected result and the feedback, before a second
// rejection becomes that error. When the lead's verdict or plan cannot be read, it is asked once more
// before the run stops.
//
// Worker output reaches the lead only between BEGIN and END lines tagged with a hash of that output,
// which the output cannot forge, and the lead is told to treat it as data. A verdict is read only when
// the reply holds exactly one, so a reply that repeats a verdict planted in the output is not read.
//
// # Settings
//
// Each seat has an effort, a fast mode and a timeout. [Lead.Steps] changes them for one kind of lead
// call (a low effort to check, a high one and fast mode to take over); [Worker.PerAttempt] changes
// them for successive worker attempts, so each retry can try harder. Effort and fast mode are requests
// that modelcall passes to the executor, and an executor that cannot honour one refuses the call. No
// executor confirms the effort it used; some report the speed that served a call, in the result's
// Usage.Speed. Fast mode usually costs more, and a call's reported cost includes that. Each
// [CallRecord] holds the adapter, model, effort, fast mode and directory the call was sent with,
// after the Before hook, and how long it took.
//
// [Team.Prompts] replaces the instructions in modelteam's prompts, such as for a caller with its own
// review wording. Only the instructions change: the reply formats modelteam parses, the data note and
// the tagged output boundaries stay. Every prompt puts its fixed text first and what varies after it,
// so providers that cache prompt prefixes can reuse the fixed part.
//
// # Planning
//
// [Team.Run] takes a brief the caller wrote. [Team.Do] takes a goal instead (a Brief stating what to
// achieve) and has the lead plan it first: the lead writes the brief, with its own instructions and
// criteria, and Do then runs it as Run would. With [Team.MaxBriefs] above 1 the lead may split the
// goal into several briefs; each worker sees only its own brief, so the lead is told to make each one
// stand alone. The lead may mark a brief for itself ([Brief.LeadOnly]) when a worker clearly cannot do
// it. Briefs run in plan order, or up to [Team.Parallel] at once. When there were several, the lead
// then merges their results into one answer for the goal ([Work.Output]). Do stops at the first brief
// that fails. [Team.Plan] makes only the plan, for a caller that wants to inspect or change it before
// running the briefs with Run and combining them with [Team.Merge]. A reply that holds no usable plan,
// or more briefs than MaxBriefs, is an error wrapping [ErrPlan]: a plan is refused, never cut short.
//
// # What never escalates
//
// A wrong-model proof is an error, never an escalation or a fallback. When modelcall's proving
// evidence shows that a model other than the one asked for served any call, worker or lead, Run stops
// and returns an error wrapping [modelcall.ErrMismatch]. Escalating instead would hide a substitution
// behind a successful result. The same holds for every other call error (an executor that could not
// start, a cancelled context, a model unavailable with no fallback left), for any lead failure, for a
// refusal by [Team.Budget], and for any error from a hook or a check: Run stops and returns it.
// Escalation is only for work a worker could not do well enough.
//
// # Hooks
//
// modelteam has no policy of its own for containment, identity or audit. A caller such as aimesh
// supplies it through [Hooks]: Before sees and may change each call before it is sent (to point WorkDir
// at an isolated copy, say) or refuse it; After sees each call's result and error (to record it, check
// the copy for changes, or apply a stricter identity rule) and may halt the run; OnEscalate sees each
// escalation before the next tier or the lead gets the work, and may refuse it; OnFallback does the
// same for each fallback, which is recorded on the Outcome but is not an escalation. Before may also
// add to a prompt, such as asking a model that only reports its identity when asked to state it; the
// verdict parser reads only the object holding "accept". An error from any hook
// halts the run. With Team.Parallel above 1, hooks are called from several goroutines at once.
//
// # Cost and limits
//
// [Outcome.Spend] totals the usage each call reported, by role. Providers differ: some report cost and
// tokens, some only tokens, some nothing, and a team may mix them. modelcall marks a figure the executor
// did not report as unknown, and Spend keeps that distinction rather than counting it as zero: each
// total covers only the calls that reported it, with a count of those calls, so a run reports what it
// knows and says how much is missing ([Spend.CostKnown], [Spend.InputKnown], [Spend.OutputKnown]).
//
// For a provider that reports tokens but never cost, the caller may set [Team.Price] to estimate a
// call's cost from its tokens and model. Estimates go only to calls that reported no cost and are
// totalled apart, in Spend.EstimatedUSD, never mixed into the reported Spend.CostUSD;
// [Spend.CostCovered] says whether reported and estimated cost together cover every call.
//
// [Outcome.Savings] and [Work.Savings] compare what a run cost with what the lead alone would have
// cost: a brief the lead ended up doing counts its actual lead call, and a brief a worker did is
// priced by a [Baseline], such as [TokenBaseline] at the lead's token rates. [Savings.Known] says
// whether both sides rest on figures for every call and brief.
//
// [Team.Budget] limits the calls, tokens and cost of a Run or a whole Do, counting reported cost and
// estimates together. A limit on a figure that some call did not report cannot be enforced, so by
// default the run stops there with [ErrBudget]; [Budget.AllowUnknown] counts the missing figure as
// zero instead.
package modelteam
