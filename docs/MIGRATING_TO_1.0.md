# Migrating to dtctl 1.0

This guide lists every breaking change between 0.40.0 and 1.0.0, so you can
upgrade from any 0.4x release in one step. Each row names the release that made
the change. If your release is at or above that version, the row does not affect
you.

Most of these changes fail loudly: an `unknown flag` or `unknown command` error
names the old spelling. A few change silently: the `exec workflow` wait
default, exit codes, JSON and YAML field names, and `auth login` keeping a
context's safety level. Check those first.

From 1.0, dtctl follows [Semantic Versioning](https://semver.org/) for `stable`
surface. See [Stability](STABILITY.md).

## Flags renamed or removed

| Old | New | Since |
|-----|-----|-------|
| `restore workflow\|dashboard\|notebook\|document -f`, `--force` | `-y`, `--yes` | 0.48.0 |
| `logs workflow-execution -f` | `--follow` (no short form) | 0.48.0 |
| `diff --context N` | `diff --context-lines N` (`--context` now selects the dtctl context) | 0.48.0 |
| `diff -o json-patch` | `diff --format json-patch` (`-o` is the global output flag) | 0.48.0 |
| `exec copilot --context <text>` | `exec copilot --chat-context <text>` | 0.48.0 |
| `verify openpipeline-matcher --context <stage>` | `--stage <stage>` | 0.48.0 |
| `wait query -v`, `--verbose` (local) | global `-v` | 0.48.0 |
| `--roleArn` | `--role-arn` | 0.48.0 |
| `--featureSets`, `--featuresets` | `--feature-sets` | 0.48.0 |
| `--locationFiltering` | `--locations` | 0.48.0 |
| `--applicationId`, `--applicationID`, `--aplicationID` | `--application-id` | 0.48.0 |
| `--directoryId`, `--directoryID` | `--directory-id` | 0.48.0 |
| `--clientSecret` | `--client-secret` | 0.48.0 |
| `--serviceAccountId`, `--serviceaccountid` | `--service-account-id` | 0.48.0 |
| `update aws\|azure\|gcp connection --name X`, `update azure\|gcp monitoring --name X` | positional `<id-or-name>` | 0.48.0 |
| `get workflows\|users\|groups\|hub-extensions --filter` | `--search` (same substring match) | 0.48.0 |
| `get workflows --trigger` | removed (it was never applied) | 0.48.0 |
| `exec analyzer --wait` / `--wait=false` | drop it (waiting is the default) / `--no-wait` | 0.48.0 |
| `exec workflow --wait` | drop it (waiting is now the default) | 0.48.0 |
| `exec analyzer --timeout 300`, `exec slo --timeout 60` (integer seconds) | a duration: `--timeout 300s`, `5m`, `60s`. A bare integer is an error. | 0.48.0 |
| `exec workflow --params` | `--input '<json>'` | 0.48.0 |
| `apply --share-environment` | `apply`, then `dtctl share document <id> --environment link,public` | 0.48.0 |

The cloud flag renames apply to `create`, `update` and `enable` of
`aws|azure|gcp connection` and `create`/`update` of `aws|azure|gcp monitoring`.

## Commands and aliases renamed or removed

| Old | New | Since |
|-----|-----|-------|
| `exec dql` | `dtctl query` | 0.48.0 |
| `get wfe-task-result` | `get workflow-execution-task-result` | 0.48.0 |
| `edit setting` | `edit settings` | 0.48.0 |
| `describe hub-extensions` | `describe hub-extension` | 0.48.0 |
| `get aws\|azure\|gcp monitoring` | `get aws\|azure\|gcp monitoring-configs` | 0.48.0 |
| `get`/`describe`/`exec`/`verify az` | `analyzer(s)` | 0.48.0 |
| `exec cp` | `exec copilot` (`chat` stays) | 0.48.0 |
| `describe set` | `describe settings` (`setting` stays) | 0.48.0 |
| `filter-segment(s)` on `get`/`describe`/`create`/`edit`/`delete` | `segment(s)` (`seg` stays) | 0.48.0 |
| `claim share` | `claim environment-share` (`envshare` stays) | 0.48.0 |

## Default behaviour

| Old | New | Since |
|-----|-----|-------|
| `exec workflow` returns the execution ID at once; exit 0 means "trigger accepted" | Waits for the execution (up to `--timeout`, default 30m) and exits 1 unless it ends in SUCCESS. Add `--no-wait` for the old behaviour. **No error or warning tells you.** | 0.48.0 |
| A malformed command line (missing required flag, wrong argument count, conflicting flags) exits 1 | Exits 2; agent mode reports `validation_error` | 0.48.0 |
| Unknown `--type`/`--state`/`--trigger` values, list filters combined with an ID, unused positional arguments, and unused or unset `--set` template variables are ignored | Usage error | 0.48.0 |
| `-o yaml` uses lowercased Go field names | JSON field names (`bucketName`, `objectId`, …), JSON's omissions, quoted timestamps. Old YAML files still apply. | 0.48.0 |
| `config view`, `config get-contexts`, `alias list` JSON uses Go field names | Config file keys (`current-context`, `token-ref`, `safety-level`, `name`, `expansion`) | 0.48.0 |
| `get copilot-skills`, `exec copilot document-search` JSON keys `Name`, `Type` | `name`, `type` | 0.48.0 |
| `auth login` on an existing context resets its safety level to `readwrite-all` unless `--safety-level` is given | Keeps the context's level; the default applies only to a new context | 0.48.0 |
| `logs workflow-execution` status lines and "No logs available." on stdout | On stderr | 0.48.0 |
| `dtctl query` and `get snapshots` exit 0 when cancelled (Ctrl-C) or cut off by a deadline | Exit 1 with an error (`cancelled`, or `timeout` for a deadline) | 0.49.0 |
| `wait query` exits 3 when its timeout ends during `--initial-delay` | Exits 1, like any other timeout | 0.49.0 |
| `wait query --for=none` (or `count=N`, `count-lte`, `count-lt`) succeeds on a result that a limit cut short | The attempt is retried; a failed wait names the limit | 0.49.0 |

### Agent mode

Agent-mode output is shaped for agents and is not frozen (see
[Agent Mode](AGENT_MODE.md#stability-of-agent-mode-output)); these changes
affect host code that parses it.

| Old | New | Since |
|-----|-----|-------|
| Large `query` results report `context.measured_bytes` / `measured_encoding` | Above the streaming switch point those are omitted and `context.streamed: true` is set | 0.41.0 |
| `ctx token`, `ctx current`, `config current-context`, `version` print a bare value | An envelope. A script that captures the bare value in an agent session needs `--no-agent`, for example `dtctl config current-context --no-agent`. | 0.48.0 |
| `logs workflow-execution --follow`, `get --watch`, `query --live`, `exec copilot --stream` stream in agent mode | Usage error in agent mode | 0.48.0 |
| A waited `exec workflow` (then `--wait`) ending in ERROR or cancelled exits 0 | Exits 1; the envelope stays `ok: true` with a warning | 0.48.0 |

## Environment variables

| Old | New | Since |
|-----|-----|-------|
| `DTCTL_EXPERIMENTAL_ACCOUNT=1` | `DTCTL_DEVELOPMENT=account` or `dtctl config set development.account on` | 0.48.0 |
| `DTCTL_EXPERIMENTAL_SERVE=1` | `DTCTL_DEVELOPMENT=serve` or `dtctl config set development.serve on` | 0.48.0 |

## Go API

| Old | New | Since |
|-----|-----|-------|
| Module paths `github.com/dynatrace-oss/dtctl`, `github.com/dynatrace-oss/dtctl/sdk` | `github.com/Dynatrace/dtctl`, `github.com/Dynatrace/dtctl/sdk`. Change every import path and `go.mod` require; 0.46.0 and later, 1.0 included, exist only under the new path. | 0.46.0 |
| `httpclient.APIError.Error()` includes the response details | It does not; read `APIError.Details` via `errors.As` | 0.48.0 |
| `pkg/client.NewFromConfigWithOAuth` | `NewFromConfig` | 0.48.0 |
| `sdk/api/document.Handler.SetDocumentPublic` | `MakeDocumentPublic` | 0.48.0 |
