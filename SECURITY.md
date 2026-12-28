# Security Policy

## Reporting a Vulnerability

If you believe you have found a security vulnerability in dtctl, please report it to us as described below.

### How to Report

**Please do not report security vulnerabilities through public GitHub issues.**

Instead, report them privately through GitHub's vulnerability reporting, which is the dedicated mechanism for this repository:

1. Open the [Security tab of the dtctl repository](https://github.com/Dynatrace/dtctl/security).
2. Click **Report a vulnerability**.
3. Fill in the advisory form with the details listed below.

Your report stays private between you and the dtctl maintainers until a fix is ready and a disclosure date has been agreed.

Please include the requested information listed below (as much as you can provide) to help us better understand the nature and scope of the possible issue:

- Type of issue (e.g., buffer overflow, SQL injection, cross-site scripting, etc.)
- Full paths of source file(s) related to the manifestation of the issue
- The location of the affected source code (tag/branch/commit or direct URL)
- Any special configuration required to reproduce the issue
- Step-by-step instructions to reproduce the issue
- Proof-of-concept or exploit code (if possible)
- Impact of the issue, including how an attacker might exploit the issue

This information will help us triage your report more quickly.

### What to Report

**Please report (examples):**
- Potential security vulnerabilities in dtctl
- Vulnerabilities in dtctl dependencies

**Please do not report (examples):**
- Requests for security feature enhancements
- Assistance with security-related configuration
- Issues unrelated to security

### Response Process

We will acknowledge receipt of your vulnerability report and send you regular updates about our progress.

The Dynatrace Open Source Community and the bug submitter will negotiate a public disclosure date. We prefer to fully remediate the bug before public disclosure, which may take time depending on complexity.

**Typical disclosure timeline:**
- Immediate if vulnerability is already publicly known
- Within 7 days for issues with straightforward mitigation
- Several weeks for complex issues requiring significant code changes

### Confidentiality

All vulnerability information will be kept confidential within the dtctl maintainers and Dynatrace Open Source Community, except as necessary for remediation.

## Security Best Practices for Users

When using dtctl, follow these security best practices:

1. **Token Storage**: dtctl stores API tokens securely. Never commit config files containing tokens to version control.

2. **File Permissions**: Config files are created with restrictive permissions (0600 for files, 0700 for directories). Do not change these permissions.

3. **Network Security**: dtctl communicates exclusively over HTTPS with Dynatrace environments. Verify SSL certificates are valid.

4. **Editor Integration**: When using `dtctl edit`, ensure your EDITOR environment variable points to a trusted executable.

5. **Untrusted Input**: Be cautious when executing DQL queries or workflows from untrusted sources.

6. **Updates**: Keep dtctl updated to the latest version to receive security patches.

## Current Security Status

**Security Features Implemented** (as of 2026-01-09):

- ✅ **Secure Token Storage**: Tokens are stored in the OS keyring (macOS Keychain, Linux Secret Service, Windows Credential Manager) instead of plaintext config files
- ✅ **Input Validation**: Editor paths and file operations are validated to prevent command injection
- ✅ **Dependency Scanning**: `govulncheck` scans both Go modules on every pull request, on every push to main, daily, and as a release gate: the release workflow runs it before release-please, so no release is tagged while it reports a reachable vulnerability
- ✅ **Static Analysis (SAST)**: CodeQL analyzes both Go modules on every pull request, on every push to main, and weekly, with the `security-and-quality` query suite; `golangci-lint` (staticcheck, govet, errcheck, gocritic) runs on every pull request and push to main

### Handling scanner findings

- **govulncheck**: a finding blocks the release. Fix it by upgrading the affected module or Go toolchain; Dependabot opens most of these upgrades.
- **CodeQL**: maintainers review new findings on the pull request that introduces them. A real vulnerability is fixed before merge, or tracked as an issue with a severity; a false positive is marked as such in the tool with a short reason. Open High findings are resolved, or carry an approved exception, before a release.

To migrate existing plaintext tokens to secure storage:
```bash
dtctl config migrate-tokens
```

Which launch security controls apply to dtctl, and why, is recorded in [docs/dev/SECURITY_POSTURE.md](docs/dev/SECURITY_POSTURE.md).

---

This security policy is based on the [Dynatrace Open Source Security Policy](https://github.com/dynatrace-oss).
