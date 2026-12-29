# Spec: `dtctl commands` — Machine-Readable Command Catalog

**Status**: Shipped (PR #62, merged 2026-03-06)
**Priority**: P1
**Effort**: Medium (2-3 days)
**Impact**: Enables automated tool registration for AI agents and MCP servers

---

## Problem

AI coding agents (Claude Code, Cursor, GitHub Copilot, etc.) need to know what dtctl can do — what commands exist, what parameters they accept, what types are expected. Currently, agents rely on reading `AGENTS.md` or the user manually describing commands. Discovery happens through trial and error or by reading help text one command at a time.

---

## Design

### New command: `commands`

Simple, self-explanatory — matches the pattern used by Heroku CLI and oclif-based tools. No ambiguity about what it does.

```
dtctl commands                        # Minimal overview (verbs, resources, subcommands; TOON default)
dtctl commands --brief                # Compact middle tier (mutating/access/scopes + flag types)
dtctl commands --full                 # Exhaustive catalog (descriptions, flag defaults, global flags)
dtctl commands workflows              # Commands for a single resource type
dtctl commands -o json                # Override the TOON default (also -o yaml)
dtctl commands howto                  # Usage-focused reference document
```

**Detail tiers**: `dtctl commands` progressively discloses detail across three tiers. The bare command is the minimal overview (see [Default overview](#default-overview-minimal) below), `--brief` is the compact middle tier (see [Brief mode](#brief-mode)), and `--full` is the exhaustive catalog that materializes every field shown in [Output structure](#output-structure). `--brief` and `--full` are mutually exclusive. The default output format is TOON (the most compact format); pass `-o json`/`-o yaml` to override.

**Naming rationale**:
- `commands` — straightforward, describes exactly what it outputs. Established pattern (Heroku CLI, oclif framework).
- `--brief` instead of `--compact` — clearer intent ("give me the short version").
- Positional arg instead of a flag — `dtctl commands workflows` is more natural than `dtctl commands --scope workflows`. Matches kubectl patterns (`kubectl api-resources`, `kubectl explain pods`). Accepts resource names or aliases (`wf`, `dash`).
- `-o` — reuses dtctl's standard output flag. `dtctl commands` defaults to `toon` (the most compact structured format); `json` and `yaml` are also supported. Other formats (table, chart, etc.) are not meaningful here.
- `howto` subcommand — action-oriented; outputs an LLM-optimized usage guide.

**The catalog is relative to the invocation, not absolute.** Two things vary the
listed set. Commands can be registered on the root from outside package `cmd` via
`cmd.AddCommand` — that is how `serve` appears, since `internal/serve` imports
`pkg/engine`, which imports `cmd`. And per-invocation masking hides commands from
the catalog along with help and completion: a command profile
([COMMAND_PROFILES_DESIGN.md](COMMAND_PROFILES_DESIGN.md)) or, for embedded
callers, `RunOptions.BlockedCommands`
([SERVICE_ENGINE_DESIGN.md](SERVICE_ENGINE_DESIGN.md)).

### Output structure

The following shows the exhaustive `--full` output, which describes dtctl's verb-noun command model in full. (The default bare `dtctl commands` emits only a minimal subset of this — see [Default overview](#default-overview-minimal) — and `--brief` a compact subset.) JSON is used here for readability; the command defaults to the more compact TOON format.

```json
{
  "schema_version": 1,
  "tool": "dtctl",
  "version": "0.13.0",
  "description": "kubectl-inspired CLI for the Dynatrace platform",
  "command_model": "verb-noun",
  "global_flags": {
    "--output": { "type": "string", "default": "table", "values": ["table", "wide", "json", "yaml", "csv", "toon", "chart", "sparkline", "barchart", "braille"] },
    "--agent": { "type": "boolean", "default": false, "description": "Enable agent output mode with response envelope" },
    "--plain": { "type": "boolean", "default": false, "description": "Machine-readable output (no colors, no prompts)" },
    "--dry-run": { "type": "boolean", "default": false, "description": "Preview changes without applying" },
    "--context": { "type": "string", "description": "Override the current config context" },
    "--chunk-size": { "type": "integer", "default": 500, "description": "Pagination chunk size (0 for all)" }
  },
  "verbs": {
    "get": {
      "description": "List or get resources",
      "mutating": false,
      "resources": ["workflows", "dashboards", "notebooks", "slos", "settings", "settings-schemas", "buckets", "apps", "functions", "intents", "users", "groups", "notifications", "edgeconnect", "workflow-executions", "copilot-skills", "sdk-versions", "slo-templates", "azure-connections", "azure-monitoring", "gcp-connections", "gcp-monitoring"],
      "flags": { "--mine": "boolean" }
    },
    "describe": {
      "description": "Show detailed resource information",
      "mutating": false,
      "resources": ["workflow", "dashboard", "notebook", "slo", "settings-schema", "bucket", "app", "function", "intent", "edgeconnect", "workflow-execution", "azure-connection", "azure-monitoring", "gcp-connection", "gcp-monitoring"],
      "required_args": ["id-or-name"]
    },
    "apply": {
      "description": "Create or update resources from file (declarative, idempotent)",
      "mutating": true,
      "safety_operation": "OperationCreate",
      "flags": {
        "-f/--file": { "type": "string", "required": true, "description": "YAML/JSON file path" },
        "--set": { "type": "string[]", "description": "Template variables (key=value)" },
        "--show-diff": { "type": "boolean", "description": "Show diff before applying" }
      },
      "supported_resources": ["workflow", "dashboard", "notebook", "slo", "settings", "bucket", "lookup-table", "notification", "azure-connection", "azure-monitoring", "gcp-connection", "gcp-monitoring"]
    },
    "create": {
      "description": "Create a resource from file or flags",
      "mutating": true,
      "safety_operation": "OperationCreate",
      "flags": {
        "-f/--file": { "type": "string", "description": "YAML/JSON file path" }
      },
      "resources": ["workflow", "dashboard", "notebook", "slo", "bucket", "lookup-table", "edgeconnect", "settings", "azure-connection", "azure-monitoring", "gcp-connection", "gcp-monitoring"]
    },
    "edit": {
      "description": "Edit a resource in $EDITOR",
      "mutating": true,
      "safety_operation": "OperationUpdate",
      "resources": ["workflow", "dashboard", "notebook", "settings"]
    },
    "delete": {
      "description": "Delete resources",
      "mutating": true,
      "safety_operation": "OperationDelete",
      "resources": ["workflow", "dashboard", "notebook", "slo", "settings", "bucket", "lookup-table", "notification", "edgeconnect", "azure-connection", "azure-monitoring", "gcp-connection", "gcp-monitoring"]
    },
    "diff": {
      "description": "Compare local vs remote resource state",
      "mutating": false,
      "modes": ["local-vs-remote", "file-vs-file", "resource-vs-resource", "stdin-vs-remote"]
    },
    "query": {
      "description": "Execute DQL queries",
      "mutating": false,
      "flags": {
        "--query": { "type": "string", "description": "Inline DQL query" },
        "-f/--file": { "type": "string", "description": "DQL query from file" },
        "--set": { "type": "string[]", "description": "Template variables" },
        "--live": { "type": "boolean", "description": "Live-updating query results" }
      }
    },
    "wait": {
      "description": "Wait for a DQL condition to be met",
      "mutating": false,
      "flags": {
        "--query": { "type": "string", "required": true },
        "--condition": { "type": "string", "required": true, "description": "e.g., 'count > 0', 'status == COMPLETED'" },
        "--timeout": { "type": "duration", "default": "5m" },
        "--interval": { "type": "duration", "default": "10s" }
      }
    },
    "watch": {
      "description": "Real-time resource monitoring with change detection",
      "mutating": false,
      "flags": {
        "--interval": { "type": "duration", "default": "5s" },
        "--watch-only": { "type": "boolean", "description": "Show only changes, not full list" }
      }
    },
    "exec": {
      "description": "Execute resources (run workflows, DQL queries, functions, analyzers, copilot)",
      "mutating": true,
      "safety_operation": "OperationCreate",
      "subcommands": {
        "workflow": { "description": "Run a workflow", "required_args": ["id-or-name"] },
        "dql": { "description": "Execute a DQL query" },
        "function": { "description": "Execute an app function", "required_args": ["app-id/function-name"] },
        "analyzer": { "description": "Execute a Davis AI analyzer", "required_args": ["analyzer-name"] },
        "copilot": { "description": "Davis CoPilot chat", "subcommands": ["nl2dql", "dql2nl", "document-search"] }
      }
    },
    "history": {
      "description": "Show version history",
      "mutating": false,
      "resources": ["workflow", "dashboard", "notebook"]
    },
    "restore": {
      "description": "Restore a previous version",
      "mutating": true,
      "safety_operation": "OperationUpdate",
      "resources": ["workflow", "dashboard", "notebook"],
      "required_args": ["id-or-name", "version"]
    },
    "share": {
      "description": "Share a resource with users or groups",
      "mutating": true,
      "safety_operation": "OperationUpdate",
      "resources": ["dashboard", "notebook"]
    },
    "unshare": {
      "description": "Remove sharing from a resource",
      "mutating": true,
      "safety_operation": "OperationUpdate",
      "resources": ["dashboard", "notebook"]
    },
    "doctor": {
      "description": "Health check (config, auth, connectivity)",
      "mutating": false
    },
    "ctx": {
      "description": "Quick context switching",
      "mutating": false,
      "subcommands": ["list", "use", "current"]
    }
  },
  "resource_aliases": {
    "wf": "workflows",
    "dash": "dashboards",
    "db": "dashboards",
    "nb": "notebooks",
    "bkt": "buckets",
    "ec": "edgeconnect",
    "fn": "functions",
    "func": "functions"
  },
  "time_formats": {
    "relative": ["1h", "30m", "7d", "5min"],
    "absolute": "RFC3339 (e.g., 2024-01-15T10:00:00Z)",
    "unix": "Unix timestamp (e.g., 1705312800)"
  },
  "patterns": [
    "Use 'dtctl apply -f' for idempotent resource management",
    "Use 'dtctl diff' before 'dtctl apply' to preview changes",
    "Use 'dtctl query' for ad-hoc DQL queries, not resource-specific flags",
    "Use '--dry-run' to validate apply operations without executing",
    "Use '--agent' for JSON output with operational metadata",
    "Use 'dtctl wait' in CI/CD to poll for conditions",
    "Always specify '--context' in automation scripts"
  ],
  "antipatterns": [
    "Don't use 'dtctl create' followed by 'dtctl edit' — use 'dtctl apply -f' instead",
    "Don't parse table output — use '-o json' or '--agent'",
    "Don't hardcode resource IDs — use 'dtctl get' to discover them",
    "Don't skip 'dtctl diff' before 'dtctl apply' in production contexts"
  ]
}
```

### Key schema fields

- **`schema_version`** — integer, incremented on breaking changes to the schema structure. Lets consumers detect incompatibilities without parsing the entire document.
- **`mutating`** — boolean per verb and per subcommand at every depth: `true` means the command changes tenant state and the safety checker gates it. Derived from dtctl's safety system (`OperationCreate`, `OperationUpdate`, `OperationDelete`). Agents can use this to assess risk before running a command. It says nothing about local state: `auth logout` or `skills install` write local files and are not `mutating`.
- **`resource_flags`** — per verb (and per nested subcommand), a map of leaf name → the names of that leaf's own flags, such as `"dashboards": ["--mine", "--name", ...]` (full mode only). Under a verb the keys are its `resources`; under a nested subcommand they are the childless entries of its `subcommands`. Names only, to keep the catalog small; `dtctl <verb> <resource> --help` gives types and descriptions. A flag a command redefines under a global's name is its own, and is listed here and in `flags` rather than in `global_flags`.
- **`safety_operation`** — the safety operation type for mutating commands. Maps directly to dtctl's 4-tier safety levels (a command blocked at `readonly` will have `safety_operation` set; a read-only verb won't).
- **`resource_safety_operations`** — per verb, a map of resource → the safety operation that resource's command passes to the safety check, where it declares its own (full and brief). A nested subcommand carries the same in its own `mutating`/`safety_operation`. `exec` is `OperationCreate` as a family, but `exec analyzer`, `exec slo`, `exec preview-processor`, `exec copilot …` and `exec profiling …` declare `OperationRead`: they are not mutating and run in a `readonly` context.
- **`access`** — per verb, the access level (`read`/`write`/`delete`/`run`) derived from the verb and its safety operation. Combined with the top-level `resource_scopes` table, an agent can compute any command's required scopes.
- **`required_scopes_by_resource`** — per verb, a map of resource name → the OAuth/IAM scopes that verb needs for that resource (full mode only). Lets an agent determine the scopes a command needs **before** running it, avoiding mid-task 403s.
- **`required_scopes`** — per verb, a flat scope list for verbs whose scopes are not per-resource (`query`/`verify`/`wait`, which read Grail via DQL).
- **`resource_scopes`** — top-level canonical `(resource → {read, write, delete, run})` table. Single source of truth: `internal/auth.GetScopesForSafetyLevel` (what login requests) is composed from the same table, and a test enforces that every per-command scope is grantable by a safety level.
- **`stability`** — per verb and per flag, the stability tier (`experimental` or `development`; omitted for `stable`, the default). Tells an agent whether a command's shape is promised to hold across releases before it writes an automation around it. See [STABILITY.md](../STABILITY.md).
- **`deprecated`** — per verb, the deprecation note (since-version, planned removal, replacement) when one is declared.
- **`min_stability`** / **`stability_exceptions`** — top-level. The stability floor this invocation is subject to, plus the individual commands and flags admitted below it. Present in every detail tier, so an agent can distinguish "this command does not exist" from "this command is below the contract this deployment accepts".
- **`time_formats`** — in the JSON schema (not just in `howto`) so agents consuming the structured output have this without a second call.

Since the stability fields were added, `schema_version` is `3` (scope fields made it `2`). See [TOKEN_SCOPES.md](../TOKEN_SCOPES.md) for the human-facing scope reference.

### Default overview (minimal)

The bare `dtctl commands` (no `--brief`/`--full`) emits a **minimal overview**: just the verbs, the resources each operates on, their stability tier, and any nested subcommands. It deliberately omits descriptions, flags, `mutating`/`access`/`safety_operation` status, scopes, `global_flags`, `time_formats`, and `patterns`/`antipatterns`. This is the leanest possible map of "what can dtctl do", meant as the first bootstrap call for an agent. Combined with the TOON default format, the overview is roughly ~4KB — small enough to drop into a system prompt. Agents that need risk/scope metadata step up to `--brief`; agents that need full descriptions and flag documentation step up to `--full`.

### Full mode

`--full` emits the **exhaustive catalog** — exactly the document shown in [Output structure](#output-structure) above: verb/flag descriptions, flag defaults and descriptions, `global_flags`, `time_formats`, the materialized `required_scopes_by_resource`, and the `patterns`/`antipatterns` arrays. This is the largest tier (~52KB as `--full -o json`) and is what the older `dtctl commands` default used to produce before the minimal overview became the default. `--brief` and `--full` are mutually exclusive.

### Brief mode

`--brief` is the compact middle tier. Starting from the full catalog it strips descriptions, examples, time_formats, safety_operation, and the materialized `required_scopes_by_resource`. It **retains** the top-level `patterns`/`antipatterns` arrays — these are the primary grounding agents rely on after bootstrapping with `dtctl commands --brief -o json`, and cost only a handful of tokens. It keeps each verb's `access` and the compact top-level `resource_scopes` table, so scopes remain derivable as `resource_scopes[resource][verb.access]`. DQL `required_scopes` (not derivable from the table) are retained. As `--brief -o json` it is ~26KB, roughly half the full catalog:

```json
{
  "schema_version": 1,
  "tool": "dtctl",
  "version": "0.13.0",
  "command_model": "verb-noun",
  "verbs": {
    "get": { "mutating": false, "resources": ["workflows", "dashboards", "notebooks", "slos", "settings", ...] },
    "apply": { "mutating": true, "flags": { "-f": "string (required)", "--set": "string[]", "--show-diff": "boolean" } },
    "query": { "mutating": false, "flags": { "--query": "string", "-f": "string", "--set": "string[]" } },
    "delete": { "mutating": true, "resources": ["workflow", "dashboard", "notebook", ...] },
    ...
  },
  "aliases": { "wf": "workflows", "dash": "dashboards", ... }
}
```

Note: `mutating` is preserved in brief mode — it's small, and agents always need it.

### Positional resource filter

`dtctl commands workflows` (or `dtctl commands wf`) outputs the full schema but filtered to only verbs that operate on workflows. The filter accepts resource names and aliases, resolved through the same alias system used by the rest of dtctl.

```bash
dtctl commands workflows    # Only verbs that apply to workflows
dtctl commands wf           # Same, using alias
dtctl commands get          # Only the 'get' verb (filter by verb name)
```

### Minimal scope union (`--required-scopes`)

`dtctl commands [filter] --required-scopes` prints the sorted, de-duplicated scope union for a command set — the minimal token to provision for a pipeline. A **verb** filter unions that verb's scopes across its resources; a **resource** filter narrows to just that resource's scopes; no filter yields the union across all commands.

```bash
dtctl commands wf --required-scopes        # scopes for everything dtctl does to workflows
dtctl commands get --required-scopes        # all read scopes
dtctl commands delete --required-scopes -o json
dtctl commands --required-scopes            # full union
```

### Preflight (`--check-scopes`)

`--check-scopes` is a global flag on any command. It resolves the command's required scopes (from the same catalog data), compares them against the scopes granted in the active OAuth token, prints a verdict, and exits **without running the command**:

```bash
dtctl delete workflow my-wf --check-scopes          # human verdict, exit 5 if missing
dtctl delete workflow my-wf --check-scopes -o json  # { "status": "insufficient_scope", "required_scopes": [...], "granted_scopes": [...], "missing_scopes": [...] }
```

- `status` is `ok`, `insufficient_scope`, or `unknown`. Opaque API/platform tokens (scopes not introspectable) report `unknown`.
- Exit code is `5` (`ExitPermissionError`) when scopes are missing, `0` otherwise.
- In **agent mode**, the verdict uses the standard envelope contract: an `ok`/`unknown` verdict is wrapped in an `{ "ok": true, "result": { "status": ..., ... }, "context": {...} }` envelope, and an `insufficient_scope` verdict is returned as the `{ "ok": false, "error": { "code": "insufficient_scope", "required_scopes": [...], "granted_scopes": [...], "missing_scopes": [...] } }` error envelope (exit 5) — never a bare object.
- Also in **agent mode**, mutating commands are auto-preflighted *without* `--check-scopes`: a missing scope is returned as the same `insufficient_scope` error envelope before any API call, instead of a raw 403. The preflight makes no network call and degrades to "proceed" on any error.
- `dtctl query` (every mode, not only agent mode) prechecks the DQL text itself: `fetch <data object>`, `timeseries`, `smartscapeNodes`/`smartscapeEdges` and `getNodeName()`/`getNodeField()` map to the storage scope they read (`internal/exec/dql_scopes.go`). A provably missing scope is returned as the `insufficient_scope` envelope (exit 5) with a `message` naming the part of the query that needs it. The analysis is a lower bound — it ignores strings and comments, knows only certain mappings, and abstains for opaque tokens, pattern grants, and scope lists read back from the access token's claim — so it can miss a denial but never invent one. A runtime `NOT_AUTHORIZED_FOR_TABLE` maps to the same code.

When a positional arg matches both a verb and a resource, verb takes priority (consistent with dtctl's command resolution).

### `dtctl commands howto`

Outputs a markdown document optimized for LLM context. Structure:

```markdown
# dtctl Quick Reference

## Command Model
dtctl uses a verb-noun pattern: `dtctl <verb> <resource> [flags]`

## Common Workflows

### Deploying a workflow
1. `dtctl apply -f workflow.yaml --dry-run --show-diff` — preview
2. `dtctl apply -f workflow.yaml` — apply
3. `dtctl describe workflow <id>` — verify

### Querying data
1. `dtctl query --query "fetch logs | filter status == 'ERROR' | limit 10"`
2. `dtctl query --query "..." --output chart` — visualize

### CI/CD pipeline
1. `dtctl apply -f resource.yaml --plain` — deploy
2. `dtctl wait --query "..." --condition "count > 0" --timeout 5m` — wait for condition
3. `dtctl verify query --query "..."` — validate DQL syntax (exit code 0/1)

## Safety Levels
dtctl contexts have safety levels that restrict mutating commands:
- `readonly` — blocks all create/update/delete
- `readwrite-mine` — allows modifying own resources only
- `readwrite-all` — allows modifying all resources (default)
- `dangerously-unrestricted` — allows all operations including bucket deletion

## Time Formats
- Relative: 1h, 30m, 7d, 5min
- Absolute: RFC3339 (2024-01-15T10:00:00Z)
- Unix: 1705312800

## Output Formats
table, wide, json, yaml, csv, chart, sparkline, barchart, braille
```

### Future enhancement: `--help` interception in agent mode

When `--agent` is active, `--help` on any command could return a scoped JSON schema for that command subtree instead of unstructured text. This removes a discovery round-trip — agents naturally try `--help`, and getting JSON back lets them parse it without regex:

```bash
# With --agent active:
dtctl get workflows --help    # Returns JSON schema scoped to 'get workflows'
dtctl apply --help            # Returns JSON schema scoped to 'apply'
```

This is a natural extension of the `commands` feature and should be implemented after the base `commands` command ships. It is tracked separately to keep this spec focused.

---

## Implementation Plan

All steps completed in PR #62.

### Step 1: Create internal/cmd/commands.go (0.5 day) -- Done

1. Add `commandsCmd` with `howto` subcommand
2. Default behavior (no subcommand, no tier flag): output the minimal overview listing
3. Accept optional positional arg for resource/verb filtering
4. Default to `-o toon`; also support `-o json` and `-o yaml`
5. Register under root command
6. Add short/long descriptions following the help text spec

### Step 2: Build command listing generator (1 day) -- Done

1. Create `internal/commands/listing.go`
2. Walk the Cobra command tree (`rootCmd.Commands()`) to extract:
   - Command names, aliases, descriptions
   - Flags with types, defaults, required status
   - ValidArgs and resource lists
3. Categorize into verb-noun structure
4. Annotate each verb with `mutating` (derived from whether the command handler calls `NewSafetyChecker`) and `safety_operation`
5. Include `schema_version`, `time_formats`, `resource_aliases`
6. Output as TOON (default), JSON, or YAML to stdout
7. Default tier is the minimal overview (verbs/resources/subcommands); `--brief` adds the compact middle tier (mutating, access, flag types, `resource_scopes`, `patterns`/`antipatterns`) and `--full` emits the exhaustive catalog (descriptions, flag defaults, global_flags, time_formats, materialized scopes). `--brief` and `--full` are mutually exclusive
8. Positional arg filters to a specific resource or verb (applied before the tier transform)

### Step 3: Build howto generator (0.5 day) -- Done

1. Create `internal/commands/howto.go`
2. Static markdown template with dynamic sections (version, resource list, safety levels)
3. Include workflows, time formats, output formats, patterns

### Step 4: Tests (0.5 day) -- Done

1. Golden test for command listing output (must not change unexpectedly)
2. Golden test for brief listing
3. Golden test for filtered listing (`dtctl commands workflows`)
4. Golden test for howto output
5. Test that listing is valid JSON
6. Test that all registered commands appear in listing
7. Test that `mutating` is `true` for all commands that call `NewSafetyChecker`
8. Test that resource aliases resolve correctly in filtering

---

## Acceptance Criteria

- [x] `dtctl commands` outputs a minimal overview (verbs, resources, subcommands) in TOON by default
- [x] `dtctl commands --full` outputs the exhaustive catalog with `schema_version`; every verb has a `mutating` boolean and mutating verbs include `safety_operation`
- [x] `dtctl commands --brief` is ≤40% the size of the full catalog and preserves `mutating`
- [x] `dtctl commands --brief` and `--full` are mutually exclusive
- [x] `dtctl commands workflows` outputs listing filtered to workflow-related verbs only
- [x] `dtctl commands wf` resolves alias and produces same output as `dtctl commands workflows`
- [x] `dtctl commands -o yaml` outputs YAML
- [x] `dtctl commands howto` outputs markdown with workflows, time formats, safety levels, patterns
- [x] Listing dynamically reflects registered commands (adding a new resource auto-includes it)
- [x] `time_formats` is present in the JSON schema (not only in howto)
- [x] Golden tests prevent listing format regressions

---

## Important: Implementation naming

**In the dtctl codebase, do NOT reference pup or any competing CLI.** The naming in this spec (`commands`, `howto`, `--brief`, `mutating`, `patterns`, `antipatterns`, `command_model`) is original to dtctl. The concept of a CLI exposing its own command structure as machine-readable data is a general pattern (cf. Heroku CLI's `commands`, kubectl's `api-resources`, Terraform's `providers schema`).

## References (this comparison repo only)

- Inspiration: pup's agent schema command — dtctl's design diverges with `commands` top-level command, `howto` subcommand, positional resource filtering, `mutating`/`safety_operation` annotations, and verb-noun listing structure
- Heroku CLI: `heroku commands --json` pattern
- dtctl's command tree: `dtctl/cmd/root.go` (root command), `dtctl/cmd/get.go` (registers resources)
- dtctl's safety system: `dtctl/pkg/safety/` (operation types, 4-tier levels)
- dtctl's AI detection: `dtctl/pkg/aidetect/detect.go`
