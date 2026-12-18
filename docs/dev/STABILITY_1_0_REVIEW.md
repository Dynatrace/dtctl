# Pre-1.0 stability tier review

Outcome of the pass tracked in #809, run ahead of 1.0. The generated inventory is
[docs/STABILITY.md](../STABILITY.md); this file records the decisions behind it.

## Promoted to `stable`

Every breaking change documented in dtctl-contrib's `breaking-changes/` so far
has been implemented, so no accepted break holds a flag back any more. The demotions that existed only for that reason
are lifted:

- the five `update <cloud> connection|monitoring` commands that were demoted whole
  (`update aws connection`, `update azure connection`, `update azure monitoring`,
  `update gcp connection`, `update gcp monitoring`);
- the kebab-case cloud flags (`--role-arn`, `--feature-sets`, `--locations`,
  `--directory-id`, `--application-id`, `--client-secret`, `--service-account-id`)
  on the `create`, `update` and `enable` commands;
- `logs workflow-execution --follow`, `exec analyzer --timeout` and
  `exec slo --timeout`.

`internal/cmd/stability_pre_1_0.go` keeps `pre10Since` for the next accepted break.

## Stay `experimental` for now

No accepted breaking change targets these, so nothing forces a demotion; they
simply have not been promoted. Only the breakpoint family records its reason in
the code (`internal/cmd/breakpoint_helpers.go`); the reasons below for the rest come from
the PR that introduced each command and the changes since. Each stays
experimental until a maintainer promotes it with `MarkStable`.

| Command | Since | Reason |
|---|---|---|
| `create/delete/describe/update breakpoint`, `get breakpoints`, `get snapshots` | 0.39.0 | Promote the family when the Live Debugger API's payload contract is settled. |
| `inventory`, `inventory arrivals` | 0.39.0 | The discovery surface is still moving: `--budget-seconds` changed meaning (#515), `--max-result-bytes` was added, and sampling changed in #811. `arrivals` declares no since-version and inherits the tier. |
| `usage`, `usage reset` | 0.43.0 | #693 introduced the opt-in local ledger as experimental throughout; what it counts and its on-disk format have had only a few releases of use. |
| `claim`, `claim environment-share` | 0.41.0 | It replaced the experimental `share` commands of #648 one release after they appeared (#649). Give the replacement a period of use before promising its shape. |
| `exec profiling` (`allocations`, `hotspots`) | 0.47.0 | #791: the underlying profiling API may still change, and the help text says so. |
| `get runtime-type-definitions` | 0.49.0 | Added in #770 one release before this review; no caller has relied on its shape yet. |

## Stay `development` (opt-in)

`account` (all subcommands) and `serve http` remain unregistered unless the user
runs `dtctl config set development.<feature> on`. `serve` is a reference server over `pkg/engine`.
`TestDevelopmentFeaturesStayOptIn` pins both.
