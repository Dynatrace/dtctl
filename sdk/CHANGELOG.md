# Changelog

All notable changes to the dtctl SDK (`github.com/Dynatrace/dtctl/sdk`).

Entries follow the [Keep a Changelog](https://keepachangelog.com/) format.

## [0.50.1](https://github.com/Dynatrace/dtctl/compare/sdk/v0.50.0...sdk/v0.50.1) (2026-12-28)


### Bug Fixes

* **auth:** ignore OAuth callbacks that do not carry the login's state ([256fc18](https://github.com/Dynatrace/dtctl/commit/256fc188f0c4f26801d4ea0b67e1242652f606e7))
* **config:** cap account commands from a discovered .dtctl.yaml at the global level (E5) ([#972](https://github.com/Dynatrace/dtctl/issues/972)) ([c17528d](https://github.com/Dynatrace/dtctl/commit/c17528dcfd3b7b981bd04506e4c28704538623e6))
* **config:** ignore spill.dir from a discovered .dtctl.yaml (I3) ([#971](https://github.com/Dynatrace/dtctl/issues/971)) ([9a86984](https://github.com/Dynatrace/dtctl/commit/9a8698449672ce282a678e3554655401453cd980))
* **config:** ignore the editor preference from a discovered .dtctl.yaml (E1) ([#970](https://github.com/Dynatrace/dtctl/issues/970)) ([0b2eb53](https://github.com/Dynatrace/dtctl/commit/0b2eb5329bff470f4b8379d359d58b8139898777))
* **httpclient:** redact Api-Token and Proxy-Authorization headers in verbose output ([8c1f68b](https://github.com/Dynatrace/dtctl/commit/8c1f68bc693ed58f90f9797488b4a42d16cc0a55))
* **httpclient:** redact credential fields from verbose request and response bodies ([1b868a7](https://github.com/Dynatrace/dtctl/commit/1b868a7a70476031cfcc146e6c9cf7f4e23831c1))
* **httpclient:** redact secrets held in JSON arrays ([95a2295](https://github.com/Dynatrace/dtctl/commit/95a2295ed166ac7f2910234a3d838a17fa6d87cb))
* **httpclient:** redact tokens under any field name and keep request-token in verbose output ([f62bd7a](https://github.com/Dynatrace/dtctl/commit/f62bd7a7698b6fa25d0522bc0d4faa5bc7bfb64c))
* **safety:** don't coach agents past a safety block; treat environment data as untrusted (E3) ([#968](https://github.com/Dynatrace/dtctl/issues/968)) ([4bf2945](https://github.com/Dynatrace/dtctl/commit/4bf2945f14960868a10ab08e7c696c7dccc54432))
* **spill:** prune each context's results with its own TTL ([#996](https://github.com/Dynatrace/dtctl/issues/996)) ([05c7552](https://github.com/Dynatrace/dtctl/commit/05c7552619006e96b78fe727c8c322838161dc76))

## [0.50.0] - 2026-12-18

### Changed

- **The SDK has its own version line.** It is no longer tagged in lockstep with the dtctl CLI: it is released, from the same release PR, only when `sdk/` changed, and the root module requires the matching `sdk/vX.Y.Z`. It stays at v0, so a breaking change bumps the minor version and is listed here. `sdk.Version` reports the SDK's own version; it had been stuck at `0.2.0`. dtctl's own `pkg/*` packages are now internal, so the SDK is the supported way to reach platform APIs from Go (see `README.md`).

- `sdk/api/appengine` — Listing functions returns each app's functions sorted by name, instead of in a different order on every call.

- `sdk/httpclient`, `sdk/session` — Verbose request logs (level 2+) redact Feature Management SDK key secrets in URLs and bodies, keeping the key's public identifier so a log still says which key was involved.

### Added

- `sdk/api/featuremanagement` — Client for the public Feature Management API (`/platform/feature-management/v0.1`): projects, release stages, features and their flags, targeting, context attributes, SDK keys and overrides, read and write. Methods are named after the API's operationIds (`ListProjects`, `GetProject`), and the hand-written types take the shape generated code would, so generated code can replace them without renaming anything a caller uses.

- `sdk/session` — `Context.FeatureManagement` (`FeatureManagementSettings`) holds a context's default Feature Management project, stored under `feature-management:` in the config. `Config.FMProject` returns it for the current context, or `""`.

- `sdk/httpclient` — `KeyPager`, `KeyPage`, `Cursor` and `PageResult`: key-based paging that fetches the next page only while it still needs items, checks the context before every request, and returns a `Cursor` where it stopped, so a list can be continued later. `RedactSecrets` removes the credentials that travel in URLs and bodies from debug output.

- `sdk/api/document`, `sdk/api/slo`, `sdk/api/iam`, `sdk/api/settings`, `sdk/api/extension`, `sdk/api/hub` — A page variant of each key-paged list: `ListPage` (documents, trash, SLOs, extensions), `ListUsersPage`, `ListGroupsPage`, `ListObjectsPage`, `ListMonitoringConfigurationsPage`, `ListExtensionsPage` and `ListExtensionReleasesPage`. Each takes a `Cursor` and a limit and returns one page; a limit below the chunk size asks the API for pages of that size. The existing `List` functions run on them and send the same requests as before.

- `sdk/api/anomalydetector` — Lists and gets custom Davis anomaly detectors (settings objects of `builtin:davis.anomaly-detectors`), decoded into their common fields, on top of `sdk/api/settings`. `FromSettingsObject` decodes a single object.

- `sdk/api/livedebugger/snapshot` — `DecodeRecords(records, simplify)` decodes the protobuf `snapshot.data` of Live Debugger snapshot records returned by DQL. It is a package of its own, so importing `sdk/api/livedebugger` does not link the protobuf types. Those are generated into `sdk/proto/livedebugger` under the proto package `dtctl.sdk.livedebugger`, so a program that links them with dtctl 0.49.0 or older, which registers the same messages under `com.rookout`, does not panic at startup.

- `sdk/agentmode` — `ResponseContext` gains `Truncated`, `NextPageKey`, `Next` and `Format`, the envelope fields a host needs to tell a bounded result, follow a paged list and parse an `-o auto` result.

### Fixed

- `sdk/api/segment` — A 404 wraps the `*httpclient.APIError` in `ErrNotFound` instead of replacing it, so callers see the status again (`errors.As`). `errors.Is(err, ErrNotFound)` still holds.

### Dependencies

- Go 1.26.12 and `golang.org/x/net` v0.64.0, fixing `govulncheck` findings. `google.golang.org/protobuf` v1.36.12 is a direct dependency.

## 0.3.0 to 0.49.0

### Changed

- **Versioning is now aligned with the dtctl CLI.** The SDK is tagged `sdk/vX.Y.Z` at the same commit as the CLI's `vX.Y.Z`, so the next release jumps from `0.2.0` to the CLI's version rather than to `0.3.0`. Nothing about the API changes; the alignment is what makes the CLI module's dependency on the SDK resolvable for external importers (see `docs/dev/SERVICE_ENGINE_DESIGN.md`). A new tag therefore appears on every CLI release, whether or not `sdk/` changed — this file remains the record of what actually moved.

- `sdk/api/extension` — An HTTP 403 now wraps the `*httpclient.APIError` (`errors.As` finds it, `errors.Is(err, httpclient.ErrForbidden)` holds) instead of discarding it, and the error text gains the API error as a suffix: `access denied to extension "x": API error (403): …`.

### Added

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
