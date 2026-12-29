package cmd

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/config"
)

// runCommandLine runs one dtctl invocation on a fresh command tree.
func runCommandLine(t *testing.T, argv ...string) (code int, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(append(argv, "--no-agent"), RunOptions{Stdout: &out, Stderr: &errOut})
	return code, errOut.String()
}

// writeExplicitConfig writes content to a config file named by DTCTL_CONFIG.
func writeExplicitConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(config.EnvConfig, path)
	return path
}

func readConfigFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// stubBrowserLogin makes the browser step of auth login and account login
// succeed without a browser or a network: onWait runs where the user would be
// in the browser. It also captures the OAuth configuration each login builds
// and points the user-info lookup at a local server.
func stubBrowserLogin(t *testing.T, onWait func()) *[]*auth.OAuthConfig {
	t.Helper()
	t.Setenv("DTCTL_DISABLE_KEYRING", "1")
	t.Setenv(config.EnvTokenStorage, "file")
	setXDGHome(t, "XDG_DATA_HOME", t.TempDir())
	t.Setenv(envLoginClientID, "")
	t.Setenv(envLoginClientSecret, "")
	t.Setenv(envLoginAccountURN, "")

	userInfo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"name":"Test User","email":"user@example.invalid"}`))
	}))
	t.Cleanup(userInfo.Close)

	origCheck, origNewFlow, origBrowser := authCheckKeyringFunc, authNewOAuthFlowFunc, authBrowserFlowFunc
	t.Cleanup(func() {
		authCheckKeyringFunc, authNewOAuthFlowFunc, authBrowserFlowFunc = origCheck, origNewFlow, origBrowser
	})
	authCheckKeyringFunc = func() error {
		return fmt.Errorf("keyring disabled via %s environment variable", config.EnvDisableKeyring)
	}
	var built []*auth.OAuthConfig
	authNewOAuthFlowFunc = func(c *auth.OAuthConfig) (*auth.OAuthFlow, error) {
		c.UserInfoURL = userInfo.URL
		built = append(built, c)
		return origNewFlow(c)
	}
	authBrowserFlowFunc = func(context.Context, *auth.OAuthFlow) (*auth.TokenSet, error) {
		if onWait != nil {
			onWait()
		}
		return &auth.TokenSet{AccessToken: "test-access-token", TokenType: "Bearer", ExpiresIn: 300, ExpiresAt: time.Now().Add(5 * time.Minute)}, nil
	}
	return &built
}

// TestConfigWritersKeepAFileTheyCannotLoad (#820): a command that modifies the
// config starts a new one only when there is no file. A file it cannot load
// stays as it is, and the command fails with the load error.
func TestConfigWritersKeepAFileTheyCannotLoad(t *testing.T) {
	const twoContexts = "contexts:\n  - name: one\n    context:\n      environment: https://one.example.invalid\n  - name: two\n    context:\n      environment: https://two.example.invalid\n"
	files := []struct {
		name, content, wantErr string
	}{
		{"newer schema version", "apiVersion: v2\nkind: Config\n" + twoContexts, "schema version"},
		{"YAML syntax error", "apiVersion: v1\nkind: Config\n" + twoContexts + "  - name: [three\n", "failed to parse config file"},
	}
	commands := [][]string{
		{"config", "set-context", "three", "--environment", "https://three.example.invalid"},
		{"ctx", "set", "three", "--environment", "https://three.example.invalid"},
		{"config", "set-credentials", "three", "--token", "${DTCTL_TEST_TOKEN}"},
		{"config", "set", "preferences.editor", "vi"},
		{"auth", "login", "--context", "three", "--environment", "https://abc12345.apps.dynatrace.com"},
	}
	for _, f := range files {
		for _, argv := range commands {
			t.Run(f.name+"/"+strings.Join(argv[:2], " "), func(t *testing.T) {
				stubBrowserLogin(t, nil)
				path := writeExplicitConfig(t, f.content)

				code, stderr := runCommandLine(t, argv...)
				if code == 0 {
					t.Fatalf("succeeded on a config it cannot load:\n%s", stderr)
				}
				if !strings.Contains(stderr, f.wantErr) {
					t.Errorf("stderr lacks the load error %q:\n%s", f.wantErr, stderr)
				}
				if got := readConfigFile(t, path); got != f.content {
					t.Errorf("the config file was rewritten:\n%s", got)
				}
			})
		}
	}
}

// TestConfigWritersStartAConfigWhenThereIsNone: the other side of #820, a
// missing file is still created.
func TestConfigWritersStartAConfigWhenThereIsNone(t *testing.T) {
	path := writeExplicitConfig(t, "")
	code, stderr := runCommandLine(t, "config", "set-context", "one", "--environment", "https://one.example.invalid")
	if code != 0 {
		t.Fatalf("set-context: exit %d\n%s", code, stderr)
	}
	cfg, err := config.LoadFrom(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, err := cfg.GetContext("one"); err != nil {
		t.Errorf("context not written: %v", err)
	}
}

// TestAuthLogin_KeepsChangesMadeDuringTheBrowserWait (#822): the login writes
// its context into the file as it is after the browser flow, not the copy it
// read before.
func TestAuthLogin_KeepsChangesMadeDuringTheBrowserWait(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	path := writeExplicitConfig(t, loginConfigYAML("a",
		loginTestContext{"a", envURL, "a-oauth", config.SafetyLevelReadOnly}))
	stubBrowserLogin(t, func() {
		cfg, err := config.LoadFromWithoutExpansion(path)
		if err != nil {
			t.Errorf("load during wait: %v", err)
			return
		}
		cfg.SetContext("added", "https://added.example.invalid", "added-token")
		cfg.Preferences.Editor = "changed-during-wait"
		if err := cfg.SaveTo(path); err != nil {
			t.Errorf("save during wait: %v", err)
		}
	})

	code, stderr := runCommandLine(t, "auth", "login", "--context", "a", "--environment", envURL)
	if code != 0 {
		t.Fatalf("auth login: exit %d\n%s", code, stderr)
	}
	cfg, err := config.LoadFrom(path)
	if err != nil {
		t.Fatalf("load after login: %v", err)
	}
	if _, err := cfg.GetContext("added"); err != nil {
		t.Errorf("the context added during the wait is gone:\n%s", readConfigFile(t, path))
	}
	if cfg.Preferences.Editor != "changed-during-wait" {
		t.Errorf("a setting changed during the wait was set back to %q", cfg.Preferences.Editor)
	}
	nc, err := cfg.GetContext("a")
	if err != nil {
		t.Fatalf("the login's context is missing: %v", err)
	}
	if cfg.CurrentContext != "a" || nc.Context.TokenRef != "a-oauth" || nc.Context.SafetyLevel != config.SafetyLevelReadOnly {
		t.Errorf("login context not recorded: current %q, context %+v", cfg.CurrentContext, nc.Context)
	}
}

// TestAuthLogin_WritesBackTheFileItStartedFrom (#822): a project .dtctl.yaml
// removed during the wait must not send the login's write to the global
// config, nor be created again holding only the login's context.
func TestAuthLogin_WritesBackTheFileItStartedFrom(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadWriteAll})
	localPath := setupLoginProject(t, global,
		loginConfigYAML("project", loginTestContext{"project", envURL, "prod-oauth", config.SafetyLevelReadOnly}))
	globalPath := config.DefaultConfigPath()
	stubBrowserLogin(t, func() {
		if err := os.Remove(localPath); err != nil {
			t.Errorf("remove project config: %v", err)
		}
	})

	code, stderr := runCommandLine(t, "auth", "login", "--context", "project")
	if code == 0 {
		t.Fatalf("auth login succeeded although its config file was removed:\n%s", stderr)
	}
	if !strings.Contains(stderr, "was removed while the command ran") {
		t.Errorf("stderr does not say the file was removed:\n%s", stderr)
	}
	if !strings.Contains(stderr, "--token-ref prod-oauth") {
		t.Errorf("stderr does not say how to use the stored tokens:\n%s", stderr)
	}
	if got := readConfigFile(t, globalPath); got != global {
		t.Errorf("the global config was rewritten:\n%s", got)
	}
	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Errorf("the removed project config was created again (stat err %v):\n%s", err, readConfigFile(t, localPath))
	}
}

// TestAuthLogin_SaysItWroteTheProjectConfig (#824): like ctx set and config
// set-credentials, a login that adds or changes a context in an
// auto-discovered .dtctl.yaml says so, with both grants. A login that only
// refreshes the token of a context the file already holds as it is does not:
// that is the everyday re-login in a project. The same file named with
// DTCTL_CONFIG is the one the user asked for, and gets no notice either.
func TestAuthLogin_SaysItWroteTheProjectConfig(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	const otherURL = "https://xyz67890.apps.dynatrace.com"
	cases := []struct {
		name       string
		args       []string
		explicit   bool
		wantNotice string // context named in the notice; "" for none
	}{
		{"new context", []string{"--context", "fresh", "--environment", envURL, "--token-name", "prod-oauth"}, false, "fresh"},
		{"changed environment", []string{"--context", "project", "--environment", otherURL}, false, "project"},
		{"refresh", []string{"--context", "project"}, false, ""},
		{"DTCTL_CONFIG", []string{"--context", "fresh", "--environment", envURL, "--token-name", "prod-oauth"}, true, ""},
	}
	for _, grant := range []string{"browser", "client credentials"} {
		for _, tc := range cases {
			t.Run(grant+"/"+tc.name, func(t *testing.T) {
				// prod-oauth is bound on both hosts, so the changed environment
				// is one the token may be used on (#821).
				global := loginConfigYAML("prod",
					loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly},
					loginTestContext{"prod-other", otherURL, "prod-oauth", config.SafetyLevelReadOnly})
				localPath := setupLoginProject(t, global,
					loginConfigYAML("project", loginTestContext{"project", envURL, "prod-oauth", config.SafetyLevelReadOnly}))
				stubBrowserLogin(t, nil)
				if grant == "client credentials" {
					t.Setenv(envLoginClientID, "dt0s02.EXAMPLE")
					t.Setenv(envLoginClientSecret, "dt0s02.EXAMPLE.SECRET")
					origGrant := authClientCredentialsFunc
					t.Cleanup(func() { authClientCredentialsFunc = origGrant })
					authClientCredentialsFunc = func(context.Context, *auth.OAuthFlow, string, string, string, []string) (*auth.TokenSet, error) {
						return &auth.TokenSet{AccessToken: "test-access-token", TokenType: "Bearer", ExpiresIn: 300, ExpiresAt: time.Now().Add(5 * time.Minute)}, nil
					}
				}
				if tc.explicit {
					t.Setenv(config.EnvConfig, localPath)
				}

				code, stderr := runCommandLine(t, append([]string{"auth", "login"}, tc.args...)...)
				if code != 0 {
					t.Fatalf("auth login: exit %d\n%s", code, stderr)
				}
				if got := readConfigFile(t, config.DefaultConfigPath()); got != global {
					t.Fatalf("the login wrote the global config:\n%s", got)
				}
				const noticeTail = "written to the local config"
				if tc.wantNotice == "" {
					if strings.Contains(stderr, noticeTail) {
						t.Errorf("unexpected local-write notice:\n%s", stderr)
					}
					return
				}
				if want := fmt.Sprintf("Context %q %s %s", tc.wantNotice, noticeTail, localPath); !strings.Contains(stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr)
				}
				// auth login has no --global; the way to the global config is --config.
				if want := "Log in with --config " + shellWord(config.DefaultConfigPath()) + " to write there."; !strings.Contains(stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, stderr)
				}
				if strings.Contains(stderr, "Re-run with --global") {
					t.Errorf("stderr suggests --global, which auth login does not have:\n%s", stderr)
				}
			})
		}
	}
}

// TestAuthLogin_ProjectTokenTheGlobalConfigDoesNotBind (#821): in a project
// directory dtctl uses a token only on a host a context of the global config
// binds it to (Config.GetToken). A login whose token is not bound to its host
// there would store a token no command can use, so it stops before it
// requests one, says which token-ref, host and binding are involved, and
// suggests no command. Each refusal is checked against GetToken itself: the
// same login through the trusted DTCTL_CONFIG path stores the token, and
// GetToken from the project directory then refuses it for the same hosts. The
// client credentials grant runs for real against a local token endpoint.
func TestAuthLogin_ProjectTokenTheGlobalConfigDoesNotBind(t *testing.T) {
	const (
		envURL   = "https://abc12345.apps.dynatrace.com"
		otherURL = "https://xyz67890.apps.dynatrace.com"
	)
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly})
	cases := []struct {
		name     string
		global   string // replaces global when set; "none" removes the file
		project  loginTestContext
		args     []string
		explicit bool   // name the project file with DTCTL_CONFIG
		token    string // the token-ref the login writes
		refusal  string // the refusal, %s the project file; "" when the login succeeds
		getToken string // part of GetToken's refusal of the same token; "" skips that check
		warning  string // part of a URL warning the login still prints
		fix      string // part of the refusal's first suggestion
		env      map[string]string
		notShown string // a value the refusal must not repeat
	}{
		{name: "bound token", project: loginTestContext{"project", envURL, "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth"},
		{name: "bound token, environment without a scheme",
			project: loginTestContext{"project", envURL, "prod-oauth", ""},
			args:    []string{"--context", "project", "--environment", "abc12345.apps.dynatrace.com"}, token: "prod-oauth",
			warning: "Did you mean: https://abc12345.apps.dynatrace.com"},
		{name: "DTCTL_CONFIG", project: loginTestContext{"project", envURL, "mine-oauth", ""},
			args: []string{"--context", "project"}, explicit: true, token: "mine-oauth"},
		// A trusted file is not checked: an environment without a host goes on
		// as on main (#921 review).
		{name: "DTCTL_CONFIG, environment without a host", project: loginTestContext{"project", "https://", "mine-oauth", ""},
			args: []string{"--context", "project"}, explicit: true, token: "mine-oauth"},
		// The usual project setup: the variable is set when the login runs.
		{name: "${VAR} set to the bound environment", project: loginTestContext{"project", "${DTCTL_TEST_ENV}", "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			env: map[string]string{"DTCTL_TEST_ENV": envURL}},
		{name: "unbound token", project: loginTestContext{"project", envURL, "mine-oauth", ""},
			args: []string{"--context", "project"}, token: "mine-oauth",
			refusal:  `context "project" of the project config %s uses token-ref "mine-oauth" on abc12345.apps.dynatrace.com, and the global config binds that token-ref to no host`,
			getToken: `uses token-ref "mine-oauth" which is not bound to any environment in the global config`},
		{name: "unbound token, environment without a scheme", project: loginTestContext{"project", envURL, "mine-oauth", ""},
			args: []string{"--context", "project", "--environment", "abc12345.apps.dynatrace.com"}, token: "mine-oauth",
			refusal:  `context "project" of the project config %s uses token-ref "mine-oauth" on abc12345.apps.dynatrace.com, and the global config binds that token-ref to no host`,
			getToken: `uses token-ref "mine-oauth" which is not bound to any environment in the global config`},
		{name: "new context", project: loginTestContext{"project", envURL, "prod-oauth", ""},
			args: []string{"--context", "fresh", "--environment", envURL}, token: "fresh-oauth",
			refusal:  `context "fresh" of the project config %s uses token-ref "fresh-oauth" on abc12345.apps.dynatrace.com, and the global config binds that token-ref to no host`,
			getToken: `uses token-ref "fresh-oauth" which is not bound to any environment in the global config`},
		{name: "token bound to another host", project: loginTestContext{"project", otherURL, "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			refusal:  `context "project" of the project config %s uses token-ref "prod-oauth" on xyz67890.apps.dynatrace.com, and the global config binds that token-ref only to abc12345.apps.dynatrace.com`,
			getToken: `redirects token "prod-oauth" from trusted host(s) abc12345.apps.dynatrace.com to "xyz67890.apps.dynatrace.com"`},
		{name: "a global environment without a host binds nothing",
			global:  loginConfigYAML("prod", loginTestContext{"prod", "not-a-url", "mine-oauth", ""}),
			project: loginTestContext{"project", envURL, "mine-oauth", ""},
			args:    []string{"--context", "project"}, token: "mine-oauth",
			refusal:  `context "project" of the project config %s uses token-ref "mine-oauth" on abc12345.apps.dynatrace.com, and the global config binds that token-ref to no host`,
			getToken: `uses token-ref "mine-oauth" which is not bound to any environment in the global config`},
		{name: "no global config", global: "none",
			project: loginTestContext{"project", envURL, "mine-oauth", ""},
			args:    []string{"--context", "project"}, token: "mine-oauth",
			refusal:  `context "project" of the project config %s uses token-ref "mine-oauth" on abc12345.apps.dynatrace.com, and the global config binds that token-ref to no host`,
			getToken: `uses token-ref "mine-oauth" which is not bound to any environment in the global config`},
		// An environment without a host (#921 review): on main the login wrote
		// "https://${VAR}" over the reference and stored the token, replacing
		// prod's for a shared token-ref.
		{name: "environment without a host, unset ${VAR}", project: loginTestContext{"project", "${DTCTL_TEST_UNSET_ENV}", "mine-oauth", ""},
			args: []string{"--context", "project"}, token: "mine-oauth",
			refusal: `context "project" of the project config %s has the environment "${DTCTL_TEST_UNSET_ENV}", which names no host`,
			fix:     "Set DTCTL_TEST_UNSET_ENV to the environment URL (e.g. https://abc12345.apps.dynatrace.com), then run this login again"},
		{name: "environment without a host, unset ${VAR}, token shared with prod", project: loginTestContext{"project", "${DTCTL_TEST_UNSET_ENV}", "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			refusal: `context "project" of the project config %s has the environment "${DTCTL_TEST_UNSET_ENV}", which names no host`,
			fix:     "Set DTCTL_TEST_UNSET_ENV to the environment URL"},
		{name: "environment without a host, ${VAR} set without a scheme", project: loginTestContext{"project", "${DTCTL_TEST_ENV}", "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			env:      map[string]string{"DTCTL_TEST_ENV": "xyz67890.apps.dynatrace.com"},
			refusal:  `context "project" of the project config %s has the environment "${DTCTL_TEST_ENV}", which names no host`,
			fix:      "DTCTL_TEST_ENV is set to a value dtctl does not accept here: set it to the bare https:// URL of a Dynatrace environment",
			notShown: "xyz67890"},
		{name: "environment without a host, ${VAR} set to http://", project: loginTestContext{"project", "${DTCTL_TEST_ENV}", "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			env:      map[string]string{"DTCTL_TEST_ENV": "http://xyz67890.apps.dynatrace.com"},
			refusal:  `context "project" of the project config %s has the environment "${DTCTL_TEST_ENV}", which names no host`,
			fix:      "DTCTL_TEST_ENV is set to a value dtctl does not accept here",
			notShown: "xyz67890"},
		{name: "environment without a host, ${VAR} inside the URL", project: loginTestContext{"project", "https://${DTCTL_TEST_ENV}.apps.dynatrace.com", "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			env:     map[string]string{"DTCTL_TEST_ENV": "abc12345"},
			refusal: `context "project" of the project config %s has the environment "https://${DTCTL_TEST_ENV}.apps.dynatrace.com", which names no host`,
			fix:     "A variable reference is resolved only when it is the whole value (environment: ${DT_ENVIRONMENT_URL})"},
		// Only a whole ${VAR} is resolved (sdk/session isWholeValueEnvRef):
		// text after the brace, or a name ending in a character a name cannot
		// hold, is not a reference to set.
		{name: "environment without a host, text after ${VAR}", project: loginTestContext{"project", "${DTCTL_TEST_ENV}.apps.dynatrace.com", "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			refusal:  `context "project" of the project config %s has the environment "${DTCTL_TEST_ENV}.apps.dynatrace.com", which names no host`,
			fix:      "A variable reference is resolved only when it is the whole value",
			notShown: "Set DTCTL_TEST_ENV"},
		{name: "environment without a host, ${VAR} whose name ends in a dot", project: loginTestContext{"project", "${DTCTL_TEST_ENV.}", "prod-oauth", ""},
			args: []string{"--context", "project"}, token: "prod-oauth",
			refusal:  `context "project" of the project config %s has the environment "${DTCTL_TEST_ENV.}", which names no host`,
			fix:      "A variable reference is resolved only when it is the whole value",
			notShown: "Set DTCTL_TEST_ENV"},
		// A value given with --environment is used as written: nothing resolves
		// a reference in it, so there is no variable to set.
		{name: "environment without a host, --environment '${VAR}'", project: loginTestContext{"project", envURL, "mine-oauth", ""},
			args: []string{"--context", "project", "--environment", "${DTCTL_TEST_ENV}"}, token: "mine-oauth",
			refusal:  `the --environment value "${DTCTL_TEST_ENV}" names no host, so dtctl cannot tell which host the token of context "project" in the project config %s is for`,
			fix:      "Pass --environment the URL of the environment, with its host (e.g. https://abc12345.apps.dynatrace.com), then run this login again",
			notShown: "Set DTCTL_TEST_ENV"},
		{name: "environment without a host, --environment https://", project: loginTestContext{"project", envURL, "mine-oauth", ""},
			args: []string{"--context", "project", "--environment", "https://"}, token: "mine-oauth",
			refusal: `the --environment value "https://" names no host, so dtctl cannot tell which host the token of context "project" in the project config %s is for`,
			fix:     "Pass --environment the URL of the environment, with its host (e.g. https://abc12345.apps.dynatrace.com), then run this login again"},
		// The flag decides the wording and the advice even when the file's
		// value is an unresolved reference.
		{name: "environment without a host, --environment https:// over an unset ${VAR}", project: loginTestContext{"project", "${DTCTL_TEST_UNSET_ENV}", "mine-oauth", ""},
			args: []string{"--context", "project", "--environment", "https://"}, token: "mine-oauth",
			refusal:  `the --environment value "https://" names no host`,
			fix:      "Pass --environment the URL of the environment, with its host (e.g. https://abc12345.apps.dynatrace.com), then run this login again",
			notShown: "resolved only when it is the whole value"},
		// A file value without a reference gets no advice about variables.
		{name: "environment without a host, file value https://", project: loginTestContext{"project", "https://", "mine-oauth", ""},
			args: []string{"--context", "project"}, token: "mine-oauth",
			refusal:  `context "project" of the project config %s has the environment "https://", which names no host`,
			fix:      "Give the context an environment URL with a host, then run this login again",
			notShown: "resolved only when it is the whole value"},
		{name: "environment without a host, --environment with spaces, token shared with prod", project: loginTestContext{"project", envURL, "prod-oauth", ""},
			args: []string{"--context", "project", "--environment", "not a url"}, token: "prod-oauth",
			refusal: `the --environment value "not a url" names no host`,
			fix:     "Pass --environment the URL of the environment, with its host"},
		{name: "a global config that does not load", global: "contexts: [\n",
			project: loginTestContext{"project", envURL, "prod-oauth", ""},
			args:    []string{"--context", "project"}, token: "prod-oauth",
			refusal:  `does not load (failed to parse config file`,
			getToken: `uses token-ref "prod-oauth" which is not bound to any environment in the global config`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			globalConfig := global
			if tc.global != "" {
				globalConfig = tc.global
			}
			localPath := setupLoginProject(t, globalConfig, loginConfigYAML(tc.project.name, tc.project))
			globalPath := config.DefaultConfigPath()
			if tc.global == "none" {
				if err := os.Remove(globalPath); err != nil {
					t.Fatal(err)
				}
			}
			if tc.explicit {
				t.Setenv(config.EnvConfig, localPath)
			}
			t.Setenv("DTCTL_TEST_UNSET_ENV", "")
			t.Setenv("DTCTL_TEST_ENV", "")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			t.Setenv(config.EnvTokenStorage, "file")
			setXDGHome(t, "XDG_DATA_HOME", t.TempDir())
			t.Setenv(envLoginClientID, "dt0s02.EXAMPLE")
			t.Setenv(envLoginClientSecret, "dt0s02.EXAMPLE.SECRET")
			t.Setenv(envLoginAccountURN, "")

			// Each token the endpoint grants is told apart by its number.
			var requests atomic.Int32
			tokenEndpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				n := requests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","token_type":"Bearer","expires_in":300}`, n)
			}))
			t.Cleanup(tokenEndpoint.Close)
			origNewFlow := authNewOAuthFlowFunc
			t.Cleanup(func() { authNewOAuthFlowFunc = origNewFlow })
			authNewOAuthFlowFunc = func(c *auth.OAuthConfig) (*auth.OAuthFlow, error) {
				c.TokenURL = tokenEndpoint.URL
				return origNewFlow(c)
			}

			// What every command does: load the config, then read the token
			// of its current context, which must be the one that uses it.
			getToken := func() (string, error) {
				t.Helper()
				cfg, err := config.Load()
				if err != nil {
					t.Fatalf("load config: %v", err)
				}
				if ctx, err := cfg.CurrentContextObj(); err != nil || ctx.TokenRef != tc.token {
					t.Fatalf("current context %+v (%v) does not use token %q", ctx, err, tc.token)
				}
				return cfg.GetToken(tc.token)
			}
			const closing = "You can now use dtctl commands with this context."

			// prod's token is stored first, the way its owner logs in to it.
			prodToken := ""
			if tc.global == "" && !tc.explicit {
				if code, stderr := runCommandLine(t, "--config", globalPath, "auth", "login", "--context", "prod"); code != 0 {
					t.Fatalf("log in to prod: exit %d\n%s", code, stderr)
				}
				globalConfig = readConfigFile(t, globalPath)
				prodToken = fmt.Sprintf("token-%d", requests.Load())
			}
			granted := requests.Load()

			before := readConfigFile(t, localPath)
			code, stderr := runCommandLine(t, append([]string{"auth", "login"}, tc.args...)...)
			if tc.refusal == "" {
				if code != 0 || requests.Load() != granted+1 || !strings.Contains(stderr, closing) {
					t.Fatalf("auth login: exit %d, %d token requests\n%s", code, requests.Load()-granted, stderr)
				}
				if got, err := getToken(); err != nil || got != fmt.Sprintf("token-%d", granted+1) {
					t.Fatalf("GetToken after the login = %q, %v", got, err)
				}
				if !strings.Contains(stderr, tc.warning) {
					t.Errorf("stderr lacks %q:\n%s", tc.warning, stderr)
				}
				return
			}

			if code == 0 || requests.Load() != granted {
				t.Fatalf("auth login: exit %d, %d token requests; want it refused before the token is requested\n%s", code, requests.Load()-granted, stderr)
			}
			refusal := tc.refusal
			if strings.Contains(refusal, "%s") {
				refusal = fmt.Sprintf(refusal, localPath)
			}
			if !strings.Contains(stderr, refusal) {
				t.Errorf("stderr lacks %q:\n%s", refusal, stderr)
			}
			if !strings.Contains(stderr, tc.fix) {
				t.Errorf("stderr lacks %q:\n%s", tc.fix, stderr)
			}
			if tc.notShown != "" && strings.Contains(stderr, tc.notShown) {
				t.Errorf("stderr repeats %q:\n%s", tc.notShown, stderr)
			}
			if want := "https://github.com/Dynatrace/dtctl/blob/main/docs/CONFIGURATION.md#per-project-configuration"; !strings.Contains(stderr, want) {
				t.Errorf("stderr lacks the pointer to the docs:\n%s", stderr)
			}
			// No command to paste: each one tried so far could rewrite a
			// config or replace another context's token.
			for _, command := range []string{"dtctl ctx", "dtctl config", "dtctl auth", "dtctl --", "--config", config.EnvConfig} {
				if strings.Contains(stderr, command) {
					t.Errorf("stderr suggests %q:\n%s", command, stderr)
				}
			}
			if strings.Contains(stderr, closing) {
				t.Errorf("stderr says the context can be used:\n%s", stderr)
			}
			if got := readConfigFile(t, localPath); got != before {
				t.Errorf("the refused login changed the project file:\n%s", got)
			}
			if tc.global != "none" {
				if got := readConfigFile(t, globalPath); got != globalConfig {
					t.Errorf("the refused login changed the global config:\n%s", got)
				}
			}
			if prodToken != "" {
				cfg, err := config.LoadFrom(globalPath)
				if err != nil {
					t.Fatal(err)
				}
				if got, err := cfg.GetToken("prod-oauth"); err != nil || got != prodToken {
					t.Errorf("prod's stored token is %q (%v), want %q as before", got, err, prodToken)
				}
			}

			if tc.getToken == "" {
				return
			}
			// GetToken refuses the same token: store it through the trusted
			// path, then read it from the project directory.
			t.Setenv(config.EnvConfig, localPath)
			if code, stderr := runCommandLine(t, append([]string{"auth", "login"}, tc.args...)...); code != 0 {
				t.Fatalf("auth login with DTCTL_CONFIG: exit %d\n%s", code, stderr)
			}
			t.Setenv(config.EnvConfig, "")
			if got, err := getToken(); err == nil || !strings.Contains(err.Error(), tc.getToken) {
				t.Errorf("GetToken from the project directory = %q, %v; want it refused with %q", got, err, tc.getToken)
			}
		})
	}
}

