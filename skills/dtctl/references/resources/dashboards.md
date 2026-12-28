# Dashboards Resource

## List
```bash
dtctl get dashboards -o json --plain
```

## Metadata Schema (from `get`)
```json
{
  "id": "string",
  "name": "string (NOT title)",
  "type": "dashboard",
  "owner": "string (user UUID)",
  "isPrivate": boolean,
  "version": number,
  "modificationInfo": {
    "createdBy": "string",
    "createdTime": "ISO 8601",
    "lastModifiedBy": "string",
    "lastModifiedTime": "ISO 8601"
  }
}
```

## Operations
```bash
dtctl describe dashboard <id> --plain
dtctl get dashboards -o json --plain | jq '.[] | select(.name | test("keyword"; "i")) | "\(.id) | \(.name)"'
dtctl share dashboard <id> --user <email> --access read-write --plain
dtctl unshare dashboard <id> --all --plain

# Export existing dashboard as YAML template
dtctl get dashboard <id> -o yaml --plain > dashboard.yaml

# Create new (omit id field) or update existing (include id field)
dtctl apply -f dashboard.yaml --plain

# Preview without applying
dtctl apply -f dashboard.yaml --dry-run --plain

# Keep the current content as a restorable snapshot before overwriting it
dtctl apply -f dashboard.yaml --create-snapshot --plain

# Delete
dtctl delete dashboard <id> --plain
```

An export carries its document version (root `version`; `content.version` is the schema version). The version is opaque and managed by the server, like Kubernetes' `resourceVersion`: never edit or compute it. If the dashboard changed since the export, the apply still writes the file over the live version, and `context.warnings` has an entry that says so ("changed since the file's version …"): the message, a blank line, and a unified diff from the live content it replaced (`-`) to the file's (`+`), in the file's format (YAML or JSON) with keys sorted, cut to 40 lines. Lines you did not change are someone else's change, which the apply replaced: tell the user. A future release of dtctl will refuse such an apply with `conflict`. Don't remove the version or pass `--overwrite` to silence the warning: do that only when the user asks to replace the other change. To edit and apply the same file again, pass `--write-version`: after each successful apply dtctl sets the file's root `version` to the new one (`result.version`). For a file kept in git, used as a template with `--id`, or applied to other environments, export without the version: `dtctl get dashboard <id> -o yaml --no-version`.

## Creating Dashboards

Write a YAML file and apply with `dtctl apply -f dashboard.yaml --plain`.

### Full YAML structure
```yaml
name: "Dashboard Name"
type: dashboard
content:
  annotations: []
  importedWithCode: false
  settings:
    defaultTimeframe:
      enabled: true
      value:
        from: now()-2h
        to: now()
  layouts:
    "1":                    # string key, must match a key in tiles
      x: 0                 # column position (0-23)
      "y": 0               # MUST quote "y" — YAML parses bare y as boolean
      w: 12                # width in grid columns
      h: 6                 # height in grid rows
  tiles:
    "1":
      title: "Tile Title"
      type: data            # "data" for DQL tiles, "markdown" for text
      query: |
        fetch logs | limit 10
      visualization: lineChart
      visualizationSettings:
        autoSelectVisualization: false
      davis:
        enabled: false
        davisVisualization:
          isAvailable: true
```

### Layout grid
- **24 columns** wide. Common widths: full=24, half=12, third=8, quarter=6.
- Tiles must not overlap. Rows extend vertically as needed.
- Tile height `h` in grid units (1 unit ≈ 40px). Typical: KPIs h:3, charts h:6, tables h:6.

### Tile types

**`type: data`** — DQL-powered tile. Requires `query` and `visualization`.

**`type: markdown`** — Static text/section headers. Uses `content` field:
```yaml
"1":
  title: ""
  type: markdown
  content: "## Section Title\nDescription text"
```

### Visualizations

| Value | Use |
|---|---|
| `singleValue` | KPI cards |
| `lineChart` | Time series trends |
| `areaChart` | Stacked time series |
| `barChart` | Categorical comparisons |
| `pieChart` | Proportional breakdowns |
| `table` | Multi-column data |
| `honeycomb` | Entity health grids |
| `scatterplot` | Two-variable correlation |

### visualizationSettings by type

**singleValue** — `recordField` must match the alias in the query:
```yaml
visualization: singleValue
visualizationSettings:
  autoSelectVisualization: false
  singleValue:
    showLabel: true
    label: "Errors"
    recordField: errors
```

**lineChart / areaChart / barChart**:
```yaml
visualization: areaChart
visualizationSettings:
  autoSelectVisualization: false
  chartSettings:
    legend:
      position: bottom      # top | bottom | right
      showLegend: true
    stacked: true            # for stacked area/bar
  axes:
    yAxis:
      label: "Count"
```

**table**:
```yaml
visualization: table
visualizationSettings:
  autoSelectVisualization: false
  table:
    linewrapEnabled: true
    columnWidths:
      '["content"]': 500    # key format: '["field_name"]'
    columnOrder:
      - '["field1"]'
      - '["field2"]'
```

