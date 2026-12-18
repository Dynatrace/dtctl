package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrg/xdg"

	"github.com/Dynatrace/dtctl/internal/aidetect"
	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/config"
)

// TestMain keeps the cmd test binary away from the real OS keyring.
//
// Many tests here build a Config and call SetToken with placeholder references
// such as "test-token" or "my-token". Config.SetToken writes through to the OS
// keyring whenever one is reachable, so without this guard a plain
// `go test ./...` stores dummy credentials in the developer's macOS Keychain,
// Secret Service, or Windows Credential Manager — and on macOS can block the
// run behind a GUI keychain prompt.
//
// Individual tests may still opt back in with t.Setenv, which restores this
// default when they finish.
//
// It also replaces the interactive browser login. Tests that drive `auth login`
// past the keyring gate would otherwise open the developer's browser against
// the real SSO with a placeholder environment, and wait for the redirect.
//
// It also unsets every agent-detection variable. The root pre-run stores an
// auto-detected agent mode in the shared root flags, where it outlives the test
// that triggered it, so a developer running the suite from inside an AI agent
// session (AI_AGENT, CLAUDECODE, ...) would see later tests print the JSON
// envelope instead of what they assert. A test that needs detection sets its own
// variable with t.Setenv.
//
// It unsets every DTCTL_* variable too. Settings such as DTCTL_OUTPUT,
// DTCTL_PLAIN, DTCTL_CONTEXT or DTCTL_TOKEN reach the commands under test through
// the environment, so a developer who exports one would see failures that CI does
// not show. A test that needs one sets it with t.Setenv.
//
// After the scrub it pins DTCTL_CONFIG to a minimal file of the binary's own.
// Clearing the variable alone would let Load walk from the working directory
// (or fall back to the global config) and pick up a developer's .dtctl.yaml —
// including a context-bound query profile that masks commands such as logs.
// Tests that exercise discovery clear the pin with t.Setenv(config.EnvConfig, "").
//
// It also points XDG_CONFIG_HOME at a directory of the binary's own. Clearing
// the pin marks a discovered local config with markLocal, which loads the
// global config for host bindings — and that global file may hold inline
// credentials. Isolating the config home (and reloading xdg) keeps those
// host credentials out of the suite, matching issue #826.
//
// And it gives the binary a data directory of its own. With the keyring off,
// tokens go to a file store under XDG_DATA_HOME, and the xdg package reads
// that variable once: a test that sets it with t.Setenv alone keeps using the
// path xdg read before. That path must not be the developer's, where a login
// or logout under test would write and delete real token files. A test that
// needs a directory to itself uses setXDGHome.
// isDTCTLVar matches case-insensitively: Windows environment names are
// case-insensitive, so an inherited dtctl_output is still read by DTCTL_OUTPUT.
func isDTCTLVar(name string) bool {
	return len(name) >= len("DTCTL_") && strings.EqualFold(name[:len("DTCTL_")], "DTCTL_")
}

// envWithout returns a copy of environ without entries whose key matches name
// case-insensitively (Windows environment names are case-insensitive).
func envWithout(environ []string, name string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func TestMain(m *testing.M) {
	// Run as the editor an edit test launched (see fakeEditor), before the
	// setup below, which is the test run's and not the editor's.
	if os.Getenv(fakeEditorEnv) != "" {
		os.Exit(runFakeEditor(os.Args[len(os.Args)-1]))
	}
	// Commands driven at unroutable or untrusted hosts would otherwise sit in
	// the HTTP client's 1s→10s retry backoff.
	client.ShortenRetryBackoffForTesting()
	for _, name := range aidetect.EnvVars() {
		if err := os.Unsetenv(name); err != nil {
			panic(err)
		}
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); isDTCTLVar(name) {
			if err := os.Unsetenv(name); err != nil {
				panic(err)
			}
		}
	}
	if err := os.Setenv(config.EnvDisableKeyring, "1"); err != nil {
		panic(err)
	}
	dataHome, err := os.MkdirTemp("", "dtctl-cmd-test-data-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_DATA_HOME", dataHome); err != nil {
		panic(err)
	}
	configHome, err := os.MkdirTemp("", "dtctl-cmd-test-config-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("XDG_CONFIG_HOME", configHome); err != nil {
		panic(err)
	}
	configPath := filepath.Join(configHome, "config.yaml")
	if err := os.WriteFile(configPath, []byte("contexts: []\n"), 0o600); err != nil {
		panic(err)
	}
	if err := os.Setenv(config.EnvConfig, configPath); err != nil {
		panic(err)
	}
	xdg.Reload()
	authBrowserFlowFunc = func(context.Context, *auth.OAuthFlow) (*auth.TokenSet, error) {
		return nil, errors.New("browser login is disabled in tests")
	}
	code := m.Run()
	if code == 0 {
		code = checkAgentModeNotLeaked()
	}
	// os.Exit runs no deferred call.
	_ = os.RemoveAll(dataHome)
	_ = os.RemoveAll(configHome)
	os.Exit(code)
}