// TestAuthLogin_BrowserLoginOfAnUnboundProjectToken (#821): the browser login
// is refused as well, before an OAuth flow is built and the browser opens:
// for a token the global config does not bind, and for an environment without
// a host, where main sent the browser off with the unresolved reference.
func TestAuthLogin_BrowserLoginOfAnUnboundProjectToken(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly})
	for _, tc := range []struct {
		name    string
		project loginTestContext
		want    string
	}{
		{"unbound token", loginTestContext{"project", envURL, "mine-oauth", ""},
			`uses token-ref "mine-oauth" on abc12345.apps.dynatrace.com, and the global config binds that token-ref to no host`},
		{"environment without a host", loginTestContext{"project", "${DTCTL_TEST_UNSET_ENV}", "prod-oauth", ""},
			`has the environment "${DTCTL_TEST_UNSET_ENV}", which names no host`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			localPath := setupLoginProject(t, global, loginConfigYAML("project", tc.project))
			t.Setenv("DTCTL_TEST_UNSET_ENV", "")
			opened := false
			built := stubBrowserLogin(t, func() { opened = true })
			before := readConfigFile(t, localPath)

			code, stderr := runCommandLine(t, "auth", "login", "--context", "project")
			if code == 0 || opened || len(*built) != 0 {
				t.Fatalf("auth login: exit %d, browser opened %v, %d OAuth flows built; want it refused first\n%s", code, opened, len(*built), stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr lacks %q:\n%s", tc.want, stderr)
			}
			if got := readConfigFile(t, localPath); got != before {
				t.Errorf("the refused login changed the project file:\n%s", got)
			}
		})
	}
}

