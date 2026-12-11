# modelteam

Mix a strong lead model with cheaper worker models. The workers do the work, the lead checks it, and
work the workers cannot do well enough escalates to the lead, which does it itself.

```
module github.com/Tim-Butterfield/modelteam
```

**Status: v0.** The API is unstable and may change in any minor release until v1.0.0. The module
depends only on the standard library and [modelcall](https://github.com/Tim-Butterfield/modelcall),
which makes each call and judges which model served it, and requires Go 1.25 or later.

## Install

```bash
go get github.com/Tim-Butterfield/modelteam@latest
```

Reference documentation: [pkg.go.dev/github.com/Tim-Butterfield/modelteam](https://pkg.go.dev/github.com/Tim-Butterfield/modelteam).

## Quick start

A cheap worker writes, the lead checks and takes over when the worker fails:

```go
import (
	"context"
	"time"

	"github.com/Tim-Butterfield/modelcall/shell"
	"github.com/Tim-Butterfield/modelteam"
)

claude := shell.New(shell.Recipes()["claude-code"], "", 5*time.Minute)

team := modelteam.Team{
	Lead:    modelteam.Lead{Adapter: claude, Model: "claude-opus-5-5"},
	Workers: []modelteam.Worker{{Adapter: claude, Model: "claude-haiku-5-5", Attempts: 2}},
}
o, err := team.Run(ctx, modelteam.Brief{
	Instructions: "Write a haiku about Go.",
	Criteria:     "Three lines, 5-7-5 syllables.",
})
if err != nil {
	// a call error, a wrong-model proof, a lead failure, a hook or budget refusal
}
_ = o.Output             // the accepted result
_ = o.By                 // RoleWorker or RoleLead
_ = o.Escalation()       // why the lead took over, if it did
_ = o.Spend().CostUSD    // reported cost; see Spend for what was not reported
```

Runnable versions, using modelcall's scripted fake adapter so they run offline, are the `Example`
functions in [`example_test.go`](example_test.go).

Any modelcall adapter works for either seat: a provider CLI, a hosted API or a local model server, and
the lead and the workers need not share one.

## How a run goes

1. The first worker does the brief.
2. Its result is checked: by your own `PreCheck` (tests, a linter) first, then by `Check` or, by
   default, by the lead, which may judge each acceptance criterion on its own.
3. A rejected result goes back to the worker with the feedback, up to `Worker.Attempts` times.
4. The work escalates to the next worker tier, and from the last tier to the lead, when every attempt
   was rejected, an attempt repeated a rejected one, the worker exited non-zero, or its time ran out.
   A worker whose model cannot be had (quota used up, rate limited, overloaded, model unavailable) is
   replaced by one of its `Fallbacks` instead.
5. On a takeover the lead redoes the brief, or with `Repair` corrects the last rejected attempt.
   `CheckLead` and `CheckTakeover` have the lead's own result checked too.

A proof that the wrong model served a call is an error, never an escalation, so a substitution cannot
hide behind a successful result.

`Team.Do` takes a goal instead of a brief: the lead plans it into one or more briefs (up to
`MaxBriefs`, run one at a time or up to `Parallel` at once), and merges the results into one answer.

## Features

| Feature | Fields |
|---|---|
| Effort, fast mode and timeout per seat, per kind of lead call, and per worker attempt | `Fast`, `Lead.Steps`, `Worker.PerAttempt` |
| Several worker tiers, and fallbacks when a model cannot be had | `Team.Workers`, `Worker.Fallbacks` |
| Your own checks before or instead of the lead's | `Team.PreCheck`, `Team.Check` |
| Checking the lead's own results, with one corrective retry | `Team.CheckLead`, `Team.CheckTakeover` |
| Planning, parallel briefs and merging | `Team.Do`, `Team.Plan`, `Team.Merge`, `MaxBriefs`, `Parallel` |
| Limits on calls, tokens, cost and time | `Team.Budget`, `Team.LeadReserve` |
| Cost totals that keep unreported figures apart, with optional estimates | `Outcome.Spend`, `Team.Price` |
| Savings compared with using only the lead | `Outcome.Savings`, `Work.Savings`, `TokenBaseline` |
| Replaceable prompt instructions, with fixed text first for prompt caching | `Team.Prompts` |
| Hooks to change, refuse, audit or contain each call, escalation and fallback | `Team.Hooks` |

Model output reaches the lead only between boundary lines tagged with a hash of that output, which the
output cannot forge, and the lead is told to treat it as data.

## Non-goals

modelteam orchestrates calls; it does not make them. Running a model, judging its identity, and
reporting usage belong to modelcall. Containment (sandboxing a worker's directory), identity policy
beyond modelcall's, and auditing are left to the caller, through hooks.

## Development

```bash
go vet ./...
go test -race ./...
```

Tests are hermetic: they use modelcall's scripted fake adapter and need no model CLI, network access
or API key.

CI runs `gofmt`, a `go mod tidy` check, `go vet`, `staticcheck` and `govulncheck` on Linux with the
current stable Go, and the race-enabled tests on Linux, macOS and Windows with both the minimum
supported Go version (1.25) and the current stable one.

## Security

Report vulnerabilities privately; see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE).
