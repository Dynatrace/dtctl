# Security Posture

This document records which launch security controls apply to dtctl, and why.
It covers decisions as well as controls, so a reviewer can see that an item
was considered, not skipped. How to report a vulnerability is in
[SECURITY.md](../../SECURITY.md).

## What dtctl is, for security purposes

dtctl is a client. It runs on the user's machine or in their pipeline and
calls existing Dynatrace platform APIs with the user's own credentials. It
has no hosted backend: Dynatrace runs no dtctl service, holds no dtctl data,
and exposes no dtctl endpoint.

Two parts of the code can run inside someone else's process:

- `pkg/engine`, the library that runs one dtctl command line per request
  ([SERVICE_ENGINE_DESIGN.md](SERVICE_ENGINE_DESIGN.md)).
- `dtctl serve http`, a reference server over that library. It is a
  development-tier command, registered only after an explicit opt-in, and it
  listens on loopback by default.

A product that embeds the engine and exposes it as a service runs that
service, and that product's own launch review covers it.

## Continuous scanning

Dependency scanning, static analysis, and release signing are listed in
[SECURITY.md](../../SECURITY.md), with how their findings are handled.

## Credentials at rest

**Decision (2026-12-17): plain owner-only files are accepted as the
fallback credential store.**

dtctl keeps OAuth and platform tokens in the OS keyring (macOS Keychain,
Windows Credential Manager, Linux Secret Service). Where there is no keyring
(headless Linux, containers, build agents), the user can opt into file
storage. The OAuth tokens are then written unencrypted to
`$XDG_DATA_HOME/dtctl/oauth-tokens/`: the directory is mode `0700`, and each
file is mode `0600`. The config file, which can carry token values a user
puts there, is also written with mode `0600`.

Why this meets the bar:

- **It is never silent.** File storage needs `DTCTL_TOKEN_STORAGE=file` or a
  yes to a one-time prompt, which is never asked in scripts or CI. A remembered
  yes applies only while the machine has no keyring, and a locked or broken
  keyring is reported as an error rather than falling back.
- **Encrypting the files would not raise the bar.** dtctl must read the token
  without asking for a password on every command, so the decryption key would
  have to sit on the same disk, readable by the same user. Anyone who can read
  the token file could read the key too.
- **The boundary is the same one other tools rely on.** Owner-only permissions
  stop other local users, which is what an unlocked Linux keyring stops as
  well. A process running as the same user can read either one. This matches
  established CLIs: SSH private keys, kubeconfig, the AWS CLI credentials file,
  and the GitHub CLI's file fallback.
- **Lost devices and backups are covered elsewhere.** Disk encryption, not
  per-file encryption by the application, is the control for those.

Why the keyring stays the default: on platforms with per-application access
control (macOS Keychain), it also keeps other programs of the same user away
from the token.

The decision holds only while:

- file storage stays opt-in, never chosen silently;
- the `0700`/`0600` modes stay in place;
- [CONFIGURATION.md](../CONFIGURATION.md) keeps stating that the files are not
  encrypted.

Revisit it if any of these changes.

## Launch controls that do not apply

The following launch checklist controls assume a service with an attack surface
of its own. dtctl has none, so they are recorded here as not applicable rather
than skipped.

| Control | Why it does not apply | What covers the risk instead |
|---|---|---|
| Internal penetration test | A penetration test probes a deployed system: its endpoints, its network, its hosting. dtctl has no deployment to probe. Its attack surface is local: the files and arguments it reads and the responses it receives. | Code security review, static analysis (CodeQL, golangci-lint) and dependency scanning (govulncheck) on every change. The platform APIs dtctl calls are tested as part of the platform. |
| Network allow-lists and Kubernetes network policies | dtctl opens no listening port and runs in no Dynatrace cluster. It makes outbound HTTPS calls to the environment the user configures. | The user's own network controls. Dynatrace platform APIs enforce authentication and authorization. |
| DDoS protection (AWS Shield Advanced) | There is no dtctl endpoint to flood. The traffic dtctl generates reaches platform APIs, which carry their own protection and rate limits. | Platform rate limiting. dtctl retries with exponential backoff, and resends a POST or PATCH only when the server cannot have acted on it. |

These decisions change if Dynatrace ever operates `dtctl serve` or
`pkg/engine` as a hosted service. That service would then need all three
controls in its own launch review.