### Coloring

Three distinct systems exist — use the right one for each scenario.

Theme colors: green `#2f6862`, yellow `#eea53c`, red `#c62239`.

#### 1. `coloring.colorRules` — singleValue and table cell coloring

**Always author this directly. Do not use the `thresholds` format when you need a catch-all baseline color.**
The `thresholds` format is silently converted to `coloring.colorRules` on save, but the conversion drops any rule without an explicit lower bound — leaving values below your first threshold uncolored (white tile), with no error or warning.

Use `value: -1` as the catch-all sentinel (safe for any non-negative metric). Rules are evaluated last-wins, so order from most permissive to most specific:

```yaml
# Lower is better (e.g. error count, open bugs)
coloring:
  colorRules:
    - { colorMode: custom-color, comparator: ">", customColor: { Default: "#2f6862" }, field: myField, value: -1 }
    - { colorMode: custom-color, comparator: ">", customColor: { Default: "#eea53c" }, field: myField, value: 10 }
    - { colorMode: custom-color, comparator: ">", customColor: { Default: "#c62239" }, field: myField, value: 25 }

# Higher is better (e.g. pass rate %) — flip the color order
coloring:
  colorRules:
    - { colorMode: custom-color, comparator: ">", customColor: { Default: "#c62239" }, field: myField, value: -1 }
    - { colorMode: custom-color, comparator: ">", customColor: { Default: "#eea53c" }, field: myField, value: 24 }
    - { colorMode: custom-color, comparator: ">", customColor: { Default: "#2f6862" }, field: myField, value: 74 }
```

#### 2. `coloring.thresholdRules` — line/area chart background color zones

For filled color bands behind a chart line. Uses `mode: range` with explicit `min`/`max`. This format is undocumented in the UI — the only way to discover it is by exporting a dashboard that has zones configured via the UI.

```yaml
# Lower is better
coloring:
  thresholdRules:
    - { color: "#2f6862", colorMode: single-color, label: "Good",     min: 0,   max: 10,   mode: range, position: left, strokeOnly: false }
    - { color: "#eea53c", colorMode: single-color, label: "Warning",  min: 10,  max: 25,   mode: range, position: left, strokeOnly: false }
    - { color: "#c62239", colorMode: single-color, label: "Critical", min: 25,  max: 9999, mode: range, position: left, strokeOnly: false }

# Higher is better — flip the color order
coloring:
  thresholdRules:
    - { color: "#c62239", colorMode: single-color, label: "Low",    min: 0,    max: 1000, mode: range, position: left, strokeOnly: false }
    - { color: "#eea53c", colorMode: single-color, label: "Medium", min: 1000, max: 3000, mode: range, position: left, strokeOnly: false }
    - { color: "#2f6862", colorMode: single-color, label: "High",   min: 3000, max: 9999, mode: range, position: left, strokeOnly: false }
```

#### 3. `thresholds` — table rows, no baseline needed

Use only when coloring a table column where every value is guaranteed to match at least one rule (i.e. a true catch-all baseline color is not needed):

```yaml
thresholds:
  - field: daysAtFail
    id: 1
    isEnabled: true
    rules:
      - { color: { Default: "#2f6862" }, comparator: ">=", id: 0, value: 0 }
      - { color: { Default: "#eea53c" }, comparator: ">",  id: 1, value: 14 }
      - { color: { Default: "#c62239" }, comparator: ">",  id: 2, value: 30 }
```

### Unit overrides (for duration fields)
```yaml
visualizationSettings:
  unitsOverrides:
    - identifier: p99        # must match query alias
      baseUnit: nanosecond   # nanosecond | millisecond | second
      displayUnit: null      # null = auto-format
      decimals: 1
```

## Choosing Visualizations

Pick the visualization based on data shape, not aesthetics:

| Data shape | Use | Avoid |
|---|---|---|
| Single aggregated number | `singleValue` | |
| Time series (makeTimeseries) | `lineChart` or `areaChart` (stacked) | `barChart` (hard to read over time) |
| Categorical proportions (few groups) | `pieChart` | `barChart` (renders poorly with string categories) |
| Categorical comparison (many groups) | `table` | `barChart` (axis labels overlap) |
| Multi-field rows (latencies, rates) | `table` | |
| Entity status grid | `honeycomb` | |

**Key rule**: `barChart` expects a numeric or time x-axis. If your x-axis is string categories (namespace, container name, service name), use `pieChart` for proportions or `table` for precise values.

## Testing Queries Before Deploying

**Always validate tile queries with `dtctl query` before embedding in a dashboard.** A broken query shows as an empty or errored tile with no useful feedback.

```bash
# Test the exact query you plan to use in a tile
dtctl query 'fetch logs, from:now()-30m | filter loglevel == "ERROR" | summarize cnt = count()' -o json --plain

# Verify time series output has the expected shape
dtctl query 'fetch logs, from:now()-30m | makeTimeseries cnt = count(), interval:2m, by:{k8s.container.name}' -o json --plain
```

