package cmd

import "fmt"

// Capabilities enumerates the process-level abilities the host grants the
// command tree: spawning a subprocess (or handing the process over entirely, as
// Unix plugin dispatch does via exec), and reaching for the host's disk outside
// the vfs seam. Every such path is gated on one of these, so an embedding
// caller — the service engine, `dtctl serve`, tests — can make it structurally
// unreachable instead of relying on configuration. The CLI binary grants
// everything; embedded callers grant nothing (see
// docs/dev/SERVICE_ENGINE_DESIGN.md).
type Capabilities struct {
	// PluginDispatch allows unknown commands to exec dtctl-* binaries from
	// PATH (full process replacement on Unix).
	PluginDispatch bool
	// ShellAliases allows shell-form aliases ("!...") to run via sh -c.
	ShellAliases bool
	// ApplyHooks allows configured pre-/post-apply hook commands to run.
	ApplyHooks bool
	// Editor allows `edit` commands to spawn $EDITOR.
	Editor bool
	// BrowserOpen allows `open` to spawn the OS URL handler.
	BrowserOpen bool
	// HeadlessBrowser allows `get dashboards --screenshot` to render a
	// dashboard in a headless Chrome/Chromium and write the image. Without
	// BrowserURL it starts a locally installed browser.
	HeadlessBrowser bool
	// BrowserURL, when set, makes the screenshot attach to the browser at this
	// DevTools address (ws:// or http://host:port) instead of starting one.
	// An embedded caller can grant HeadlessBrowser only together with it
	// (engine.WithHeadlessBrowser), so a service never spawns a browser.
	BrowserURL string
	// HostDiskSpill allows large results to spill to a file on the host disk
	// (`--spill`, `--spill-to`, and the automatic spill in agent mode). The
	// spilled file and the path returned to the caller are both host state, so
	// an embedded invocation returns its rows inline instead.
	HostDiskSpill bool
	// HostUsageLedger allows a context that opted into usage tracking to tally
	// its DQL scan volume in the local usage ledger under the host's XDG state
	// directory (pkg/usage). The ledger is host state that outlives the
	// request, so an embedded invocation records nothing.
	HostUsageLedger bool
	// LongRunningStreams allows commands that can run indefinitely: --watch on
	// get subcommands and --follow on logs. The service engine leaves this
	// false so a streaming request cannot hold the execution slot forever.
	LongRunningStreams bool
}

// AllCapabilities is the CLI default: everything granted.
func AllCapabilities() Capabilities {
	return Capabilities{
		PluginDispatch:     true,
		ShellAliases:       true,
		ApplyHooks:         true,
		Editor:             true,
		BrowserOpen:        true,
		HeadlessBrowser:    true,
		HostDiskSpill:      true,
		HostUsageLedger:    true,
		LongRunningStreams: true,
	}
}

// caps holds the granted set for this process. Defaults to the full CLI set;
// embedded callers override via SetCapabilities before executing commands.
// (Folded into the per-execution Runtime by the E1 refactor.)
var caps = AllCapabilities()

// SetCapabilities replaces the granted capability set. It returns the
// previous set so tests can restore it.
func SetCapabilities(c Capabilities) Capabilities {
	prev := caps
	caps = c
	return prev
}

// CapabilityError reports a feature that is not granted in this environment.
// In agent mode it renders as a structured envelope with code
// "capability_disabled".
type CapabilityError struct {
	// Feature is the human-readable name of the blocked ability.
	Feature string
}

func (e *CapabilityError) Error() string {
	return fmt.Sprintf("%s is not available in this environment", e.Feature)
}