// checkAgentModeNotLeaked fails the run when a test left agent or plain mode on
// in the shared root flags. Agent mode turns table output into the JSON
// envelope and implies plain mode, which drops colour and prompts, so a leak
// makes later tests fail only in a full run, depending on test order (#867). A
// test that sets either must restore it with t.Cleanup or defer.
func checkAgentModeNotLeaked() int {
	code := 0
	for name, leaked := range map[string]bool{"agentMode": gFlags.agentMode, "plainMode": gFlags.plainMode} {
		if leaked {
			fmt.Fprintf(os.Stderr, "FAIL: a test left gFlags.%s set; restore it with t.Cleanup or defer (#867)\n", name)
			code = 1
		}
	}
	return code
}

// TestDataDirectoryIsNotTheDevelopersOwn: the data directory holds the file
// token store, so the test binary must have one of its own, also for a test
// that sets XDG_DATA_HOME and does not make the xdg package read it again.
func TestDataDirectoryIsNotTheDevelopersOwn(t *testing.T) {
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		t.Fatal("XDG_DATA_HOME is not set: TestMain must point it at a directory of the test binary")
	}
	// The variable alone proves nothing: it has to be TestMain's directory,
	// not one the developer's shell exported.
	if !strings.HasPrefix(filepath.Base(dataHome), "dtctl-cmd-test-data-") {
		t.Fatalf("XDG_DATA_HOME is %s, not a directory TestMain created", dataHome)
	}
	// An earlier test may have left xdg on a directory of its own.
	xdg.Reload()
	inside := func() bool { return strings.HasPrefix(config.DataDir(), dataHome+string(filepath.Separator)) }
	if !inside() {
		t.Fatalf("the data directory is %s, outside %s", config.DataDir(), dataHome)
	}

	t.Run("a test that sets the variable and nothing else", func(t *testing.T) {
		t.Setenv("XDG_DATA_HOME", t.TempDir())
		// xdg still holds the path it read before, which is the binary's.
		if !inside() {
			t.Fatalf("the data directory is %s, outside %s", config.DataDir(), dataHome)
		}
	})
}

// configDirChildMarker tells TestConfigDirectoryIsNotTheDevelopersOwn it is
// the re-executed child. It must not start with DTCTL_, or TestMain would
// unset it before the test reads it.
const configDirChildMarker = "CMD_TEST_CONFIG_DIR_CHILD"

