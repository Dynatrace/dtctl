# dtctl SDK

A shared Go module for building tools and integrations against the Dynatrace platform, extracted from [dtctl](https://github.com/Dynatrace/dtctl).

## Install

```bash
go get github.com/Dynatrace/dtctl/sdk@latest
```

## Versioning

The SDK is part of dtctl and ships from this repository, with its own version
line, tagged `sdk/vX.Y.Z`. It stays at v0, outside the Go compatibility promise
that dtctl's `pkg/engine` makes from 1.0. What you can rely on:

- It is maintained together with dtctl.
- Breaking changes bump the minor version and are listed in
  [CHANGELOG.md](CHANGELOG.md), which release-please writes from the
  conventional commits that changed `sdk/`.
- There is no compatibility promise while it is 0.x.

A dtctl release that changes anything under `sdk/` also releases the SDK, and
`sdk/vX.Y.Z` is tagged at the same commit as dtctl's `vX.Y.Z`. A release that
changes nothing here creates no SDK tag. The CLI module's `go.mod` at each dtctl
tag names the SDK version that release was built with.

## What's in the SDK

### Infrastructure

| Package | Description |
|---------|-------------|
| `sdk/httpclient` | HTTP client with retry, rate limiting, typed errors, pagination helpers |
| `sdk/auth` | Token type detection (API token vs OAuth/Bearer) |
| `sdk/urls` | Dynatrace environment URL validation and normalization |
| `sdk/agentmode` | AI agent environment detection and structured JSON envelope |
| `sdk/inventory` | Environment data-inventory discovery — capabilities present/absent/unknown with evidence, entity census, buckets — driven through a caller-supplied DQL `Runner` |

### API wrappers (`sdk/api/`)

Thin, typed Go clients for Dynatrace REST APIs. Each package covers one API surface with CRUD operations, pagination, and structured error handling.

| Package | API |
|---------|-----|
| `api/analyzer` | Query analyzer (DQL validation) |
| `api/anomalydetector` | Custom Davis anomaly detectors (read, through the Settings API) |
| `api/appengine` | App Engine (functions) |
| `api/bucket` | Grail bucket management |
| `api/classicpipelinestranslate` | Classic pipeline translation |
| `api/copilot` | Davis Copilot completions |
| `api/document` | Documents (dashboards, notebooks) + trash |
| `api/edgeconnect` | EdgeConnect management |
| `api/extension` | Extensions 2.0 lifecycle |
| `api/hub` | Dynatrace Hub items |
| `api/iam` | Account-level IAM (groups, users, policies) |
| `api/livedebugger` | Live debugger sessions |
| `api/livedebugger/snapshot` | Decoding of Live Debugger snapshot records from DQL (`DecodeRecords`). Not compatible in one program with dtctl v0.49.0 or older, which registers the same protobuf types |
| `api/notification` | Notification/alerting configuration |
| `api/platformtoken` | Account platform-token management |
| `api/query` | DQL query execution |
| `api/segment` | Data segments |
| `api/serviceuser` | Account service-user management |
| `api/settings` | Settings 2.0 objects |
| `api/slo` | Service Level Objectives |
| `api/workflow` | Workflow CRUD and execution |

## What goes into the SDK

- **Direct REST API wrappers.** One package per Dynatrace API surface, exposing typed Go structs and CRUD functions that map 1:1 to API endpoints.
- **Shared infrastructure.** HTTP client, auth, URL handling, credential storage -- anything two or more consumers would need.
- **No CLI concerns.** No Cobra, no Viper, no terminal formatting, no interactive prompts.

## What does NOT go into the SDK

- **Convenience wrappers that compose multiple APIs.** If a function calls API A then API B (e.g. creating an environment share link and then making the document public), it belongs in the CLI.
- **Display/formatting logic.** Functions like `populateDisplayFields`, `GetRaw`, DQL-to-AST conversion, or anything that transforms data for human consumption.
- **Packages that wrap non-Dynatrace APIs** or aggregate multiple API calls into a higher-level operation (e.g. `azureconnection`, `gcpconnection`).
- **CLI-specific types.** Structs with fields that only exist for display purposes (e.g. `VariablesDisplay`, computed summary fields).
- **Lookup/resolution helpers.** Name-to-ID resolution, interactive disambiguation, resource resolvers.

## Design principles

- **No global state.** Everything is constructed explicitly.
- **No file I/O.** The SDK never reads from files or stdin. Functions like `ReadFileOrStdin` and `ParseInputFromFile` belong in the CLI layer (`pkg/resources/`). SDK functions accept Go types, never file paths.
- **Minimal dependencies.** No Cobra, Viper, logrus, or OpenTelemetry.
- **One-way dependency.** CLI -> SDK, never SDK -> CLI.
- **Logging is injected.** The SDK accepts a `Logger` interface; it never imports a logging library.
- **Errors are typed.** Use `errors.Is`/`errors.As` reliably. API errors follow the format `"API error (<code>): <message>"`; the upstream response body is never part of `Error()` and is available in `APIError.Details`.

## Versioning

See [Versioning](#versioning) at the top: `sdk/v0.x.y`, with breaking changes in
minor releases and no compatibility promise during v0.
