# Changelog

All notable changes to modelteam are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). While the major version is 0, a minor release may change
behaviour or the API; such changes are listed under **Changed**.

## [Unreleased]

## [0.1.0] - 2026-12-10

First release.

### Added

- `Team.Run`: workers do a `Brief`, results are checked by `PreCheck`, then `Check` or the lead, and
  rejected work retries with feedback, escalates through worker tiers, and ends with a lead takeover
  (`Repair` to correct the last attempt instead).
- `Team.Do`, `Team.Plan` and `Team.Merge`: the lead plans a goal into up to `MaxBriefs` briefs, which
  run one at a time or up to `Parallel` at once, and merges their results.
- Per-seat effort, fast mode (modelcall's `Call.Fast`) and timeout, changed per lead step with
  `Lead.Steps` and per worker attempt with `Worker.PerAttempt`.
- `Worker.Fallbacks` for a worker whose model cannot be had: unavailable, quota used up, rate
  limited or overloaded.
- `Team.CheckLead` and `Team.CheckTakeover` to check the lead's own results, with one corrective
  re-ask under `CheckTakeover`.
- `Hooks` (`Before`, `After`, `OnEscalate`, `OnFallback`) for containment, identity and audit
  policy.
- `Outcome.Spend`, `Team.Price`, `Outcome.Savings`, `TokenBaseline` and `Team.Budget` for cost,
  estimates, savings against using only the lead, and limits; `Team.LeadReserve` keeps time for the
  lead under a deadline.
- `Team.Prompts` to replace prompt instructions, with fixed text first for prompt caching.

Requires modelcall v0.2.0 and Go 1.25 or later.

[Unreleased]: https://github.com/Tim-Butterfield/modelteam/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/Tim-Butterfield/modelteam/releases/tag/v0.1.0
