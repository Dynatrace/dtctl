package cmd

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// hostFileAccessRoots are the trees the guard scans, relative to this package's
// directory. internal/cmd/ holds the flag plumbing and the rest of internal/ the code it delegates to —
// a user-named path is just as request-bound one call deeper, which is exactly
// how `dtctl diff -f a.yaml -f b.yaml` (internal/diff) and `dtctl inspect <file>`
// (internal/inspect) escaped the seam while an internal/cmd/-only scan stayed green.
//
// sdk/ is deliberately out of scope: it is a separate module with no notion of
// a dtctl invocation, and sdk/session owns the config file and credential
// stores by contract (see docs/dev/CONFIG_CONTRACT.md).
var hostFileAccessRoots = []string{"../.."}

// hostFileAccessAllowlist records every file permitted to touch the host
// filesystem directly, keyed by slash-separated path from the repository root,
// with the reason it is not request state. A file not listed here must read and
// write user-supplied paths through internal/vfs.
//
// The distinction is *whose* file it is:
//
//   - a path the user named on the command line (-f, --file, --data-file, a
//     query file, a file to diff) is request state — under an embedded
//     invocation it exists only in the request's virtual filesystem, so it must
//     go through vfs
//   - a path dtctl chose itself (an editor round-trip temp file, the config
//     file, a spill buffer) is host state and belongs on the host disk
//
// Host state is only defensible when an embedded invocation cannot reach it, so
// each entry below names what keeps it unreachable: a blocked command, an
// ungranted capability, or both.
var hostFileAccessAllowlist = map[string]string{
	// The config file is host state by definition, and the whole `config`
	// command tree is unavailable in a service (engine policy).
	"internal/cmd/config.go": "reads/writes the local dtctl config file — host state, and `config` is blocked in a service",

	// Editor round-trip files are dtctl's own scratch space: written to the
	// host, opened in the host's editor, read back. `edit` requires the Editor
	// capability and is blocked in a service, so this never runs embedded.
	"internal/cmd/edit_anomalydetector.go": "editor round-trip temp file (Editor capability, blocked in a service)",
	"internal/cmd/edit_aws.go":             "editor round-trip temp file (Editor capability, blocked in a service)",
	"internal/cmd/edit_azure.go":           "editor round-trip temp file (Editor capability, blocked in a service)",
	"internal/cmd/edit_documents.go":       "editor round-trip temp file (Editor capability, blocked in a service)",
	"internal/cmd/edit_gcp.go":             "editor round-trip temp file (Editor capability, blocked in a service)",
	"internal/cmd/edit_segments.go":        "editor round-trip temp file (Editor capability, blocked in a service)",
	"internal/cmd/edit_settings.go":        "editor round-trip temp file (Editor capability, blocked in a service)",
	"internal/cmd/edit_workflows.go":       "editor round-trip temp file (Editor capability, blocked in a service)",

	// Test-only helper: golden files are repository state, read and written by
	// the test suite, never by a command.
	"internal/cmd/testutil/golden.go": "golden-file helper for tests — repository state, not reachable from a command",

	// Spill machinery writes results to, and lists them from, a host directory
	// dtctl chooses. It requires the HostDiskSpill capability, which embedded
	// callers do not grant: a spilled file would outlive the request on the
	// server's disk and the path returned would be unreadable by the caller.
	"internal/output/spill.go":      "writes/prunes dtctl's own spill directory (HostDiskSpill capability, never granted embedded)",
	"internal/output/spill_list.go": "enumerates dtctl's own spill directory (HostDiskSpill capability, never granted embedded)",
	"internal/inspect/reader.go":    "streams a spilled result file from the host disk; `inspect` is blocked in a service and nothing spills there",

	// The usage ledger is a counter file dtctl keeps in its own XDG state
	// directory for a context that opted in. Recording needs the
	// HostUsageLedger capability (never granted embedded) and `usage` itself
	// is blocked in a service.
	"internal/usage/usage.go":        "reads/writes dtctl's own usage ledger (HostUsageLedger capability; `usage` is blocked in a service)",
	"internal/usage/lock_unix.go":    "locks dtctl's own usage ledger (HostUsageLedger capability; `usage` is blocked in a service)",
	"internal/usage/lock_windows.go": "locks dtctl's own usage ledger (HostUsageLedger capability; `usage` is blocked in a service)",

	// The audit log is an append-only file dtctl keeps in its own XDG state
	// directory (or a path the trusted config names). Writing needs the
	// HostDiskAudit capability, never granted embedded.
	"internal/audit/audit.go": "appends dtctl's own audit log (HostDiskAudit capability, never granted embedded)",

	// Plugin discovery stats candidate executables on PATH; skills installation
	// writes files into locally installed AI assistants' directories. Both are
	// host state, gated by the PluginDispatch capability and the `skills` block.
	"internal/plugin/plugin.go":    "stats plugin executables on the host PATH (PluginDispatch capability, never granted embedded)",
	"internal/skills/installer.go": "installs skill files for locally installed assistants — host state, and `skills` is blocked in a service",

	// The seam itself: osFS is what "the host filesystem" means.
	"internal/vfs/vfs.go": "the vfs seam's own host-filesystem implementation",
}