// TestAuthLogin_PrunesTheConfigInitPlaceholder: in a project `config init`
// created, logging in to a real context removes the template's
// ${DT_ENVIRONMENT_URL} context while the variable is unset.
func TestAuthLogin_PrunesTheConfigInitPlaceholder(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	t.Setenv("DT_ENVIRONMENT_URL", "")
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly})
	localPath := setupLoginProject(t, global, "")
	if err := os.Remove(localPath); err != nil {
		t.Fatal(err)
	}
	stubBrowserLogin(t, nil)

	if code, stderr := runCommandLine(t, "config", "init"); code != 0 {
		t.Fatalf("config init: exit %d\n%s", code, stderr)
	}
	if got := readConfigFile(t, localPath); !strings.Contains(got, "my-environment") {
		t.Fatalf("config init wrote no my-environment context:\n%s", got)
	}
	code, stderr := runCommandLine(t, "auth", "login", "--context", "prod", "--environment", envURL)
	if code != 0 {
		t.Fatalf("auth login: exit %d\n%s", code, stderr)
	}
	cfg, err := config.LoadFromWithoutExpansion(localPath)
	if err != nil {
		t.Fatalf("load project config: %v", err)
	}
	if _, err := cfg.GetContext("my-environment"); err == nil {
		t.Errorf("the config init placeholder was not pruned:\n%s", readConfigFile(t, localPath))
	}
	if _, err := cfg.GetContext("prod"); err != nil || cfg.CurrentContext != "prod" {
		t.Errorf("the login's context is missing or not current (%v):\n%s", err, readConfigFile(t, localPath))
	}
}

