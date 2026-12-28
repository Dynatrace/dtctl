package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/config"
)

const plaintextTestEnv = "https://abc12345.apps.dynatrace.com"

// noKeyringProject puts the test in a project directory holding a .dtctl.yaml,
// with an empty config and data home and no OS keyring: the state in which
// set-credentials would write a literal token into the project file.
func noKeyringProject(t *testing.T) (projectDir, globalPath string) {
	t.Helper()
	projectDir, globalPath = chdirWithLocalConfig(t)
	setXDGHome(t, "XDG_DATA_HOME", t.TempDir())
	t.Setenv(config.EnvDisableKeyring, "1")
	t.Setenv(config.EnvTokenStorage, "")
	t.Setenv("DT_ENVIRONMENT_URL", plaintextTestEnv)
	if config.IsKeyringAvailable() {
		t.Skip("keyring still reports available")
	}
	return projectDir, globalPath
}

func TestRefusePlaintextTokenInLocalConfig(t *testing.T) {
	projectDir, _ := noKeyringProject(t)
	// Own root flags, so another test's --config does not leak in.
	ctx := withInvocation(context.Background(), &invocation{concurrent: true})

	err := refusePlaintextTokenInLocalConfig(ctx, false, "dt0c01.SECRET")
	var inv *invalidInputError
	if !errors.As(err, &inv) {
		t.Fatalf("err = %v, want an invalid-input refusal", err)
	}
	for _, want := range []string{"--config", config.EnvConfig, "dtctl auth login"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal does not name %q: %v", want, err)
		}
	}
	// Neither of these resolves from a project directory, so the refusal must
	// not send the user there.
	for _, unwanted := range []string{"--global", "${"} {
		if strings.Contains(err.Error(), unwanted) {
			t.Errorf("refusal suggests %q, which does not work here: %v", unwanted, err)
		}
	}

	if err := refusePlaintextTokenInLocalConfig(ctx, true, "dt0c01.SECRET"); err != nil {
		t.Errorf("--global refused: %v", err)
	}
	if err := refusePlaintextTokenInLocalConfig(ctx, false, "${DT_API_TOKEN}"); err != nil {
		t.Errorf("env reference refused: %v", err)
	}
	t.Setenv(config.EnvConfig, filepath.Join(projectDir, config.LocalConfigName))
	if err := refusePlaintextTokenInLocalConfig(ctx, false, "dt0c01.SECRET"); err != nil {
		t.Errorf("explicit DTCTL_CONFIG refused: %v", err)
	}
}

// TestSetCredentialsRefusalLeavesProjectConfigUntouched runs the command the
// user types and checks that the token never reaches the project file.
func TestSetCredentialsRefusalLeavesProjectConfigUntouched(t *testing.T) {
	projectDir, _ := noKeyringProject(t)
	localPath := filepath.Join(projectDir, config.LocalConfigName)
	before, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	code := Run([]string{"config", "set-credentials", "my-token", "--token", "dt0c01.SECRET"},
		RunOptions{Stdout: &out, Stderr: &errOut})
	if code == 0 {
		t.Fatalf("set-credentials succeeded; stderr: %s", errOut.String())
	}
	after, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("project config changed:\n%s", after)
	}
	if strings.Contains(out.String()+errOut.String(), "dt0c01.SECRET") {
		t.Error("the token was echoed in the output")
	}
}

// TestPlaintextRefusalRecoveryWithExplicitConfig follows the first retry the
// refusal names, from the same project directory: the credential goes into a
// config outside the project, selected with --config or DTCTL_CONFIG, and
// resolves from there.
func TestPlaintextRefusalRecoveryWithExplicitConfig(t *testing.T) {
	for _, via := range []string{"flag", "env"} {
		t.Run(via, func(t *testing.T) {
			projectDir, _ := noKeyringProject(t)
			trusted := filepath.Join(t.TempDir(), "dtctl-config")

			run := func(argv ...string) {
				t.Helper()
				if via == "flag" {
					argv = append([]string{"--config", trusted}, argv...)
				} else {
					t.Setenv(config.EnvConfig, trusted)
				}
				var errOut bytes.Buffer
				if code := Run(argv, RunOptions{Stdout: &bytes.Buffer{}, Stderr: &errOut}); code != 0 {
					t.Fatalf("dtctl %s: exit %d: %s", strings.Join(argv, " "), code, errOut.String())
				}
			}
			run("config", "set-context", "my-environment", "--environment", plaintextTestEnv, "--token-ref", "my-token")
			run("config", "set-credentials", "my-token", "--token", "dt0c01.SECRET")

			data, err := os.ReadFile(filepath.Join(projectDir, config.LocalConfigName))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "dt0c01.SECRET") {
				t.Fatal("the token was written into the project config")
			}

			cfg, err := config.LoadFrom(trusted)
			if err != nil {
				t.Fatalf("load %s: %v", trusted, err)
			}
			got, err := cfg.GetToken("my-token")
			if err != nil {
				t.Fatalf("GetToken through the explicit config: %v", err)
			}
			if got != "dt0c01.SECRET" {
				t.Errorf("GetToken = %q, want the stored token", got)
			}
		})
	}
}

// TestPlaintextRefusalRecoveryWithOAuthLogin follows the second retry the
// refusal names. It sets up what `dtctl auth login` leaves behind without a
// keyring (the OAuth token in the file store, and a global context that binds
// the token name to the environment) and checks that the project config,
// discovered as usual, resolves the token from there.
func TestPlaintextRefusalRecoveryWithOAuthLogin(t *testing.T) {
	projectDir, globalPath := noKeyringProject(t)

	global := `apiVersion: dtctl.io/v1
kind: Config
current-context: my-environment
contexts:
    - name: my-environment
      context:
        environment: ` + plaintextTestEnv + `
        token-ref: my-token
tokens:
    - name: my-token
`
	if err := os.MkdirAll(filepath.Dir(globalPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalPath, []byte(global), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.NewOAuthFileStore().SetToken("oauth:prod:my-token",
		`{"access_token":"oauth-access-token","refresh_token":"r"}`); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !cfg.IsLocal() {
		t.Fatalf("the project config %s was not discovered", filepath.Join(projectDir, config.LocalConfigName))
	}
	got, err := cfg.GetToken("my-token")
	if err != nil {
		t.Fatalf("GetToken through the project config: %v", err)
	}
	if got != "oauth-access-token" {
		t.Errorf("GetToken = %q, want the OAuth access token", got)
	}
}

// TestSetCredentialsRefusesStdinTokenInProjectConfig: a token read from stdin
// with --token - is a literal like one on the command line, so it is refused
// the same way, and it never reaches the project file or the output.
func TestSetCredentialsRefusesStdinTokenInProjectConfig(t *testing.T) {
	projectDir, _ := noKeyringProject(t)
	localPath := filepath.Join(projectDir, config.LocalConfigName)
	before, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	code := Run([]string{"config", "set-credentials", "my-token", "--token", "-"},
		RunOptions{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader("dt0c01.STDINSECRET\n")})
	if code == 0 {
		t.Fatalf("set-credentials succeeded; stderr: %s", errOut.String())
	}
	if !strings.Contains(errOut.String(), "--config") {
		t.Errorf("refusal does not name --config: %s", errOut.String())
	}
	after, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("project config changed:\n%s", after)
	}
	if strings.Contains(out.String()+errOut.String(), "STDINSECRET") {
		t.Error("the token was echoed in the output")
	}
}
