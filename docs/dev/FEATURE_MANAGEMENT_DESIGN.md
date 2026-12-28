# Feature Management Design

Native Feature Management (FM) resources for dtctl: projects, release stages, features (with their flags), targeting, context attributes, SDK keys, and overrides.

Tracking issue: [#845](https://github.com/Dynatrace/dtctl/issues/845). Jira epic [AI-1127](https://dt-rnd.atlassian.net/browse/AI-1127); this design doc is [AI-1680](https://dt-rnd.atlassian.net/browse/AI-1680), and each phase below links its story.

This doc covers phases 1 and 2, the read and write paths, and is for review before any implementation PR. Decisions 1 to 4 change dtctl-wide conventions and need maintainer sign-off; the rest are summarized. The later phases (change requests, editor and untyped apply, GA) are outlined under [Later Phases](#later-phases); this doc will be updated with their design after phase 2.

---

## Background

Feature Management is the Dynatrace platform service for feature flags. A **feature** is a releasable unit with a set of **variants** (for example `baseline` and `variation-a`) and the typed **flags** those variants set; flags are part of the feature, not a separate resource. Each feature is released through ordered **release stages** (development, staging, production), and its **targeting** in each stage decides whether it is on, which rules pick a variant, and how far each rule's rollout has progressed.

FM is the first dtctl surface with a multi-level hierarchy (project, feature, per-stage targeting) and with optimistic locking on every write. Those two things drive most of the decisions below.

### Resources

| Resource | API path (under the base path) | Identified by | Notes |
|---|---|---|---|
| `project` | `/projects/{p}` | key | Container for everything below |
| `release-stage` | `/projects/{p}/release-stages/{rs}` | key | Ordered; a `guarded` stage needs a change request for targeting changes |
| `feature` | `/projects/{p}/features/{f}` | key | Variants, type, status, owner, and `flags[]` (`BOOLEAN`, `STRING`, `NUMBER` or `JSON`, one value per variant) |
| `feature-targeting` | `/projects/{p}/features/{f}/release-stage-targeting/{rs}` | feature + stage | `enabled` and an ordered list of rules: conditions, the variant or split each serves, an optional rollout |
| `feature-targeting-rule` | the same, one entry in its rules | feature + stage + rule id or position | One rule, written as a read-modify-write of the stage's targeting |
| `context-attribute` | `/projects/{p}/context-attributes/{k}` | key | Evaluation-context attribute rules match on |
| `sdk-key` | `/projects/{p}/release-stages/{rs}/sdk-keys/{k}` | key | Credential an SDK uses to fetch one stage's configuration |
| `override` | `/projects/{p}/my-overrides`, `/projects/{p}/overrides-profile` | caller | The caller's own variant overrides and the targeting keys they apply to |

```
project (--project or context default)
├── release-stage <stage>
│   └── sdk-key <key> --stage <stage>
├── feature <feature>                                             (flags[] inline)
│   └── feature-targeting <feature> --stage <stage>                  (one per feature and stage)
│       └── feature-targeting-rule <feature> <rule> --stage <stage>   (rule by id or position)
├── context-attribute <key>
└── override (yours)
```

### Management API

Base path: `/platform/feature-management/v0.1`, from the public OpenAPI spec. Everything is addressed by tenant-unique, user-chosen keys except targeting rules, which have only a service-generated `id`. Every update and delete takes an `optimistic-locking-version` and returns 409 when it is stale.

---

## Command Surface

Every FM resource sits under a `feature-management` group on each verb, with `fm` as its alias (the examples use the alias), like the existing `aws` / `azure` / `gcp` groups (decision 1). The examples assume the context has a default project; any `fm` command takes `--project` to override it.

### project

*The top-level container for features, release stages, context attributes and SDK keys. Nearly every FM command works inside one.*

```bash
dtctl get fm projects
dtctl describe fm project checkout
dtctl create fm project checkout --name "Checkout" --description "Checkout flows"
dtctl create fm project -f project.yaml
dtctl update fm project checkout --owner checkout-team
dtctl delete fm project checkout

dtctl config set-context prod --fm-project checkout   # default project for this context
```

### release-stage

*An environment a feature is released through, such as development, staging or production, in a set order.*

```bash
dtctl get fm release-stages
dtctl describe fm release-stage production
dtctl create fm release-stage canary --name "Canary" --type PRODUCTION
dtctl update fm release-stage canary --description "5% of production traffic"
dtctl update fm release-stage canary --display-order 2   # 2nd among stages of its type, from 1
dtctl delete fm release-stage canary
```

`--display-order` numbers from 1 like rule positions, and dtctl converts it to the API's 0-based `displayOrder`. Reordering several stages is one write per stage; a rerun finishes a reorder that stopped partway.

### feature

*A releasable unit of work: its variants, its flags, and its lifecycle status. A flag is a typed value with one value per variant; it is what SDKs evaluate.*

```bash
dtctl get fm features
dtctl describe fm feature new-checkout                     # variants, flags[], and what each stage serves
dtctl create fm feature new-checkout --name "New checkout" --type RELEASE --variants baseline,variation-a
dtctl create fm feature new-checkout -f feature.yaml       # variants and flags[] from the file
dtctl update fm feature new-checkout --add-variant variation-b --flag-value new-checkout=true --flag-value checkout-layout=express
dtctl update fm feature new-checkout --add-flag checkout-layout --flag-type STRING \
  --variant-value baseline=classic --variant-value variation-a=express
dtctl get fm feature new-checkout -o yaml > feature.yaml   # change several things, then
dtctl apply fm feature -f feature.yaml --show-diff         # one write (decision 4)
dtctl update fm feature new-checkout --status ARCHIVED
dtctl update fm feature new-checkout --owner checkout-team --maintainers alice,bob --description "One-page checkout"
dtctl delete fm feature new-checkout
```

### feature-targeting

*Per feature and release stage: whether targeting is on, and the ordered rules that pick a variant. Each rule has conditions that must all match, the variant or split it serves, and an optional rollout.*

Every stage of a feature always has a targeting. `feature-targeting` is the whole stage: reads, on/off, and a whole-stage `apply`. `feature-targeting-rule` (alias `targeting-rule`, used below) is one rule in it, with `create`, `update` and `delete` (decision 2). A targeting can have no rules and still be on; every request then gets the default defined in code. Rules are evaluated in order. A rule with no conditions and no rollout matches every request and shadows the rules after it, so dtctl warns about it, and a new rule created without `--position` goes in front of the first such rule (or last when there is none), since every stage starts with an "all requests" rule; a rollout compiles to a match condition server-side, so requests outside the percentage, before the first step, or without the bucketing attribute fall through to the next rule.

```bash
dtctl get fm feature-targeting new-checkout                          # every stage: on/off and its rules
dtctl get fm feature-targeting new-checkout -s production            # one stage
dtctl describe fm feature-targeting new-checkout -s production       # one stage, the way the UI shows it

# Turn targeting on or off in one release stage
dtctl disable fm feature-targeting new-checkout --stage production
dtctl enable fm feature-targeting new-checkout --stage production

# A list of users, then add and remove one
dtctl create fm targeting-rule new-checkout --stage production --variant variation-a \
  --condition 'targetingKey = user-1,user-2' --position 1   # place it first
dtctl update fm targeting-rule new-checkout 1 --stage production \
  --add-condition-values 'targetingKey = user-3' --remove-condition-values 'targetingKey = user-1'
dtctl update fm targeting-rule new-checkout 1 --stage production \
  --add-condition 'country!=us' --remove-condition 'plan.tier'   # rows: add one, drop every row on a key

# Percentage rollout of all requests, bucketed per account
dtctl create fm targeting-rule new-checkout --stage production --variant variation-a \
  --bucketing-key account.id --rollout now=10 --rollout +1d=50,linear --rollout +3d=100
dtctl update fm targeting-rule new-checkout a93d07e1 --stage production --rollout now=0   # roll back

# Typed conditions, all of which must match
dtctl create fm targeting-rule new-checkout --stage production --variant variation-a \
  --condition 'plan.tier = enterprise,pro' --condition 'app.version >= 2.3.0'

dtctl update fm targeting-rule new-checkout 2 --stage production --move-to 1   # move to the top
dtctl delete fm targeting-rule new-checkout 2 --stage production               # remove one rule
dtctl delete fm targeting-rule new-checkout --stage staging --all              # remove every rule; asks first

# Several rule changes in one write, for anything the rule flags don't cover (decision 4)
dtctl get fm feature-targeting new-checkout --stage staging -o yaml > staging.yaml
dtctl apply fm feature-targeting new-checkout --stage staging -f staging.yaml --show-diff
```

Targeting is per stage, so `get` prints one summary row per stage, then each stage's rules the way the UI shows them, with conditions in `--condition` syntax so they can be copied into a command. `-s <stage>` limits both to that stage:

```text
$ dtctl get fm feature-targeting new-checkout
STAGE        TARGETING      RULES  VERSION
development  off            0      2
staging      on, no rules   0      3
production   on             2      6

production (on, v6)
#  ID        CONDITIONS                    VARIANT      ROLLOUT
1  6f1c2b9e  targetingKey = user-1,user-2  variation-a  -
2  a93d07e1  all requests                  variation-a  10% -> 50% (linear) -> 100%
```

### context-attribute

*A declared attribute of the evaluation context, such as `plan.tier`, that targeting rules can match on.*

```bash
dtctl get fm context-attributes
dtctl describe fm context-attribute plan-tier   # features whose rule conditions or bucketing key use it
dtctl create fm context-attribute plan-tier --name "Plan tier" --type STRING --context-key plan.tier
dtctl update fm context-attribute plan-tier --description "Customer plan tier"
dtctl delete fm context-attribute plan-tier     # the service refuses while a rule uses it
```

### sdk-key

*The credential an SDK uses to fetch one release stage's flag configuration.*

```bash
dtctl get fm sdk-keys                                             # every stage; secret part masked
dtctl get fm sdk-keys --stage production --type server --reveal   # full keys; reuse one before creating
dtctl create fm sdk-key --stage production --type server          # prints the full key; hints if one of that type exists
dtctl delete fm sdk-key <sdk-key> --stage production              # full key or its public identifier
```

### override

*Your own variant overrides, applied only to evaluations that carry your targeting keys, for testing a variant without changing targeting for anyone else.*

```bash
dtctl describe fm override                                    # your targeting keys plus every override
dtctl get fm overrides                                        # your overrides across the project
dtctl get fm override new-checkout                            # your override per stage for one feature
dtctl update fm override --add-targeting-key my-user-id       # no feature: your targeting keys
dtctl update fm override --targeting-key my-user-id,my-device-id    # replace the list
dtctl update fm override new-checkout --stage staging --variant variation-a
dtctl update fm override new-checkout --stage staging --clear
dtctl delete fm override new-checkout
dtctl delete fm override --all
dtctl delete fm override --targeting-key my-device-id         # remove some of your targeting keys
dtctl delete fm override --all-targeting-keys                 # clear your targeting keys
```

Singular and plural are aliases, as everywhere in dtctl. `self-targeting` is an alias of `override`. Without a feature, `update` takes only `--targeting-key` (replaces the list; repeatable or comma-separated) / `--add-targeting-key` / `--remove-targeting-key`; with one, only `--stage`, `--variant` and `--clear`. Any other mix is an error.

### history

*Who changed what, from the platform audit log.*

```bash
dtctl history fm project                                       # changes across the project
dtctl history fm feature new-checkout -s production --since 7d # one feature, one stage
```

Read-only, under the existing `history` verb. It queries `dt.system.events` (Feature Management audit events) scoped by project, feature and stage; `--since`, `--until` and `--limit` work as on `get workflow-executions`, and the table prints the DQL as a `dtctl query` hint. It needs `storage:system:read` and `storage:buckets:read`, which login already requests. Events can take a minute or more to appear.

---

## Design Decisions

The first four change dtctl-wide conventions and need maintainer sign-off.

### 1. A `feature-management` command group (`fm`), with `--project` and a context default (needs sign-off)

Every FM resource is a subcommand of a `feature-management` group on each verb, with `fm` as the alias, following dtctl's long-name-canonical convention (`extension-config` / `ext-config`), like the `aws` / `azure` / `gcp` groups (`internal/cmd/get_providers.go`). Names like `project`, `release-stage`, `sdk-key` and `override` mean nothing outside FM and would otherwise claim generic nouns at the top of every verb.

Every path is project-scoped. The project is a persistent `--project` flag on the `fm` groups with a per-context default, the kubectl `--namespace` model: it is ambient. Features and stages vary per command, so they stay explicit per command: a feature is a positional, and a stage is always `--stage` (`-s`), never defaulted (`feature-targeting <feature> --stage <s>`, `sdk-key <key> --stage <s>`). `--stage` is optional on `get` and lists every stage. Resolution is `--project`, then the context default, then an error that says how to set one. Project commands take the project as their argument instead and ignore the default, so a fresh context can list and create projects.

The default is a nested block on the context, a config-contract change (see [CONFIG_CONTRACT.md](CONFIG_CONTRACT.md)), set with `dtctl config set-context <ctx> --fm-project <project>`:

```yaml
contexts:
  - name: prod
    context:
      environment: https://abc12345.apps.dynatrace.com
      feature-management:
        project: checkout
```

### 2. Targeting rules are written one at a time, as their own noun (needs sign-off)

Targeting changes are the riskiest FM writes, so each one is an explicit command that says what it changes and in which stage, rather than a whole-stage file: `create` / `update` / `delete fm feature-targeting-rule <feature> [<rule>] --stage <s>` change one rule, and `enable` / `disable fm feature-targeting <feature> --stage <s>` turn a release stage's targeting on or off. `apply fm feature-targeting -f` covers anything else (decision 4).

- **Two nouns, one API resource.** A stage's targeting always exists and the API has no create or delete for it; its only parts are `enabled` and the rules. So `feature-targeting` is the stage (`get`, `describe`, `enable`, `disable`, `apply -f`), and `feature-targeting-rule` (alias `targeting-rule`) is one rule (`create`, `update`, `delete`), so each verb means what it says. Rules are read through `get fm feature-targeting`. `delete fm feature-targeting-rule --all` clears every rule, asks first, and keeps the stage on or off as it was. `create`, `update` and `delete fm feature-targeting` fail with a hint naming `feature-targeting-rule`.
- **Addressing.** Rules have no key, so the rule is a positional after its feature: a rule id, a unique id prefix, or a position. `create` takes `--position N` to place the new rule exactly (N = count+1 appends); without it, the rule goes in front of the first rule with no conditions and no rollout, or last when there is none, and `update --move-to N` moves a rule. Positions number from 1, as in the UI and as dtctl numbers lines and columns, and `get` and `describe` show the same numbers. A plain number is always a position, never an id prefix. Positions shift on reorder, so scripts and agents should use ids.
- **Safety.** Every write is a read-modify-write of the whole stage that preserves every rule `id`, since a new id re-buckets users. `--stage` (`-s`) is required and never defaulted, so the stage is always visible in the command. Rollback (`--rollout now=0`) is safe unattended: a no-op exits 0, and a 409 is retried once. The retry targets the rule id the first read resolved, not the position, and fails if that rule is gone; a `create --position N` retry places the new rule in front of the rule that was at N on the first read.
- **Conditions.** A rule's conditions are rows that must all match (the API's `conditions[]`), and a rule can hold several rows on one key. Rows follow the grammar below, with operators by the attribute's value type. `create` takes `--condition`; `update` changes rows with `--add-condition`, `--remove-condition` (`'k'` matches every row on the key, `'k op'` the rows with that operator, `'k op v,...'` the row with exactly those values), `--clear-conditions`, and `--add-condition-values` / `--remove-condition-values 'k op v'` for the values in one row, which fail if no row or several rows have that key and operator. `--clear-conditions` combines only with `--add-condition`, to replace every row. Removes run before adds.

  ```text
  condition = key [ws] op [ws] [values]      symbolic ops: spaces optional; word ops: spaces required
  op        = = != > >= < <= ^ ~             (by value type)
            | contains !contains starts-with ends-with empty !empty exists !exists before after between
  values    = value { "," value }
  value     = bare | "quoted"                bare: no comma or quote, trimmed
                                             quoted: any text, with \" and \\ as escapes
  ```

- **Serve and rollout.** `--variant` serves a variant, or a split (`--variant a=50,b=50`) once the service supports it. `--rollout <time>=<pct>[,linear]` takes `now`, an offset like `+1d` (counted from when the command runs), an RFC 3339 time with a zone, or Unix seconds, resolved to UTC client-side; a time with no zone is an error. `DATE_TIME` condition values take the same forms.
- **Output.** `get` and `describe` print rules as the UI does, with conditions in `--condition` syntax, so what an agent reads is what it can write. `-o json` is the API's rules unchanged.

### 3. Resource names (needs sign-off)

- **`feature-targeting`** for the API's `release-stage-targeting`, and **`feature-targeting-rule`** for one of its rules. dtctl names child resources after their parent, like `extension-config`, and targeting belongs to a feature.
- **One `override` resource** covering both your variant overrides and the targeting keys they apply to, which the API splits into two resources but are only useful together. The feature argument decides which part a command acts on.

### 4. Several changes in one write: `apply fm <resource> -f` (needs sign-off)

Changes that the flags can't express, or that should land together, go through a typed apply: `apply fm feature -f <file>` and `apply fm feature-targeting <feature> -s <stage> -f <file>`. Export with `get -o yaml`, change the file, apply it as one write.

- **Atomic.** The file keeps the version it was exported with, so if the object changed since, the write fails with a 409 and nothing is applied.
- **Checked first.** dtctl runs the same checks as the write commands before sending: variants exist, condition types match, splits total 100, rollout steps are valid, and every flag has a value for every variant.
- **Rule ids.** New rules have no id, and reordering is moving entries in the list. Dropping or changing an existing rule's id re-buckets users, so `--show-diff` flags it and the apply refuses it without `--force`.
- **Shape.** The file is the API's read model (`valueType`, API operators, epoch seconds) plus a flat `kind` field that `get -o yaml` / `-o json` add from phase 1, for example `kind: feature-management/feature`. Typed apply checks it, fails on a wrong or unknown `kind`, accepts a file without one (the subcommand already names the resource), and strips it before sending. Field sniffing can't tell FM payloads apart, and their own `type` field would hit the generic document fallback, so the marker is what lets the untyped `apply -f` in phase 4 take files exported today. Until then, the untyped `apply -f` refuses a file with an FM `kind` before any API call, with a hint naming the typed command.
- **Parents.** The feature positional and `--stage` stay required, so the target is visible in the command for approval policy. A file whose `projectKey`, `featureKey` or `releaseStageKey` disagrees with the command fails and changes nothing.
- **One stage per file.** `get fm feature-targeting <feature> -o yaml` without `-s` prints one YAML document per stage; typed apply takes exactly one, and a file with several fails with a hint to export with `-s <stage>`.
- **Flags.** `--dry-run` and `--show-diff`; `--bundle` arrives with change requests in phase 3.
- **Hooks.** The configured pre- and post-apply hooks run as they do for `apply -f`, with the file's `kind` as the resource type, behind the same capability gate, `--no-hooks` and `--dry-run` behavior.

Not chosen: a kubectl-style `--local -f`, a client-side draft, and change-request bundles as a batching tool.

### Other decisions

| Decision | Choice | Rationale |
|---|---|---|
| Identifiers | Keys, with names accepted on a 404 | Keys are user-chosen and tenant-unique. Never dispatched on shape, since the key pattern also matches a UUID. |
| Optimistic locking | `update` reads, merges and sends the version it read, and `apply -f` sends the file's; `--expected-version` asserts one (`--version` already means the extension version) | Every FM write takes a version. A 409 maps to a typed "changed since read; re-run" error. |
| Merge | On the raw JSON from the GET, not generated structs | Full-replace endpoints clear omitted fields, so an older dtctl would silently drop fields added later. |
| `update` vs `apply` | `update` sets fields from flags; `apply -f` writes an exported object | Status, a stage's display order and adding or removing variants and flags are `update` flags; several changes to other fields are `apply -f`. `edit` arrives in phase 4. |
| Descriptive feature edits | `update fm feature --name/--description/--owner/--maintainers` use the metadata endpoint | It has its own `features.metadata:write` scope, so it can't be mixed with `--status` or the variant and flag options. |
| Variants and flags | `update fm feature --add-variant` / `--remove-variant` / `--add-flag` / `--remove-flag`, combinable in one write | One full feature update. Combining them with `--status` or the descriptive flags is an error, since those use other endpoints. Every flag needs a value for every variant on update, since update fills nothing; on `create fm feature`, `--variant-value` takes one per variant or none, and a partial set is rejected because create stores it as given. Each value flag is named after its key, `--<key>-value <key>=<value>`: `--variant-value <variant>=<value>` for a flag's values (`create`, `--add-flag`), `--flag-value <flag>=<value>` for a new variant's values (`--add-variant`). dtctl adds no rules of its own: the service refuses `--remove-variant` only while an enabled stage serves it, and dtctl warns about disabled stages that still name it. |
| SDK key values | `get` masks the secret part unless `--reveal`; `create` prints the full key | The list endpoint returns full keys, and only the public identifier is log-safe. `delete` takes either. dtctl never stores a key. `-v` and `--debug` logging redact the secret part of SDK keys in response bodies and in the delete path, with tests for each level. |
| Overrides | Writes need read scopes only, but still go through `SetupWithSafety` | They change only the caller's own state. `update fm override` keeps the other stages, since the API's `PUT` replaces them all. |
| Guarded stages | Direct writes fail with a hint | They need a change request, which arrives in phase 3. |
| Safety levels | `readwrite-mine` allows only your own overrides; project, release-stage and SDK key delete need `dangerously-unrestricted` | FM config is shared, so FM creates are checked as shared updates, and the three deletes use the `delete bucket` gate (`OperationDeleteBucket`). Login picks the OAuth scopes from the level, so those deletes need `dtctl auth login --safety-level dangerously-unrestricted`. |

---

## Stability Tiers

FM commands start in the `development` tier, like `account`: each verb gets an `fm` group attached with `addDevelopmentCommand(<verb>Cmd, <fmGroupCmd>, "feature-management")`, visible only after `dtctl config set development.feature-management on`.

| Tier | When |
|---|---|
| `development` | While phases 1 and 2 are being built |
| `experimental` | Once the write path (phase 2) is working and tested |
| `stable` | After the FM API reaches GA (targeted for February 2027), with the `nativeCoverage` entry |

The `sdk/api/featuremanagement` Go API stays stable across releases even while the CLI is `experimental`, since other Go code imports it.

## Scopes

Tracked in [AI-1674](https://dt-rnd.atlassian.net/browse/AI-1674).

`internal/auth/resource_scopes.go` gets one entry per resource, keyed by the canonical group-qualified name (`feature-management/project`, `feature-management/feature`, ...), the same as `kind`, mapping to the matching `feature-management:<resource>:read|write|delete` scopes. A targeting rule delete is a targeting update, so it needs `release-stage-targetings:write` (`feature-management/feature-targeting-rule` shares the `feature-management/feature-targeting` scopes), and overrides need only `projects:read`, `features:read` and `release-stages:read`.

The scope catalog, `--check-scopes`, the agent-mode preflight and `engine.Parse` look up the group-qualified name for leaves under the `fm` group, since today they use the leaf name alone; tests cover nested FM commands in each.

Each write command also lists the read scopes its read-modify-write needs (a targeting rule write reads the stage, the feature and the context attributes), and `readwrite-all` requests `features.metadata:write` for descriptive feature updates.

`readonly` and `readwrite-mine` request the read scopes only, `readwrite-all` adds write and delete, and the project, release-stage and SDK key delete scopes are added only for `dangerously-unrestricted`, like `bucket`. `features.metadata:write` covers the descriptive `update fm feature` path. The dtctl OAuth clients already allow these scopes. [docs/TOKEN_SCOPES.md](../TOKEN_SCOPES.md) is updated in phase 1 for platform tokens.

---

## Implementation Phases

### Phase 1: Read path

Jira: [AI-1675](https://dt-rnd.atlassian.net/browse/AI-1675)

**Goal**: `get` and `describe` for every resource.

- `sdk/api/featuremanagement`, one package for the whole surface, types generated from the public OpenAPI document.
- `internal/resources/featuremanagement` handlers, `get` / `describe` for project, release-stage, feature (with `flags[]`), feature-targeting (with its rules), context-attribute, sdk-key (secret masked unless `--reveal`) and override.
- `--project` and the context default (decision 1).
- The `kind` marker on `get -o yaml` / `-o json` output (decision 4).
- Scopes, resolver, golden tests with synthetic data, docs.

### Phase 2: Write path

Jira: [AI-1676](https://dt-rnd.atlassian.net/browse/AI-1676)

**Goal**: every write, targeting first; promotion to `experimental` once the write path is working and tested.

- `create` / `update` / `delete fm feature-targeting-rule` and `enable` / `disable fm feature-targeting` first (decision 2), starting with `=` on string keys; the other operators and value types follow.
- `create`, `update` and `delete` for every resource with read-modify-write and safety checks, including override writes.
- `apply fm feature -f` and `apply fm feature-targeting -f` with `--dry-run` and `--show-diff` (decision 4).
- `history fm project` and `history fm feature` over the audit log.
- `classify.go` entries mapping project, release-stage and SDK key `DELETE` to `OperationDeleteBucket`.

### Later Phases

Planned, and designed in an update to this doc after phase 2:

- **Phase 3: change requests** ([AI-1677](https://dt-rnd.atlassian.net/browse/AI-1677)). Change-request bundles (`get` / `describe` / `create fm change-request-bundle`, `exec fm change-request-bundle --action publish`), a `--bundle <id>` option on the targeting and feature writes so they propose a change instead of applying it, which is how guarded stages are written, and the API's allowed-operations info in `describe` and `--agent` output.
- **Phase 4: editor and untyped apply** ([AI-1677](https://dt-rnd.atlassian.net/browse/AI-1677)). `edit` for every FM resource, `apply` for the others, and untyped `dtctl apply -f`, which checks the `kind` marker (decision 4) before any field sniffing, with a matching update to [APPLY_TYPE_DETECTION.md](APPLY_TYPE_DETECTION.md).
- **Phase 5: GA.** `experimental` to `stable` with the `nativeCoverage` entry, after the FM API reaches GA.

---

## Open Questions

1. Is the nested `feature-management` context block, with `--fm-project` on `config set-context`, acceptable (decision 1)?
2. Nothing in `sdk/api` uses codegen today. Any objection to generating the FM types from the public OpenAPI document, or a preferred generator?
3. The checker's refusal for `OperationDeleteBucket` says "bucket deletion". Should it be generalized for project, release-stage and SDK key delete, or should they get a sibling operation with the same gate?
4. Are typed `apply fm feature -f` and `apply fm feature-targeting -f` subcommands acceptable alongside the untyped `apply -f` (decision 4)?