// TestAuthLogin_KeepsAProjectLiteralThatExpandsToNothing: in a project file the
// loader expands only a single ${VAR} reference, so a context built from
// several unset references is a literal there and the login does not prune it;
// one made of a single unset reference is a placeholder and is pruned.
func TestAuthLogin_KeepsAProjectLiteralThatExpandsToNothing(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	t.Setenv("DTCTL_TEST_UNSET_A", "")
	t.Setenv("DTCTL_TEST_UNSET_B", "")
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly})
	localPath := setupLoginProject(t, global, loginConfigYAML("prod",
		loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly},
		loginTestContext{"composite", "${DTCTL_TEST_UNSET_A}${DTCTL_TEST_UNSET_B}", "prod-oauth", ""},
		loginTestContext{"single", "${DTCTL_TEST_UNSET_A}", "prod-oauth", ""}))
	stubBrowserLogin(t, nil)

	code, stderr := runCommandLine(t, "auth", "login", "--context", "prod", "--environment", envURL)
	if code != 0 {
		t.Fatalf("auth login: exit %d\n%s", code, stderr)
	}
	cfg, err := config.LoadFromWithoutExpansion(localPath)
	if err != nil {
		t.Fatalf("load project config: %v", err)
	}
	if _, err := cfg.GetContext("composite"); err != nil {
		t.Errorf("the composite literal was pruned:\n%s", readConfigFile(t, localPath))
	}
	if _, err := cfg.GetContext("single"); err == nil {
		t.Errorf("the single-reference placeholder was not pruned:\n%s", readConfigFile(t, localPath))
	}
}

