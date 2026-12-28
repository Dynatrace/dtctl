# Support

dtctl supports Dynatrace SaaS on Grail (Gen3) only. Dynatrace Managed and classic (non-platform) environments are not supported; for Managed, use [dtmgd](https://github.com/dynatrace-oss/dtmgd).

## Getting help

- **Dynatrace customers**: [Dynatrace Support](https://support.dynatrace.com) is the official channel for support requests, including requests about dtctl.
- **Community bugs and feature requests**: [open a GitHub issue](../../issues/new). Include the `dtctl version` output, the command you ran, and the (redacted) error message. GitHub issues are handled on a best-effort basis.
- **Contributing**: see [CONTRIBUTING.md](CONTRIBUTING.md).
- **Security vulnerabilities**: do not use public issues. Follow [SECURITY.md](SECURITY.md).

## Supported versions

Only the latest release is supported. Fixes ship in the next release; they are not backported to older versions. Before reporting a problem, upgrade and check whether it still occurs.

## Unsupported configurations

Support covers the official release binaries, installed from a tagged [GitHub release](../../releases) or through the official Homebrew tap, at the latest version. The following are outside that scope:

- **Forks and modified source.** Builds of a fork, or of this repository with local changes, are not supported. Reproduce the problem with an official release binary before reporting it.
- **Builds of untagged commits.** A build of `main`, a branch or any commit that is not a release tag is not supported, whoever built it. This includes `go install` builds and builds from source (`make build`). A build without release ldflags reports the version of the last release it was cut from, so `dtctl version` may not describe the code it contains. A `commit` of `unknown` means the binary is not an official release.
- **Third-party plugins.** `dtctl-*` executables found on `PATH` are not part of dtctl. Run `dtctl plugin list` to check whether a plugin is involved, and reproduce the problem without it before reporting.
- **Embedding dtctl as a library or service.** Running dtctl in-process (`pkg/engine`) or through `dtctl serve` is not supported. `serve` is `development` tier.
- **`experimental` and `development` features.** See [Stability](#stability). Failures from a `development` command on an environment that does not have the underlying feature are expected.

Include the `dtctl version` output in every report so these cases can be told apart.

## Stability

Some commands and flags are `experimental` or `development` tier and may change or be removed. See [docs/STABILITY.md](docs/STABILITY.md) for what each tier promises.
