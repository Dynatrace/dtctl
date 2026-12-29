//go:build !unix && !windows

package output

// setupResizeSignal is a no-op where SIGWINCH does not exist.
func (p *LivePrinter) setupResizeSignal() {
	// js, wasip1, and plan9 deliver no terminal-resize signal, so there is nothing to watch.
}

// stopResizeSignal is a no-op where resize handling was not set up.
func (p *LivePrinter) stopResizeSignal() {
	// No-op on platforms without SIGWINCH.
}