// TestAuthLogin_ProjectReferenceTheLoaderRejects: a project context whose
// ${VAR} environment the loader does not adopt (not a bare origin) gets the
// URL the login used, not the reference back.
func TestAuthLogin_ProjectReferenceTheLoaderRejects(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	t.Setenv("DTCTL_TEST_LOGIN_ENV", envURL+"/ui")
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly})
	localPath := setupLoginProject(t, global,
		loginConfigYAML("project", loginTestContext{"project", "${DTCTL_TEST_LOGIN_ENV}", "prod-oauth", config.SafetyLevelReadOnly}))
	stubBrowserLogin(t, nil)

	code, stderr := runCommandLine(t, "auth", "login", "--context", "project", "--environment", envURL)
	if code != 0 {
		t.Fatalf("auth login: exit %d\n%s", code, stderr)
	}
	if got := readConfigFile(t, localPath); strings.Contains(got, "${DTCTL_TEST_LOGIN_ENV}") || !strings.Contains(got, envURL) {
		t.Errorf("the rejected reference was written back instead of the login's URL:\n%s", got)
	}
}

// TestAuthLogin_KeepsAnEnvironmentReference: the file is read again without
// expansion, and a context whose environment is a ${VAR} reference keeps it.
func TestAuthLogin_KeepsAnEnvironmentReference(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	t.Setenv("DTCTL_TEST_LOGIN_ENV", envURL)
	path := writeExplicitConfig(t, loginConfigYAML("a",
		loginTestContext{"a", "${DTCTL_TEST_LOGIN_ENV}", "a-oauth", config.SafetyLevelReadOnly}))
	stubBrowserLogin(t, nil)

	code, stderr := runCommandLine(t, "auth", "login", "--context", "a")
	if code != 0 {
		t.Fatalf("auth login: exit %d\n%s", code, stderr)
	}
	if got := readConfigFile(t, path); !strings.Contains(got, "${DTCTL_TEST_LOGIN_ENV}") || strings.Contains(got, envURL) {
		t.Errorf("the environment reference was not kept:\n%s", got)
	}
}

