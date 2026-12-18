# Apply Command: Resource Type Detection

How `dtctl apply -f` detects resource types from YAML/JSON files.

## Overview

**Key Point**: Type detection happens **entirely client-side** in `internal/apply/applier.go:108-208`. The Dynatrace API does not provide a unified apply endpoint - dtctl must route to the correct API based on resource type.

## Detection Rules (Priority Order)

Before any of the rules below, and before `--type`, apply refuses a Feature Management file: if any document in the file (every document of a multi-document YAML file, every element of a list) has a top-level `kind` starting with `feature-management/`, it fails with a validation error naming the typed command (`dtctl apply fm feature -f <file>`, `dtctl apply fm feature-targeting <featureKey> --stage <releaseStageKey> -f <file>`), since field sniffing would otherwise read a feature's `type: RELEASE` as a document type. See `internal/apply/fm_kind.go`.

dtctl uses heuristic detection based on field presence:

| Resource | Detection Fields | Example |
|----------|------------------|---------|
| **Workflow** | `tasks` + `trigger` | `tasks: [...], trigger: { schedule: {...} }` |
| **Dashboard** | `tiles` OR `content.tiles` OR `metadata` + `type: dashboard` | `content: { tiles: [...] }` |
| **Notebook** | `sections` OR `content.sections` OR `metadata` + `type: notebook` | `content: { sections: [...] }` |
| **SLO** | `criteria` + `name` + (`customSli` OR `sliReference`) | `criteria: [...], customSli: {...}` |
| **Bucket** | `bucketName` + `table` | `bucketName: "logs", table: "logs"` |
| **Settings** | `schemaId` + `scope` + `value` | `schemaId: "...", scope: "env", value: {...}` |

### Dashboard/Notebook Formats

dtctl handles three document formats:

```yaml
# Format 1: Direct content
tiles: [...]
version: "1"

# Format 2: Nested content
content:
  tiles: [...]

# Format 3: With metadata (from API)
type: dashboard
metadata:
  version: 1
content:
  tiles: [...]
```

## Why Client-Side Detection?

Each resource type requires:
- Different API endpoint (workflows, documents, SLOs, buckets, settings)
- Different create/update logic (versions, UUID handling, field requirements)
- Proper round-trip support (`dtctl get -o yaml` → edit → `apply -f`)

## Implementation

See `internal/apply/applier.go:108-208` for the detection logic.

When adding new resources:
1. Add detection heuristic to `detectResourceType()`
2. Add handler in `Apply()` switch statement
3. Add test cases to `internal/apply/applier_test.go`

## Limitations

- **No explicit type flag**: Users cannot override detection (potential enhancement: `--type=dashboard`)
- **Order matters**: Detection checks run sequentially; ambiguous fields may match wrong type
- **API validation only**: Invalid resource structure is caught by API, not detection

## Array Input

`dtctl apply` accepts both single objects and arrays. When the input is a JSON/YAML array:

1. `detectResourceType()` detects the array, inspects the **first element** to determine the resource type, and returns `isArray=true`
2. `applyList()` splits the array into individual elements and calls `applySingle()` for each
3. Partial failures do not abort the batch — successful results are collected alongside errors
4. A `ListApplyError` reports how many items failed out of the total

This enables round-trip workflows: `dtctl get settings --schema X -o yaml > file.yaml` → edit → `dtctl apply -f file.yaml`.

The `--id` flag is rejected for array input (ambiguous: which element gets the ID?).

---

**Implementation**: `internal/apply/applier.go:108-208` | **Tests**: `internal/apply/applier_test.go`