// TestConfigDirectoryIsNotTheDevelopersOwn: markLocal loads the global config
// for host bindings, so the test binary must own XDG_CONFIG_HOME — otherwise a
// discovery test that clears the DTCTL_CONFIG pin would read the developer's
// inline credentials (issue #826). The assertion runs in a child started with
// a decoy host config home and does not call xdg.Reload first, so a missing
// Reload in TestMain fails instead of being masked.
func TestConfigDirectoryIsNotTheDevelopersOwn(t *testing.T) {
	if os.Getenv(configDirChildMarker) != "" {
		configHome := os.Getenv("XDG_CONFIG_HOME")
		if configHome == "" {
			t.Fatal("XDG_CONFIG_HOME is not set: TestMain must point it at a directory of the test binary")
		}
		if !strings.HasPrefix(filepath.Base(configHome), "dtctl-cmd-test-config-") {
			t.Fatalf("XDG_CONFIG_HOME is %s, not a directory TestMain created", configHome)
		}
		// Do not call xdg.Reload(): the cached path must already be TestMain's
		// directory. Reloading here would hide a missing Reload in TestMain and
		// let the decoy host home remain the only failing signal in the env var.
		if !strings.HasPrefix(config.ConfigDir(), configHome+string(filepath.Separator)) {
			t.Fatalf("the config directory is %s, outside %s (TestMain must Reload after isolating XDG_CONFIG_HOME)", config.ConfigDir(), configHome)
		}
		if !strings.HasPrefix(config.DefaultConfigPath(), configHome+string(filepath.Separator)) {
			t.Fatalf("DefaultConfigPath is %s, outside %s", config.DefaultConfigPath(), configHome)
		}
		return
	}

	decoyHome := t.TempDir()
	decoyDir := filepath.Join(decoyHome, "dtctl")
	if err := os.MkdirAll(decoyDir, 0o700); err != nil {
		t.Fatalf("mkdir decoy config dir: %v", err)
	}
	decoyPath := filepath.Join(decoyDir, "config")
	if err := os.WriteFile(decoyPath, []byte("contexts: []\n"), 0o600); err != nil {
		t.Fatalf("write decoy config: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestConfigDirectoryIsNotTheDevelopersOwn$", "-test.count=1")
	// Drop any inherited XDG_CONFIG_HOME so the decoy is what xdg caches at
	// process start; TestMain must Setenv+Reload or ConfigDir stays on it.
	cmd.Env = append(envWithout(os.Environ(), "XDG_CONFIG_HOME"),
		configDirChildMarker+"=1", "XDG_CONFIG_HOME="+decoyHome)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child run failed: %v\n%s", err, out)
	}

	// Parent process: after other tests may have reloaded xdg, restore
	// TestMain's home and check that Setenv alone does not move ConfigDir.
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" || !strings.HasPrefix(filepath.Base(configHome), "dtctl-cmd-test-config-") {
		t.Fatalf("XDG_CONFIG_HOME is %s, not a directory TestMain created", configHome)
	}
	xdg.Reload()
	inside := func() bool {
		return strings.HasPrefix(config.ConfigDir(), configHome+string(filepath.Separator))
	}
	if !inside() {
		t.Fatalf("the config directory is %s, outside %s", config.ConfigDir(), configHome)
	}
	t.Run("a test that sets the variable and nothing else", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if !inside() {
			t.Fatalf("the config directory is %s, outside %s", config.ConfigDir(), configHome)
		}
	})
}

// agentEnvChildMarker tells TestAgentEnvIsClearedByTestMain it is the re-executed
// child, which runs with an agent variable set in its environment. It must not
// start with DTCTL_, or TestMain would unset it before the test reads it.
const agentEnvChildMarker = "CMD_TEST_AGENT_ENV_CHILD"

// TestAgentEnvIsClearedByTestMain: TestMain must unset every agent-detection
// variable and every inherited DTCTL_* variable, so a suite run from inside an
// AI agent session or a configured developer shell behaves like CI. CI sets none
// of them, so the guard re-executes the test binary with some set and asserts
// the child sees none — except DTCTL_DISABLE_KEYRING and the DTCTL_CONFIG pin
// TestMain installs so discovery cannot reach a host config.
func TestAgentEnvIsClearedByTestMain(t *testing.T) {
	if os.Getenv(agentEnvChildMarker) != "" {
		if info := aidetect.Detect(); info.Detected {
			t.Fatalf("agent %q is still detected: TestMain must unset every aidetect.EnvVars() variable", info.Name)
		}
		for _, kv := range os.Environ() {
			name, _, _ := strings.Cut(kv, "=")
			if !isDTCTLVar(name) || name == config.EnvDisableKeyring || name == config.EnvConfig {
				continue
			}
			t.Errorf("%s is still set: TestMain must unset every inherited DTCTL_* variable", name)
		}
		cfg := os.Getenv(config.EnvConfig)
		if cfg == "" {
			t.Fatal("DTCTL_CONFIG is not set: TestMain must pin it so discovery cannot reach a host config")
		}
		if !strings.Contains(cfg, "dtctl-cmd-test-config-") {
			t.Fatalf("DTCTL_CONFIG is %s, not a file TestMain created", cfg)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAgentEnvIsClearedByTestMain$", "-test.count=1")
	cmd.Env = append(os.Environ(), agentEnvChildMarker+"=1", "AI_AGENT=claude-code", "CLAUDECODE=1", "DTCTL_OUTPUT=json", "DTCTL_PLAIN=1", "dtctl_context=mixed-case", "DTCTL_CONFIG=/host/leaked.yaml")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child run failed: %v\n%s", err, out)
	}
}