// TestAccountLogin_ProjectConfig (#823): in a project directory account login
// requests the scopes of the level dtctl enforces, and stores the account
// UUID in the project config, not over the global one.
func TestAccountLogin_ProjectConfig(t *testing.T) {
	const (
		envURL      = "https://abc12345.apps.dynatrace.com"
		accountUUID = "00000000-0000-0000-0000-000000000001"
	)
	t.Setenv("DTCTL_DEVELOPMENT", "account")
	t.Setenv("DTCTL_ACCOUNT_UUID", "")
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly})
	localPath := setupLoginProject(t, global,
		loginConfigYAML("project", loginTestContext{"project", envURL, "prod-oauth", config.SafetyLevelDangerouslyUnrestricted}))
	globalPath := config.DefaultConfigPath()
	built := stubBrowserLogin(t, nil)

	code, stderr := runCommandLine(t, "account", "login", "--account-uuid", accountUUID)
	if code != 0 {
		t.Fatalf("account login: exit %d\n%s", code, stderr)
	}
	if len(*built) != 1 {
		t.Fatalf("built %d OAuth flows, want 1", len(*built))
	}
	scopes := (*built)[0].Scopes
	if slices.Contains(scopes, "account-idm-write") || !slices.Contains(scopes, "account-idm-read") {
		t.Errorf("requested scopes %v, want the readonly set the global config grants", scopes)
	}
	if got := readConfigFile(t, globalPath); got != global {
		t.Errorf("the global config was rewritten:\n%s", got)
	}
	cfg, err := config.LoadFromWithoutExpansion(localPath)
	if err != nil {
		t.Fatalf("load project config: %v", err)
	}
	nc, err := cfg.GetContext("project")
	if err != nil {
		t.Fatalf("project context missing: %v", err)
	}
	if nc.Context.AccountUUID != accountUUID {
		t.Errorf("account-uuid %q not stored in the project config:\n%s", nc.Context.AccountUUID, readConfigFile(t, localPath))
	}
}

