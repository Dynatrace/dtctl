package engine

import (
	"runtime/debug"
	"strings"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/cmd"
	"github.com/Dynatrace/dtctl/internal/version"
	"github.com/Dynatrace/dtctl/internal/vfs"
)

// The exit codes of Result.ExitCode and UsageError.ExitCode. They are the
// dtctl process's own exit codes: a command line exits with the same code
// from the CLI and from the engine.
const (
	ExitSuccess         = client.ExitSuccess
	ExitError           = client.ExitError
	ExitUsageError      = client.ExitUsageError
	ExitAuthError       = client.ExitAuthError
	ExitNotFoundError   = client.ExitNotFoundError
	ExitPermissionError = client.ExitPermissionError
)

// HeaderRefusedError is the error Execute returns when a WithHeaderPolicy
// policy refuses a name in Request.Headers. Header is the refused name,
// canonicalized, and Reason is what the policy returned. Session is true for
// a header of Request.Headers.
type HeaderRefusedError = cmd.HeaderRefusedError

// FileKey is the name Request.Files, Result.Files and Parsed's file lists
// use for a path: "x.yaml", "./x.yaml" and "/x.yaml" are all "x.yaml". A host
// that matches paths against those maps uses it instead of a rule of its own.
func FileKey(path string) string {
	return vfs.Key(path)
}

// modulePath is the path of the module this package belongs to.
const modulePath = "github.com/Dynatrace/dtctl"

// Version is the version of dtctl that this package runs, without a leading
// "v", as `dtctl version` prints it ("1.0.0").
//
// A program that imports this package gets the version of the dtctl module
// its build selected, so a build of an unreleased commit reports its
// pseudo-version ("1.0.1-0.20270105120000-abcdef123456"). In the dtctl binary,
// and in a build that recorded no module versions, it is the version dtctl
// names for itself.
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Path != modulePath {
		for _, dep := range info.Deps {
			if dep.Path != modulePath {
				continue
			}
			v := dep.Version
			if dep.Replace != nil && dep.Replace.Version != "" {
				v = dep.Replace.Version
			}
			if v != "" {
				return strings.TrimPrefix(v, "v")
			}
		}
	}
	return version.Version
}