Check that:
- The query returns records (not an empty `[]`)
- Field names/aliases match what `recordField`, `identifier`, or `field` reference in visualizationSettings
- Time series queries use `makeTimeseries` (not `summarize`) for charts
- Fields used in `coloring.colorRules` are numeric — `toLong()` and `round()` serialize as quoted strings in DQL JSON output, causing threshold comparators to fail silently (white tile, no error). Use integer arithmetic directly instead: `passing * 100 / total` rather than `toLong(round(passing * 100.0 / total))`

## Cost of Tile Queries

Tiles re-execute on every refresh and every viewer load, so a tile query's scan cost is billed repeatedly, not once. For each `type: data` tile:

- Bound the timeframe inline (`from:now()-2h`) and add a `scanLimitGBytes:` ceiling on billable `fetch`.
- Prefer `timeseries` on a metric over `fetch logs | makeTimeseries` — metric queries don't bill scanned bytes.
- Add `samplingRatio:` on log/span windows wider than a day, and extrapolate counts with `sum(dt.system.sampling_ratio)`.
- Turn off auto-refresh on tiles that must scan a lot; each refresh re-bills the scan.
- Verify the cost shape before `apply`: run the exact tile query through `dtctl query '<dql>' --include-contributions --metadata=contributions` and check whether the result came back PARTIAL or sampled.

See "Scan Cost (billable fetch)" in [../DQL-reference.md](../DQL-reference.md) for the knobs.

## DQL Patterns for Dashboard Tiles

### Named parameters are required for optional args

Many DQL functions require named parameters. Positional args cause `TOO_MANY_POSITIONAL_PARAMETERS_WITH_OPTIONS` errors.

```dql
-- WRONG: positional params
fieldsAdd short = substring(content, 0, 100)
fieldsAdd result = if(x > 10, "high", "low")

-- CORRECT: named params
fieldsAdd short = substring(content, from:0, to:100)
fieldsAdd result = if(x > 10, then:"high", else:"low")
```

### Use HTTP status codes for error rates on HTTP services

Span `status == "ERROR"` captures application-level errors (exceptions, gRPC failures) but is **not reliably populated for HTTP services** — it can return 0 errors even when services return thousands of 5xx responses. For HTTP services, always use `http.response.status_code`:

```dql
-- For HTTP services: use status codes (reliable)
fetch spans | summarize errors_5xx = countIf(http.response.status_code >= 500), total = count()
             | fieldsAdd error_rate = 100.0 * errors_5xx / total

-- For non-HTTP/gRPC services: span status may work
fetch spans | summarize errors = countIf(status == "ERROR")

-- Best coverage: combine both signals
fetch spans | summarize errors = countIf(status == "ERROR" or http.response.status_code >= 500), total = count()
             | fieldsAdd error_rate = 100.0 * errors / total
```

### countIf() inside makeTimeseries for error rate trends

```dql
fetch spans, from:now()-30m
| filter dt.entity.service == "SERVICE-xxx"
| makeTimeseries cnt_5xx = countIf(http.response.status_code >= 500), cnt_total = count(), interval:2m
```

### Smartscape IDs are not strings

`startsWith()` / `endsWith()` fail on smartscape ID fields with a `DATATYPE_MISMATCH` warning and return empty results. This is despite CoPilot claiming they work — tested and confirmed broken. Use `matchesValue()` with `toString()`:

```dql
-- WRONG: returns warning "should be a string, but was a smartscape id" + empty results
smartscapeEdges "*" | filter startsWith(source_id, "SERVICE-")

-- CORRECT: cast to string first, then use pattern matching
smartscapeEdges "*" | filter matchesValue(toString(source_id), "SERVICE-*")
```

## Coloring Format Notes

**Do not use the `thresholds` format when you need a catch-all baseline color.** The UI converts `thresholds` → `coloring.colorRules` on save but silently drops any rule without an explicit lower bound. Values below your first threshold render white with no error or warning. This is easy to miss because the dashboard deploys successfully — the tile just has no color.

Always author `coloring.colorRules` directly (see Coloring section above). The `thresholds` format is safe only for table columns where every possible value is guaranteed to match at least one explicit rule.

When round-tripping a dashboard (export → edit → apply), keep whatever format the export produced.

## Important Notes
- Field is `.name` NOT `.title` (opposite of workflows).
- **Always quote `"y"`** in layout YAML to prevent boolean parsing.
- Always set `davis: { enabled: false, davisVisualization: { isAvailable: true } }` on data tiles.
- Use `makeTimeseries` for log/span-based time series in tile queries; `timeseries` for metrics.
- The `version` field warning on create is benign — can be ignored.
- No `id` field in YAML → creates new dashboard; with `id` → updates existing.
- To learn from an existing dashboard: `dtctl get dashboard <id> -o yaml --plain`.