func TestAccountLogin_ProjectConfigUnknownAccount(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	t.Setenv("DTCTL_DEVELOPMENT", "account")
	t.Setenv("DTCTL_ACCOUNT_UUID", "")
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadWriteAll})
	setupLoginProject(t, global,
		loginConfigYAML("project", loginTestContext{"project", envURL, "prod-oauth", config.SafetyLevelReadWriteAll}))
	built := stubBrowserLogin(t, nil)

	code, stderr := runCommandLine(t, "account", "login", "--account-uuid", "00000000-0000-0000-0000-000000000002")
	if code != 0 {
		t.Fatalf("account login: exit %d\n%s", code, stderr)
	}
	if len(*built) != 1 {
		t.Fatalf("built %d OAuth flows, want 1", len(*built))
	}
	scopes := (*built)[0].Scopes
	if slices.Contains(scopes, "account-idm-write") || !slices.Contains(scopes, "account-idm-read") {
		t.Errorf("requested scopes %v, want the readonly set", scopes)
	}
}

func TestConfigSetDevelopment_ProjectConfigRefused(t *testing.T) {
	const envURL = "https://abc12345.apps.dynatrace.com"
	t.Setenv("DTCTL_DEVELOPMENT", "")
	local := loginConfigYAML("project", loginTestContext{"project", envURL, "prod-oauth", config.SafetyLevelReadOnly})
	localPath := setupLoginProject(t,
		loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly}), local)

	for _, value := range []string{"on", "off"} {
		code, stderr := runCommandLine(t, "config", "set", "development.account", value)
		if code == 0 {
			t.Fatalf("config set development.account %s succeeded in a project directory:\n%s", value, stderr)
		}
		if !strings.Contains(stderr, "re-run with --global") {
			t.Errorf("%s: error does not point at --global:\n%s", value, stderr)
		}
		if got := readConfigFile(t, localPath); got != local {
			t.Errorf("%s: the project config was rewritten:\n%s", value, got)
		}
	}

	// The suggested retry works from the same directory and leaves the
	// project config alone.
	if code, stderr := runCommandLine(t, "config", "set", "development.account", "on", "--global"); code != 0 {
		t.Fatalf("config set development.account on --global: exit %d\n%s", code, stderr)
	}
	if got := readConfigFile(t, localPath); got != local {
		t.Errorf("--global rewrote the project config:\n%s", got)
	}
	globalCfg, err := config.LoadFrom(config.DefaultConfigPath())
	if err != nil {
		t.Fatalf("load global config: %v", err)
	}
	if !globalCfg.Development["account"] {
		t.Errorf("--global did not enable development.account in the global config: %v", globalCfg.Development)
	}
}

