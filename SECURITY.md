# Security policy

## Supported versions

modelteam is pre-1.0. Security fixes are made on the latest release only; upgrade to it before
reporting.

## Reporting a vulnerability

Report a vulnerability privately through GitHub: on the repository's **Security** tab, choose
**Report a vulnerability**. Please do not open a public issue, pull request or discussion for it.

Include the affected version, the team configuration involved, and a minimal reproduction (the
`modelcalltest` fake adapter is enough to script model replies). You can expect an acknowledgement
within a week.

## Scope

In scope: a way to make modelteam break a guarantee it documents, for example

- model output that ends its own tagged BEGIN/END block early, or otherwise gets text read as
  modelteam's instructions instead of data;
- a verdict or plan read from text the reply only quotes or repeats, or from more than one candidate
  object;
- a wrong-model proof from modelcall turned into an escalation, a fallback or a successful result;
- a call sent after a hook or `Team.Budget` refused it.

Out of scope: how a model answers a prompt. modelteam tells the lead to treat model output as data,
but cannot make a model obey; a lead that follows instructions inside a worker's result is a model
behaviour, and `PreCheck` or `Check` is the independent check for work that matters. Problems in
calling a model, judging its identity or confining the executor belong to
[modelcall](https://github.com/Tim-Butterfield/modelcall/blob/main/SECURITY.md).
