package diagnostic

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/Dynatrace/dtctl/sdk/urls"
)

// URLProblem describes a detected issue with an environment URL.
// Alias for urls.Problem from the SDK.
type URLProblem = urls.Problem

// CheckEnvironmentURL inspects an environment URL for common mistakes.
// Delegates to urls.Check from the SDK.
func CheckEnvironmentURL(environmentURL string) []URLProblem {
	return urls.Check(environmentURL)
}

// URLSuggestions returns troubleshooting suggestions based on URL problems.
// This adds the dtctl-specific "Update with: dtctl ctx set" hint.
func URLSuggestions(environmentURL string) []string {
	suggestions := urls.Suggestions(environmentURL)
	if len(suggestions) > 0 {
		suggestions = append(suggestions, "Update with: dtctl ctx set <name> --environment <correct-url>")
	}
	return suggestions
}

// SupportedPlatform names the only platform dtctl supports. Keep it in step
// with the supported-platform statement in README.md.
const SupportedPlatform = "Dynatrace SaaS on Grail (Gen3)"

// DtmgdURL is the sibling CLI for Dynatrace Managed.
const DtmgdURL = "https://github.com/dynatrace-oss/dtmgd"

// IsManagedEnvironmentURL reports whether environmentURL is unambiguously a
// Dynatrace Managed (or classic ActiveGate) environment URL: its path starts
// with /e/<environment-id> and its host is not a Dynatrace platform ("apps")
// host. Platform environment URLs are bare origins, so such a URL can never
// reach a supported environment. Unknown hosts without that path are not
// matched: they may be custom or internal stages and are left alone.
func IsManagedEnvironmentURL(environmentURL string) bool {
	if environmentURL == "" {
		return false
	}
	u, err := url.Parse(urls.Normalize(environmentURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	if strings.Contains(strings.ToLower(u.Hostname()), ".apps.") {
		return false
	}
	segs := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	return len(segs) >= 2 && strings.EqualFold(segs[0], "e") && segs[1] != ""
}

// UnsupportedPlatformError returns an error when environmentURL is
// unambiguously a Dynatrace Managed URL (see IsManagedEnvironmentURL), and nil
// otherwise. Commands that store or log in to an environment call it so a
// Managed URL fails up front instead of at the first API call. It is a plain
// error, not an *Error, so callers can mark it as a usage error: an *Error
// would take its exit code from the (absent) HTTP status.
func UnsupportedPlatformError(operation, environmentURL string) error {
	if !IsManagedEnvironmentURL(environmentURL) {
		return nil
	}
	return fmt.Errorf("failed to %s: %q looks like a Dynatrace Managed environment URL (/e/<environment-id>); dtctl supports %s only\n"+
		"  • For Dynatrace Managed, use dtmgd: %s\n"+
		"  • For Dynatrace SaaS, use the platform URL: https://<environment-id>.apps.dynatrace.com",
		operation, environmentURL, SupportedPlatform, DtmgdURL)
}

// fixDomain replaces oldSuffix with newSuffix in the URL, case-insensitively.
// Kept for test compatibility.
func fixDomain(rawURL, oldSuffix, newSuffix string) string {
	lower := strings.ToLower(rawURL)
	idx := strings.Index(lower, strings.ToLower(oldSuffix))
	if idx < 0 {
		return rawURL
	}
	return rawURL[:idx] + newSuffix + rawURL[idx+len(oldSuffix):]
}
