# 1.0 stability tier review

Outcome of the pass tracked in #809. The generated inventory is
[docs/STABILITY.md](../STABILITY.md); this file records the decisions behind it.

## Promoted to `stable`

Every document in dtctl-contrib's `breaking-changes/` has shipped, so no accepted
break holds a flag back any more. The demotions that existed only for that reason
are lifted:

- the five `update <cloud> connection|monitoring` commands that were demoted whole
  (`update aws connection`, `update azure connection`, `update azure monitoring`,
  `update gcp connection`, `update gcp monitoring`);
- the kebab-case cloud flags (`--role-arn`, `--feature-sets`, `--locations`,
  `--directory-id`, `--application-id`, `--client-secret`, `--service-account-id`)
  on the `create`, `update` and `enable` commands;
- `logs workflow-execution --follow`, `exec analyzer --timeout` and
  `exec slo --timeout`.

`cmd/stability_pre_1_0.go` keeps `pre10Since` for the next accepted break.

## Stay `experimental` at 1.0

No accepted breaking change targets these, so nothing forces a demotion; they
simply have not been promoted. Only the breakpoint family records a reason in the
code (the Live Debugger payload contract is not settled, see
`cmd/breakpoint_helpers.go`). For the rest the only recorded fact is the release
that introduced them, so each stays experimental until a maintainer promotes it
with `MarkStable`.

| Command | Since | Recorded reason |
|---|---|---|
| `create/delete/describe/update breakpoint`, `get breakpoints`, `get snapshots` | 0.39.0 | Promote the family when the Live Debugger API's payload contract is settled. |
| `inventory`, `inventory arrivals` | 0.39.0 | None recorded. `arrivals` declares no since-version. |
| `usage`, `usage reset` | 0.43.0 | None recorded. |
| `claim`, `claim environment-share` | 0.41.0 | None recorded. |
| `exec profiling` (`allocations`, `hotspots`) | 0.47.0 | None recorded; the newest analysis family. |
| `get runtime-type-definitions` | 0.49.0 | None recorded; shipped one release before this review. |

## Stay `development` (opt-in) at 1.0

`account` (all subcommands) and `serve http` remain unregistered unless the user
runs `dtctl config set development.<feature> on`. `serve` is a reference server over `pkg/engine`.
`TestDevelopmentFeaturesStayOptIn` pins both.