// hostFileAccessCalls are the direct host-filesystem entry points that bypass
// the vfs seam. os.Stdin/os.Stdout/os.Stderr are deliberately absent: the
// stream seam swaps those variables per invocation (see stdio.go), so using
// them is correct. Opening "/dev/stdin" as a *path* is not — that reaches the
// process's real fd 0, past the redirection, and does not exist on Windows.
var hostFileAccessCalls = []string{
	"os.ReadFile(",
	"os.WriteFile(",
	"os.Open(",
	"os.OpenFile(",
	"os.Create(",
	"os.ReadDir(",
	`"/dev/stdin"`,
}

// TestUserFilePathsGoThroughVFS is the E6 guard: user-supplied file paths must
// resolve through internal/vfs, never through os directly. A service request's
// files exist only in the request — a direct os.ReadFile in a command (or in
// the package it delegates to) silently reads the *server's* disk instead,
// which is both a broken feature and a path traversal into host state.
//
// Adding a file to hostFileAccessAllowlist is a deliberate act: it asserts the
// path is dtctl's own scratch/host state, not something the user named, and
// names what keeps an embedded invocation from reaching it.
func TestUserFilePathsGoThroughVFS(t *testing.T) {
	scanned := 0
	for _, root := range hostFileAccessRoots {
		// WalkDir joins child paths with the OS separator, so compare against
		// the cleaned root: on Windows "../.." becomes `..\..`.
		cleanRoot := filepath.Clean(root)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// "../.." is the repository root: scan main.go and descend into
				// internal/ and pkg/, but not into the other trees, which are
				// excluded by design.
				if filepath.Dir(path) == cleanRoot && !isGuardedTree(filepath.Base(path)) {
					return filepath.SkipDir
				}
				if skipDir(filepath.Base(path)) {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			scanned++

			src, readErr := os.ReadFile(filepath.Clean(path))
			require.NoError(t, readErr)
			text := string(src)

			rel := repoRelative(path)
			for _, call := range hostFileAccessCalls {
				if !strings.Contains(text, call) {
					continue
				}
				reason, allowed := hostFileAccessAllowlist[rel]
				require.True(t, allowed,
					"%s calls %s directly — user-supplied paths must go through internal/vfs "+
						"(vfs.ReadFile / vfs.WriteFile / vfs.ReadFileOrStdin) so embedded "+
						"invocations resolve them against the request's virtual files. If this "+
						"path is dtctl's own scratch or host state, add %s to "+
						"hostFileAccessAllowlist with the reason it cannot be reached from an "+
						"embedded invocation.", rel, call, rel)
				require.NotEmpty(t, reason)
			}
			return nil
		})
		require.NoError(t, err)
	}
	// A scan that silently walks nothing would pass forever.
	require.Greater(t, scanned, 100, "guard scanned suspiciously few files")
}

// skipDir excludes trees that hold no invocation code: generated protobuf
// bindings, test fixtures, and vendored or hidden directories. "." and "..",
// the names of a walk root, are not hidden.
func skipDir(name string) bool {
	switch name {
	case "proto", "testdata", "vendor", "node_modules":
		return true
	case ".", "..":
		return false
	}
	return strings.HasPrefix(name, ".")
}

// guardRoots are the trees the static guards of this package scan, as walk
// roots relative to this directory: this package, the other packages under
// internal/, and internal/. A walk from ".." reaches this package again; skip it
// there with isThisPackage.
var guardRoots = []string{".", "..", "../../pkg"}

// otherPackageRoots are guardRoots without this package.
var otherPackageRoots = guardRoots[1:]

// isThisPackage reports whether path, a directory reached from a guard root,
// is this package seen from its parent.
func isThisPackage(path string) bool {
	return filepath.Clean(path) == filepath.Join("..", "cmd")
}

// isGuardedTree reports whether a top-level directory of the repository holds
// code the guards scan.
func isGuardedTree(name string) bool {
	return name == "internal" || name == "pkg"
}

// repoRelative turns a walk path (relative to internal/cmd/) into a
// slash-separated path from the repository root, so allowlist keys read the way
// a contributor would write them.
func repoRelative(path string) string {
	return filepath.ToSlash(filepath.Join("internal", "cmd", path))
}
