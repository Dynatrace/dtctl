# Token Scopes Reference

This document lists the Dynatrace platform token scopes required for each safety level. Copy the scope list for your desired safety level when creating a token in Dynatrace.

> **Note**: Safety levels are client-side only. The token scopes you configure in Dynatrace are what actually controls access. Configure your tokens with the minimum required scopes for your use case.
>
> **Ownership checks are also client-side**: The `readwrite-mine` safety level and `--mine` flag work by comparing the resource owner ID with your user ID locally. The Dynatrace API does not enforce ownership restrictions—if your token has write access, you can modify any resource that is shared with a user. The ownership check is a convenience feature to prevent accidental modifications to shared resources.
>
> **Machine-readable source of truth**: The per-level lists and the per-resource scopes below are derived from a single canonical table (`internal/auth/resource_scopes.go`); `GetScopesForSafetyLevel` and the command catalog both read from it, so they cannot drift. `dtctl commands -o json` exposes that table as a top-level `resource_scopes` object plus per-command `required_scopes_by_resource`, and `dtctl commands [filter] --required-scopes` prints the minimal scope union for a command set. Prefer these over hand-copying this document when provisioning tokens programmatically.

## Quick Reference

| Safety Level               | Use Case                               | Token Type        |
| -------------------------- | -------------------------------------- | ----------------- |
| `readonly`                 | Production monitoring, troubleshooting | Read-only token   |
| `readwrite-mine`           | Personal development, sandbox          | Standard token    |
| `readwrite-all`            | Team environments, administration      | Standard token    |
| `dangerously-unrestricted` | Dev environments, bucket management    | Full access token |

