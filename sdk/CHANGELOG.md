# Changelog

All notable changes to the dtctl SDK (`github.com/Dynatrace/dtctl/sdk`).

From the first release after 0.49.0, release-please writes each entry from the
conventional commits that changed `sdk/`, and lists breaking changes under
"BREAKING CHANGES". Don't edit those entries by hand. The SDK has no GitHub
Release of its own, so this file is its release notes.

The entries below were written by hand, in the
[Keep a Changelog](https://keepachangelog.com/) format.

## 0.3.0 to 0.49.0

### Changed

- **Versioning is now aligned with the dtctl CLI.** The SDK is tagged `sdk/vX.Y.Z` at the same commit as the CLI's `vX.Y.Z`, so the next release jumps from `0.2.0` to the CLI's version rather than to `0.3.0`. Nothing about the API changes; the alignment is what makes the CLI module's dependency on the SDK resolvable for external importers (see `docs/dev/SERVICE_ENGINE_DESIGN.md`). A new tag therefore appears on every CLI release, whether or not `sdk/` changed — this file remains the record of what actually moved.

- `sdk/api/extension` — An HTTP 403 now wraps the `*httpclient.APIError` (`errors.As` finds it, `errors.Is(err, httpclient.ErrForbidden)` holds) instead of discarding it, and the error text gains the API error as a suffix: `access denied to extension "x": API error (403): …`.

### Added

- `sdk/api/anomalydetector` — Reads custom Davis anomaly detectors, settings objects of `builtin:davis.anomaly-detectors`: `Handler.List` (sorted by title, with an enabled filter) and `Handler.Get`, decoded into title, description, enabled, source, event type and analyzer name and input, with the full value kept. Built on `sdk/api/settings`.

- `sdk/api/livedebugger` — `DecodeSnapshotRecords` decodes the protobuf `snapshot.data` of Live Debugger snapshot records returned by DQL into a `parsed_snapshot` tree, optionally simplified to plain values (`SimplifySnapshotValues`). The generated protobuf types it uses are `sdk/proto/livedebugger`. Both moved here from the CLI, which keeps only the table summary.

- `sdk/inventory` — Environment data-inventory discovery engine: capabilities present/absent/unknown with cited evidence, live entity census, buckets, data-object catalog partition, and a budgeted discovery battery. Execution-agnostic — every query runs through a caller-supplied `Runner` interface, so backend services can embed discovery with their own DQL client. Definitions parsing is byte-based (`ParseDefinitions`); file loading stays in the CLI layer. Definition sets constructed in Go (bypassing `ParseDefinitions`) are checked by `ValidateDefinitions`, which `Discover` runs up front — a malformed or nil definition fails fast instead of being silently skipped.

- `sdk/api/query` — `ExecuteRequest.PollingPromiseSeconds` field maps to the new `pollingPromiseSeconds` body parameter on `query:execute`, instructing the backend to auto-cancel a running query if the client does not poll within the specified number of seconds. `Handler.ExecuteAndPoll` defaults the field to 5 seconds when the caller leaves it unset; a caller-supplied non-zero value is preserved.

- `sdk/api/document` — `Handler.MakeDocumentPublic` and `Handler.MakeDocumentPrivate` set a document's visibility through the Document API's `:makePublic` / `:makePrivate` actions, which take no locking version and are a no-op when the document is already in that state.

- `sdk/api/document` — `DocumentMetadata.IsReshareable` (`*bool`, nil when the API omits it) says whether users with write access may share the document.

- `sdk/inventory` — `SampledOf` reads from a query response's Grail metadata whether the environment applied sampling, which is what a `Runner` puts in `RunResult.Sampled`. It joins `ColumnTypesOf` and `FirstTruncationCause` as the third field a `Runner` should fill through a helper. A `Runner` that leaves the field unset loses the sampled recovery of a scan-capped signal, which then stays `unknown`.

- `sdk/session` — `ErrConfigNotFound`: config loading wraps it when the file does not exist, so a caller can tell a missing file (`errors.Is`) from one that exists but could not be read, and start a new config only for the former. The error text is unchanged. `ResolveEnvironment(raw, local)` returns the environment URL the loader makes of a context's unexpanded `environment` value, under the rules of a trusted file or of an auto-discovered `.dtctl.yaml`.

- `sdk/session` — Typed errors, so a caller can classify a failure without reading its message: `ErrNoCurrentContext` (`errors.Is`), `ContextNotFoundError`, `TokenRefreshError` and `ConfigError` (`errors.As`). `ConfigError` marks a config that loaded but cannot be used as written: an auto-discovered `.dtctl.yaml` whose environment did not resolve or is not a Dynatrace origin, or that may not use the token it names, and a token missing from a sealed config. `CurrentContextObj`, `GetContext`, `DeleteContext`, `NewClientFromConfig`, token lookup and token refresh now return them. The error text is unchanged.

- `sdk/httpclient` — `TimeoutError` and `Timeoutf`: an operation that gave up because its time budget ran out. It implements `Timeout() bool` like `net.Error`. `sdk/api/analyzer` (execution wait), `sdk/api/previewprocessor` (HTTP 408) and `sdk/session` (refresh lock, keyring prompt) return it. The error text is unchanged.

### Fixed

- `sdk/inventory` — The sampled recovery of a scan-capped signal (`Discover` in windowed mode) changes as follows. A rung that comes back without the sampled flag and matched nothing no longer ends the walk, and a refusal met after a thin hit keeps that hit. A sampled hit is dated by the newest record any response of the walk matched, the capped probe's included, and against a clock reading taken before the rung that returned it. A hit of fewer than 30 sampled records is never `stale`: it is `live` or `unknown`, and the `unknown` keeps `Records`, `SamplingRatio` and `RecordsSampled`. The evidence no longer says the environment does not support sampling after a rung that was flagged as sampled or after an unflagged rung cut short by something other than the scan limit. The wrong-scope note is not added when any signal carries a count. The walk keeps the thickest hit it made, ends at a thin hit once a record inside the stale threshold has been seen, and appends the reason to the evidence when a rung failed or the query budget refused it. A sampling bias below one second is neither printed nor used to withhold a verdict. A count a `Runner` hands over as `json.Number` is read instead of counted as zero.

### Deprecated

- `sdk/api/document` — `Handler.SetDocumentPublic`: use `MakeDocumentPublic`. It now calls `:makePublic` and ignores its version argument, instead of sending the deprecated `isPrivate` field of `PATCH /documents/{id}`, so it no longer returns `ErrVersionConflict`.

## [0.2.0] - 2026-05-16

### Added

- `sdk/api/` — Typed Go clients for 16 Dynatrace REST APIs, each with CRUD operations, pagination, and structured error handling:
  `analyzer`, `appengine`, `bucket`, `copilot`, `document`, `edgeconnect`, `extension`, `hub`, `iam`, `livedebugger`, `notification`, `query`, `segment`, `settings`, `slo`, `workflow`.

### Changed

- `sdk/httpclient` — Logger is now wired through the HTTP client; callers can inject a `Logger` to get request-level debug output.

### Dependencies

- Bump go-resty to v2.17.2, godbus to v5.2.2, go-keyring to v0.2.8.
- Bump golang.org/x/net.

## [0.1.0] - 2026-05-09

### Added

- `sdk/urls` — Dynatrace environment URL validation and correction.
- `sdk/auth` — Token type detection and classification.
- `sdk/httpclient` — HTTP client with retry, typed errors, and pagination.
- `sdk/agentmode` — AI agent detection and structured JSON envelope.
- `sdk/credstore` — OS keyring and file-based credential storage.