// TestAccountLogin_ProjectConfigWarnsBeforeNarrowingStoredToken: the account
// token is stored per account UUID, so a capped project login replaces one an
// earlier global login stored with broader scopes. It says so before the
// browser opens, as auth login does for a shared token.
func TestAccountLogin_ProjectConfigWarnsBeforeNarrowingStoredToken(t *testing.T) {
	const (
		envURL = "https://abc12345.apps.dynatrace.com"
		uuid   = "00000000-0000-0000-0000-000000000002"
	)
	t.Setenv("DTCTL_DEVELOPMENT", "account")
	t.Setenv("DTCTL_ACCOUNT_UUID", "")
	global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadWriteAll})
	setupLoginProject(t, global,
		loginConfigYAML("project", loginTestContext{"project", envURL, "prod-oauth", config.SafetyLevelReadWriteAll}))
	stubBrowserLogin(t, nil)

	broad := auth.AccountOAuthConfig(auth.DetectEnvironment(envURL), config.SafetyLevelReadWriteAll, uuid)
	tm, err := auth.NewTokenManager(broad)
	if err != nil {
		t.Fatal(err)
	}
	if err := tm.SaveToken(accountTokenKeyName(uuid), &auth.TokenSet{
		AccessToken: "a", RefreshToken: "r", Scope: strings.Join(broad.Scopes, " "),
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	code, stderr := runCommandLine(t, "account", "login", "--account-uuid", uuid)
	if code != 0 {
		t.Fatalf("account login: exit %d\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "account-idm-write") || !strings.Contains(stderr, "replaces the token") {
		t.Errorf("no warning that the broader stored token is replaced:\n%s", stderr)
	}
	if !strings.Contains(stderr, "--config") {
		t.Errorf("warning does not point at the global config:\n%s", stderr)
	}
	if strings.Index(stderr, "replaces the token") > strings.Index(stderr, "Starting account OAuth flow") {
		t.Errorf("warning comes after the browser flow starts:\n%s", stderr)
	}
}