For creating platform tokens, see [Dynatrace Platform Tokens documentation](https://docs.dynatrace.com/docs/manage/identity-access-management/access-tokens-and-oauth-clients/platform-tokens).

## Recommended Scopes by Safety Level

### `readonly`

Read-only access for production monitoring and troubleshooting.

This level does not include the Live Debugger write scope `dev-obs:breakpoints:set`.

This level includes `davis:analyzers:execute`, because `dtctl verify analyzer` calls the analyzer's validate endpoint, which requires that scope. The scope also lets a `readonly` login run `dtctl exec analyzer`, a read-shaped analysis that the `readonly` safety level allows.

```
document:documents:read,
document:direct-shares:read,
document:trash.documents:read,
automation:workflows:read,
slo:slos:read,
slo:objective-templates:read,
settings:schemas:read,
settings:objects:read,
app-settings:objects:read,
extensions:definitions:read,
extensions:configurations:read,
storage:logs:read,
storage:events:read,
storage:metrics:read,
storage:spans:read,
storage:bizevents:read,
storage:entities:read,
storage:smartscape:read,
storage:system:read,
storage:security.events:read,
storage:application.snapshots:read,
storage:user.events:read,
storage:user.sessions:read,
storage:user.replays:read,
storage:profiles:read,
storage:buckets:read,
storage:bucket-definitions:read,
storage:fieldsets:read,
storage:fieldset-definitions:read,
storage:files:read,
storage:filter-segments:read,
iam:users:read,
iam:groups:read,
notification:notifications:read,
davis:analyzers:read,
davis:analyzers:execute,
app-engine:apps:run,
app-engine:edge-connects:read,
openpipeline:configurations:read,
environment-api:dashboard-3rdgen-migration:execute
```

### `readwrite-mine`

Create and manage your own resources in sandbox/development environments.

```
document:documents:read,
document:documents:write,
document:documents:delete,
document:direct-shares:read,
document:direct-shares:write,
document:direct-shares:delete,
document:trash.documents:read,
document:trash.documents:restore,
automation:workflows:read,
automation:workflows:write,
automation:workflows:run,
document:environment-shares:read,
document:environment-shares:write,
document:environment-shares:claim,
document:environment-shares:delete,
dev-obs:breakpoints:set,
slo:slos:read,
slo:slos:write,
slo:objective-templates:read,
settings:schemas:read,
settings:objects:read,
settings:objects:write,
app-settings:objects:read,
extensions:definitions:read,
extensions:definitions:write,
extensions:configurations:read,
extensions:configurations:write,
storage:logs:read,
storage:events:read,
storage:metrics:read,
storage:spans:read,
storage:bizevents:read,
storage:entities:read,
storage:smartscape:read,
storage:system:read,
storage:security.events:read,
storage:profiles:read,
storage:buckets:read,
storage:bucket-definitions:read,
storage:bucket-definitions:write,
storage:files:read,
storage:files:write,
storage:filter-segments:read,
storage:filter-segments:write,
iam:users:read,
iam:groups:read,
notification:notifications:read,
davis:analyzers:read,
davis:analyzers:execute,
davis-copilot:conversations:execute,
app-engine:apps:run,
app-engine:functions:run,
app-engine:edge-connects:read,
openpipeline:configurations:read,
email:emails:send,
environment-api:dashboard-3rdgen-migration:execute
```

### `readwrite-all`

Full resource management for team environments (no data deletion; document deletes are soft — moved to trash).

```
document:documents:read,
document:documents:write,
document:documents:delete,
document:documents:admin,
document:direct-shares:read,
document:direct-shares:write,
document:direct-shares:delete,
document:environment-shares:read,
document:environment-shares:write,
document:environment-shares:claim,
document:environment-shares:delete,
document:trash.documents:read,
document:trash.documents:restore,
automation:workflows:read,
automation:workflows:write,
automation:workflows:run,
automation:workflows:admin,
settings:objects:admin,
dev-obs:breakpoints:set,
slo:slos:read,
slo:slos:write,
slo:objective-templates:read,
settings:schemas:read,
settings:objects:read,
settings:objects:write,
app-settings:objects:read,
extensions:definitions:read,
extensions:definitions:write,
extensions:configurations:read,
extensions:configurations:write,
storage:logs:read,
storage:logs:write,
storage:events:read,
storage:events:write,
storage:metrics:read,
storage:metrics:write,
storage:spans:read,
storage:bizevents:read,
storage:entities:read,
storage:smartscape:read,
storage:system:read,
storage:security.events:read,
storage:application.snapshots:read,
storage:user.events:read,
storage:user.sessions:read,
storage:user.replays:read,
storage:profiles:read,
storage:buckets:read,
storage:buckets:write,
storage:bucket-definitions:read,
storage:bucket-definitions:write,
storage:fieldsets:read,
storage:fieldset-definitions:read,
storage:files:read,
storage:files:write,
storage:filter-segments:read,
storage:filter-segments:write,
iam:users:read,
iam:groups:read,
notification:notifications:read,
notification:notifications:write,
davis:analyzers:read,
davis:analyzers:execute,
davis-copilot:conversations:execute,
davis-copilot:nl2dql:execute,
davis-copilot:dql2nl:execute,
davis-copilot:document-search:execute,
app-engine:apps:install,
app-engine:apps:run,
app-engine:apps:delete,
app-engine:functions:run,
app-engine:edge-connects:read,
openpipeline:configurations:read,
app-engine:edge-connects:write,
email:emails:send,
environment-api:dashboard-3rdgen-migration:execute
```

### `dangerously-unrestricted`

Full admin access including data deletion and bucket management.

```
document:documents:read,
document:documents:write,
document:documents:delete,
document:documents:admin,
document:direct-shares:read,
document:direct-shares:write,
document:direct-shares:delete,
document:environment-shares:read,
document:environment-shares:write,
document:environment-shares:claim,
document:environment-shares:delete,
document:trash.documents:read,
document:trash.documents:restore,
document:trash.documents:delete,
automation:workflows:read,
automation:workflows:write,
automation:workflows:run,
automation:workflows:admin,
settings:objects:admin,
dev-obs:breakpoints:set,
slo:slos:read,
slo:slos:write,
slo:objective-templates:read,
settings:schemas:read,
settings:objects:read,
settings:objects:write,
settings:objects:admin,
app-settings:objects:read,
extensions:definitions:read,
extensions:definitions:write,
extensions:configurations:read,
extensions:configurations:write,
storage:logs:read,
storage:logs:write,
storage:events:read,
storage:events:write,
storage:metrics:read,
storage:metrics:write,
storage:spans:read,
storage:bizevents:read,
storage:entities:read,
storage:smartscape:read,
storage:system:read,
storage:security.events:read,
storage:application.snapshots:read,
storage:user.events:read,
storage:user.sessions:read,
storage:user.replays:read,
storage:profiles:read,
storage:buckets:read,
storage:buckets:write,
storage:bucket-definitions:read,
storage:bucket-definitions:write,
storage:bucket-definitions:delete,
storage:bucket-definitions:truncate,
storage:fieldsets:read,
storage:fieldset-definitions:read,
storage:fieldset-definitions:write,
storage:files:read,
storage:files:write,
storage:files:delete,
storage:filter-segments:read,
storage:filter-segments:write,
storage:filter-segments:share,
storage:filter-segments:delete,
storage:filter-segments:admin,
storage:records:delete,
iam:users:read,
iam:groups:read,
iam:policies:read,
notification:notifications:read,
notification:notifications:write,
davis:analyzers:read,
davis:analyzers:execute,
davis-copilot:conversations:execute,
davis-copilot:nl2dql:execute,
davis-copilot:dql2nl:execute,
davis-copilot:document-search:execute,
app-engine:apps:install,
app-engine:apps:run,
app-engine:apps:delete,
app-engine:functions:run,
app-engine:edge-connects:read,
openpipeline:configurations:read,
app-engine:edge-connects:write,
app-engine:edge-connects:delete,
email:emails:send,
environment-api:dashboard-3rdgen-migration:execute
```

---

## Scopes by resource

Required scopes for every resource are generated from the CLI below (grouped by access level), and each resource page under [`resources/`](resources/) lists its own **Required token scopes** table.

### Flags that need an extra scope

A few flags reach a second API, so they need a scope the resource itself does not. `dtctl --check-scopes` accounts for them, reporting the requirement of the command line you actually typed:

| Command | Flag | Extra scope |
| --- | --- | --- |
| `dtctl get documents` / `dashboards` / `notebooks` | `--admin-access` | `document:documents:admin` |
| `dtctl get workflows` / `workflow-executions` / `workflow-execution-task-result` | `--admin-access` | `automation:workflows:admin` |
| `dtctl describe workflow` / `workflow-execution` | `--admin-access` | `automation:workflows:admin` |
| `dtctl edit workflow` | `--admin-access` | `automation:workflows:admin` |
| `dtctl delete workflow` | `--admin-access` | `automation:workflows:admin` |
| `dtctl history workflow` | `--admin-access` | `automation:workflows:admin` |
| `dtctl restore workflow` | `--admin-access` | `automation:workflows:admin` |
| `dtctl logs workflow-execution` | `--admin-access` | `automation:workflows:admin` |
| `dtctl get settings` | `--admin-access` | `settings:objects:admin` |
| `dtctl describe settings` | `--admin-access` | `settings:objects:admin` |
| `dtctl edit settings` | `--admin-access` | `settings:objects:admin` |
| `dtctl delete settings` | `--admin-access` | `settings:objects:admin` |
| `dtctl update extension` / `extensions` | `--with-configurations` | `extensions:configurations:read`, `extensions:configurations:write` |
| `dtctl unshare document` / `dashboard` / `notebook` | `--user`, `--group` | `document:direct-shares:write` |
| `dtctl unshare document` / `dashboard` / `notebook` | `--all` | `document:direct-shares:delete` |

Without the extra scope the flag fails with `403 Insufficient permissions`, while the same command without it succeeds — which is why the scope is not declared on the resource. `dtctl unshare` always needs `--user`, `--group` or `--all`. With only `--user`/`--group` it writes the direct share and needs the write scope; with only `--all` it deletes the share and needs the delete scope. A command line that sets `--all` together with `--user` or `--group` asks for both scopes.

`dtctl auth login` requests `document:documents:admin` at the `readwrite-all` and `dangerously-unrestricted` safety levels (not at `readonly` or `readwrite-mine`, which exist to keep other users' documents out of reach). The scope alone is not enough: the tenant's IAM policy must also grant the `document:documents:admin` permission — a user without it can still log in, the API just keeps refusing `--admin-access`. OAuth sessions created before dtctl requested the scope do not carry it; run `dtctl auth login` again to pick it up.

The workflow commands' `--admin-access` (Workflow admin mode in the Workflows app), and `dtctl apply --admin-access` for a workflow file, work the same way with `automation:workflows:admin`: login requests it at the same two levels, the tenant's IAM policy must grant the permission of the same name, and without either the Automation API answers `403 Only admins can request admin access.` The safety level does not substitute for it: even `dangerously-unrestricted` only decides what dtctl will attempt, so a workflow you neither own nor were shared stays a `403 Only workflow owner can perform this action` until you pass `--admin-access`.

The settings commands' `--admin-access`, and `dtctl apply --admin-access` for a settings object, do the same for the Settings API with `settings:objects:admin`: login requests it at the same two levels, the tenant's IAM policy must grant the permission of the same name, and without either the API answers `403 Missing permission settings:objects:admin`. Without the flag, a schema with owner-based access control (OpenPipeline pipelines, for one) lists only the objects you own or were shared, and refuses to change the others.

### Scopes of development-tier commands

A development-tier command is not registered until you opt in to its feature (see [Stability](STABILITY.md)), and neither are its scopes: `dtctl auth login` requests them only while the feature is enabled, so a login without the opt-in asks for exactly the scopes it did before the command existed. They are also left out of the generated tables below.

| Feature | Commands | Scopes requested at login when enabled |
| --- | --- | --- |
| `feature-management` | `dtctl get feature-management`, `dtctl describe feature-management` and their subcommands (alias `fm`) | `feature-management:projects:read`, `feature-management:release-stages:read`, `feature-management:features:read`, `feature-management:release-stage-targetings:read`, `feature-management:context-attributes:read`, `feature-management:sdk-keys:read` |
| `feature-management` | `dtctl create\|update\|delete fm feature-targeting-rule ...`, `dtctl enable\|disable fm feature-targeting ...` | `feature-management:release-stage-targetings:write`, at the `readwrite-all` and `dangerously-unrestricted` safety levels only |
| `feature-management` | `dtctl create\|update\|delete fm feature ...` | `feature-management:features:write`, `feature-management:features:delete`, `feature-management:features.metadata:write`, at the `readwrite-all` and `dangerously-unrestricted` safety levels only |
| `feature-management` | `dtctl create\|update fm project ...` | `feature-management:projects:write`, at the `readwrite-all` and `dangerously-unrestricted` safety levels only |
| `feature-management` | `dtctl delete fm project ...` | `feature-management:projects:delete`, at the `dangerously-unrestricted` safety level only |
| `feature-management` | `dtctl create\|update fm release-stage ...` | `feature-management:release-stages:write`, at the `readwrite-all` and `dangerously-unrestricted` safety levels only |
| `feature-management` | `dtctl delete fm release-stage ...` | `feature-management:release-stages:delete`, at the `dangerously-unrestricted` safety level only |
| `feature-management` | `dtctl create\|update\|delete fm context-attribute ...` | `feature-management:context-attributes:write`, `feature-management:context-attributes:delete`, at the `readwrite-all` and `dangerously-unrestricted` safety levels only |
| `feature-management` | `dtctl create fm sdk-key ...` | `feature-management:sdk-keys:write`, at the `readwrite-all` and `dangerously-unrestricted` safety levels only |
| `feature-management` | `dtctl delete fm sdk-key ...` | `feature-management:sdk-keys:delete`, at the `dangerously-unrestricted` safety level only |
| `feature-management` | `dtctl apply fm feature ...`, `dtctl apply fm feature-targeting ...` | the scopes of `update fm feature` and of a targeting rule write; `--dry-run` needs only the read scopes |
| `feature-management` | `dtctl update\|delete fm override ...` | the read scopes above: the API gates your own overrides and targeting keys by who is signed in, so they need no write scope and run at `readwrite-mine` |
| `feature-management` | `dtctl history fm project\|feature ...` | `storage:system:read`, `storage:buckets:read`: the audit log is a Grail query over `dt.system.events`, and every safety level's login already requests both |

Enable the feature first, then log in again to pick the scopes up: `DTCTL_DEVELOPMENT=feature-management dtctl auth login`. With the feature enabled, `dtctl --check-scopes` reports each `fm` command's requirement, keyed by the group's canonical name (`feature-management/project`, `feature-management/feature-targeting`, ...) whichever alias was typed; `get fm overrides` and `describe fm override` need the projects, features and release-stages read scopes together, and `get fm sdk-keys` needs the release-stages read scope with the sdk-keys one, since without `--stage` it lists every stage's keys.

Feature Management configuration is shared, so its writes are refused at `readwrite-mine` and their scopes are not requested there. A targeting rule is part of its stage's targeting, so `feature-management/feature-targeting-rule` shares the `feature-management/feature-targeting` scopes, and deleting a rule needs the write scope. `create` and `update fm feature-targeting-rule` also read the feature (for its variants) and the project's context attributes (for each condition's value type), so they need `feature-management:features:read` and `feature-management:context-attributes:read` too. `update fm feature` with only descriptive flags (`--name`, `--description`, `--type`, `--owner`, `--maintainers`) writes through the metadata endpoint with `feature-management:features.metadata:write` instead of `feature-management:features:write`, so that scope can be granted to tidy descriptions without changing behavior. Deleting a project takes every feature, release stage, context attribute and SDK key in it along, deleting a release stage takes its SDK keys and every feature's targeting in it, and revoking an SDK key cuts off every application using it, so dtctl gates all three like a bucket delete: only a `dangerously-unrestricted` context runs them, and only login at that level requests `feature-management:projects:delete`, `feature-management:release-stages:delete` and `feature-management:sdk-keys:delete`.

### Endpoints that accept one of several scopes

Some endpoints accept any one of several scopes. The Platform Management API behind `dtctl get environment`, `get license` and `get license-settings` (and their `describe` forms) accepts `app-engine:apps:run`, `app-engine:functions:run` or `platform-management:environments:read`. dtctl lists and requests `app-engine:apps:run`, and the table below shows the others as "or instead any one of". `dtctl --check-scopes` reports `ok` for a token that holds any one of them, and names the one it relied on in `satisfied_by`.

<!-- GENERATED:token-scopes:start -->
<!-- Do not edit by hand. Generated by scripts/gen-docs from `dtctl commands --full -o json`; run `make docs-generate`. -->

## Required scopes by resource (generated)
Generated reference of the API token scopes each resource requires, grouped by safety level.

### claim

| Resource | Scope |
| --- | --- |
| environment-share | `document:environment-shares:claim` |

### delete

| Resource | Scope |
| --- | --- |
| app | `app-engine:apps:delete` |
| breakpoint | `dev-obs:breakpoints:set` |
| bucket | `storage:bucket-definitions:delete` |
| bucket | `storage:bucket-definitions:read` |
| dashboard | `document:documents:delete` |
| document | `document:documents:delete` |
| edgeconnect | `app-engine:edge-connects:delete` |
| lookup | `storage:files:delete` |
| notebook | `document:documents:delete` |
| scheduling-rule | `automation:rules:read` |
| scheduling-rule | `automation:rules:write` |
| segment | `storage:filter-segments:delete` |
| trash | `document:trash.documents:delete` |

### read

| Resource | Scope |
| --- | --- |
| action | `app-engine:apps:run` |
| analyzer | `davis:analyzers:read` |
| anomaly-detector | `settings:objects:read` |
| app | `app-engine:apps:run` |
| arrivals | `storage:bizevents:read` |
| arrivals | `storage:entities:read` |
| arrivals | `storage:events:read` |
| arrivals | `storage:logs:read` |
| arrivals | `storage:metrics:read` |
| arrivals | `storage:security.events:read` |
| arrivals | `storage:smartscape:read` |
| arrivals | `storage:spans:read` |
| arrivals | `storage:system:read` |
| aws | `extensions:configurations:read` |
| aws | `settings:objects:read` |
| azure | `extensions:configurations:read` |
| azure | `settings:objects:read` |
| breakpoint | `dev-obs:breakpoints:set` |
| bucket | `storage:bucket-definitions:read` |
| classic-pipelines | `settings:objects:read` |
| copilot-skill | `davis-copilot:conversations:execute` |
| dashboard | `document:documents:read` |
| document | `document:documents:read` |
| edgeconnect | `app-engine:edge-connects:read` |
| environment | `app-engine:apps:run` |
| environment | or instead any one of: `app-engine:functions:run`; `platform-management:environments:read` |
| event-trigger | `automation:workflows:read` |
| extension | `extensions:definitions:read` |
| extension-config | `extensions:configurations:read` |
| function | `app-engine:apps:run` |
| gcp | `extensions:configurations:read` |
| gcp | `settings:objects:read` |
| group | `iam:groups:read` |
| hub-extension | `hub:catalog:read` |
| hub-extension-release | `hub:catalog:read` |
| intent | `app-engine:apps:run` |
| license | `app-engine:apps:run` |
| license | or instead any one of: `app-engine:functions:run`; `platform-management:environments:read` |
| license-settings | `app-engine:apps:run` |
| license-settings | or instead any one of: `app-engine:functions:run`; `platform-management:environments:read` |
| lookup | `storage:files:read` |
| lql-to-dql | `openpipeline:configurations:read` |
| notebook | `document:documents:read` |
| notification | `notification:notifications:read` |
| openpipeline-dql-processor | `openpipeline:configurations:read` |
| openpipeline-matcher | `openpipeline:configurations:read` |
| preview-expression | `automation:workflows:read` |
| preview-processor | `openpipeline:configurations:read` |
| preview-schedule-trigger | `automation:workflows:read` |
| runtime-type-definition | `app-engine:functions:run` |
| scheduling-rule | `automation:rules:read` |
| sdk-version | `app-engine:apps:run` |
| segment | `storage:filter-segments:read` |
| setting | `app-settings:objects:read` |
| setting | `settings:objects:read` |
| settings-schema | `settings:schemas:read` |
| slo | `slo:objective-templates:read` |
| slo | `slo:slos:read` |
| slo-template | `slo:objective-templates:read` |
| snapshot | `dev-obs:breakpoints:set` |
| snapshot | `storage:application.snapshots:read` |
| trash | `document:trash.documents:read` |
| user | `iam:users:read` |
| workflow | `automation:workflows:read` |
| workflow-execution | `automation:workflows:read` |
| workflow-execution-task-result | `automation:workflows:read` |

### run

| Resource | Scope |
| --- | --- |
| analyzer | `davis:analyzers:execute` |
| copilot | `davis-copilot:conversations:execute` |
| document-search | `davis-copilot:document-search:execute` |
| dql2nl | `davis-copilot:dql2nl:execute` |
| function | `app-engine:functions:run` |
| nl2dql | `davis-copilot:nl2dql:execute` |
| profiling | `storage:entities:read` |
| profiling | `storage:profiles:read` |
| slo | `slo:slos:read` |
| workflow | `automation:workflows:run` |

### write

| Resource | Scope |
| --- | --- |
| anomaly-detector | `settings:objects:write` |
| app | `app-engine:apps:install` |
| aws | `extensions:configurations:write` |
| aws | `settings:objects:write` |
| azure | `extensions:configurations:write` |
| azure | `settings:objects:write` |
| breakpoint | `dev-obs:breakpoints:set` |
| bucket | `storage:bucket-definitions:write` |
| dashboard | `document:documents:write` |
| document | `document:documents:write` |
| edgeconnect | `app-engine:edge-connects:write` |
| extension | `extensions:definitions:write` |
| extension-config | `extensions:configurations:write` |
| gcp | `extensions:configurations:write` |
| gcp | `settings:objects:write` |
| lookup | `storage:files:write` |
| notebook | `document:documents:write` |
| notification | `notification:notifications:write` |
| scheduling-rule | `automation:rules:write` |
| segment | `storage:filter-segments:write` |
| setting | `settings:objects:write` |
| slo | `slo:slos:write` |
| trash | `document:trash.documents:restore` |
| workflow | `automation:workflows:write` |
<!-- GENERATED:token-scopes:end -->
