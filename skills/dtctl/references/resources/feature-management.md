# Feature Management (`fm`)

Development tier: the commands exist only after opting in, with
`dtctl config set development.feature-management on` or
`DTCTL_DEVELOPMENT=feature-management` for one run. Without it, `dtctl get fm`
is an unknown command, not a missing feature. Everything sits under the
`feature-management` noun group, alias `fm`: `dtctl <verb> fm <resource>`.

## Model

- **Project**: holds features, release stages, context attributes. Pass
  `--project <key>`, or set a default once:
  `dtctl config set-context <ctx> --fm-project <key>`.
- **Release stage**: an environment a feature is targeted in (`dev`,
  `staging`, `production`). Most feature commands take `--stage`/`-s`.
- **Feature**: has **variants** (default `disabled`,`enabled`) and one or more
  **flags**, each with a value per variant. SDKs evaluate flags.
- **Feature targeting**: per feature and stage, an on/off state plus ordered
  **rules** (numbered from 1). A rule has conditions, a variant (or rollout),
  and evaluation falls through to the default when no rule matches.
- **Context attribute**: a typed attribute rules can reference
  (`targetingKey` is built in).
- **Override** (the app calls this **self-targeting**): serves *you* a chosen
  variant in a stage, only for evaluations carrying one of your targeting
  keys. `self-targeting` works as the noun too.

## Read

```bash
dtctl get fm projects
dtctl get fm features                               # in the default project
dtctl describe fm feature new-checkout              # variants, flags, each stage's on/off
dtctl describe fm feature-targeting new-checkout -s production   # rules in --condition syntax
dtctl get fm release-stages
dtctl get fm context-attributes
dtctl get fm sdk-keys --stage production            # masked; --reveal for full values
dtctl describe fm override                          # your targeting keys and overrides
```

## Write

```bash
# Feature
dtctl create fm feature new-checkout --name "New checkout"
dtctl update fm feature new-checkout --status ACTIVE
dtctl update fm feature new-checkout --owner <user-uuid>   # owners/maintainers are user ids: dtctl get users

# Targeting: on/off and rules, per stage
dtctl enable fm feature-targeting new-checkout -s staging
dtctl create fm feature-targeting-rule new-checkout -s staging --variant enabled \
  --condition 'targetingKey = user-1,user-2'
dtctl create fm feature-targeting-rule new-checkout -s production --variant enabled \
  --bucketing-key account.id --rollout now=10 --rollout +7d=100,linear
dtctl update fm feature-targeting-rule new-checkout 1 -s staging --move-to 2
dtctl delete fm feature-targeting-rule new-checkout 2 -s staging -y

# Your own overrides (allowed at readwrite-mine)
dtctl update fm override --add-targeting-key my-user-id
dtctl update fm override new-checkout -s staging --variant enabled
dtctl delete fm override --all -y
```

- Rollout offsets (`+7d`, also `s m h d w mo y`) count from when the command
  runs, not from the previous step. `describe fm feature-targeting` shows how
  far a linear rollout is now.
- Every write reads first and sends nothing when there is nothing to change.
  A "Nothing to change" result therefore does **not** prove you may change the
  resource: no permission or change-request check ran.
- Deletes ask for confirmation; pass `-y` in agent or plain mode.
- `--expected-version` asserts the version you read, for optimistic locking.

## Round-trip with apply

```bash
dtctl get fm feature new-checkout -o yaml > feature.yaml
dtctl get fm feature-targeting new-checkout -s production -o yaml > targeting.yaml
# edit, then
dtctl apply fm feature -f feature.yaml --show-diff --dry-run
dtctl apply fm feature-targeting new-checkout -s production -f targeting.yaml
```

A file exported before the live object changed is refused as stale; export
again. Dropping an existing rule id needs `--force`.

## Who changed what: audit log

```bash
dtctl history fm feature new-checkout -s production --since 30d
dtctl history fm project
```

It queries `dt.system.events` (`event.kind == "AUDIT_EVENT"`,
`event.provider == "FEATURE_MANAGEMENT"`) and prints the DQL to refine with
`dtctl query`. Needs `storage:system:read` and `storage:buckets:read`.

## Is a flag being evaluated? The evaluation metric

SDKs report evaluations as the metric **`feature_flag.evaluation.count`** (a
count per evaluation interval). Query it with `dtctl query`:

```bash
# Evaluations per feature, stage and variant over the last 7 days
dtctl query 'timeseries evals = sum(feature_flag.evaluation.count),
  by:{feature_flag.project.key, feature_flag.feature.key, feature_flag.release_stage.key, feature_flag.result.variant},
  from:now()-7d
| fieldsAdd total = arraySum(evals)
| fields feature_flag.project.key, feature_flag.feature.key, feature_flag.release_stage.key, feature_flag.result.variant, total
| sort total desc'

# One feature's variant split in production over time
dtctl query 'timeseries evals = sum(feature_flag.evaluation.count),
  by:{feature_flag.result.variant},
  filter:{feature_flag.feature.key == "new-checkout" and feature_flag.release_stage.key == "production"},
  from:now()-24h'

# Evaluation errors, by error type
dtctl query 'timeseries evals = sum(feature_flag.evaluation.count),
  by:{feature_flag.key, error.type},
  filter:{isNotNull(error.type)},
  from:now()-24h'
```

Dimensions: `feature_flag.key` (the flag), `feature_flag.feature.key`,
`feature_flag.project.key`, `feature_flag.release_stage.key`,
`feature_flag.result.variant`, `feature_flag.result.reason`, `error.type`,
`feature_flag.set.id`, `feature_flag.version`, `feature_flag.type`,
`feature_flag.sdk.type`, `feature_flag.sdk.version`,
`feature_flag.provider.name`.

The variant `__default__` means the SDK served the code default (no matching
config, or an error): check `feature_flag.result.reason` and `error.type`.
No series at all for a feature means no SDK evaluated it in that window.
