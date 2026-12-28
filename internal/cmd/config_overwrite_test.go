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
				global := loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", config.SafetyLevelReadOnly})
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
		if !strings.Contains(stderr, "--config") {
			t.Errorf("%s: error does not point at --config:\n%s", value, stderr)
		}
		if got := readConfigFile(t, localPath); got != local {
			t.Errorf("%s: the project config was rewritten:\n%s", value, got)
		}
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
