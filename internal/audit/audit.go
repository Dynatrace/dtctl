// Package audit appends dtctl's opt-in local audit log: one JSON line per
// mutating command invocation, so what dtctl changed can be reconstructed
// afterwards from the machine that ran it.
//
// An entry records what was invoked and how it ended, never what was sent:
// no tokens, request bodies, file contents or values of flags that may carry
// them. The file lives under the XDG state directory (mode 0600, directory
// 0700) unless the trusted config names another path.
package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Dynatrace/dtctl/internal/config"
)

// FileName is the log's file name inside the dtctl state directory.
const FileName = "audit.jsonl"

// DefaultPath returns where the log is written when the config names no path.
func DefaultPath() string {
	return filepath.Join(config.StateDir(), FileName)
}

// Entry is one line of the log.
type Entry struct {
	Time          string   `json:"time"`
	Version       string   `json:"version"`
	Context       string   `json:"context,omitempty"`
	Host          string   `json:"host,omitempty"`
	SafetyLevel   string   `json:"safetyLevel,omitempty"`
	Operations    []string `json:"operations"`
	Command       string   `json:"command"`
	Args          []string `json:"args,omitempty"`
	DryRun        bool     `json:"dryRun"`
	AgentMode     bool     `json:"agentMode"`
	DetectedAgent string   `json:"detectedAgent,omitempty"`
	Outcome       string   `json:"outcome"`
	ExitCode      int      `json:"exitCode"`
}

// Append writes e as one line at the end of the log at path, creating the file
// and its directory with owner-only permissions.
func Append(path string, e Entry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if fi, err := f.Stat(); err == nil && fi.Mode().Perm()&0o077 != 0 {
		_ = f.Chmod(0o600)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	return f.Close()
}
