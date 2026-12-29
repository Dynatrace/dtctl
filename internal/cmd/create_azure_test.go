package cmd

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCreateAzureConnectionFlagValidation(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing --name and --type",
			args:    []string{"create", "azure", "connection"},
			wantErr: "required flag(s)",
		},
		{
			name:    "missing --type",
			args:    []string{"create", "azure", "connection", "--name", "my-conn"},
			wantErr: "required flag(s)",
		},
		{
			name:    "missing --name",
			args:    []string{"create", "azure", "connection", "--type", "clientSecret"},
			wantErr: "required flag(s)",
		},
		{
			name:    "unsupported type",
			args:    []string{"create", "azure", "connection", "--name", "my-conn", "--type", "unsupported"},
			wantErr: "unsupported --type",
		},
		{
			name: "--directory-id rejected for federatedIdentityCredential",
			args: []string{"create", "azure", "connection",
				"--name", "my-conn",
				"--type", "federatedIdentityCredential",
				"--directory-id", "some-id",
			},
			wantErr: "only supported for --type clientSecret",
		},
		{
			name: "--application-id rejected for federatedIdentityCredential",
			args: []string{"create", "azure", "connection",
				"--name", "my-conn",
				"--type", "federatedIdentityCredential",
				"--application-id", "some-id",
			},
			wantErr: "only supported for --type clientSecret",
		},
		{
			name: "--client-secret rejected for federatedIdentityCredential",
			args: []string{"create", "azure", "connection",
				"--name", "my-conn",
				"--type", "federatedIdentityCredential",
				"--client-secret", "some-secret",
			},
			wantErr: "only supported for --type clientSecret",
		},
		{
			name: "--issuer rejected for clientSecret",
			args: []string{"create", "azure", "connection",
				"--name", "my-conn",
				"--type", "clientSecret",
				"--issuer", "https://custom.token.example.com",
			},
			wantErr: "--issuer is only supported for --type federatedIdentityCredential",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetCmdFlags(createAzureConnectionCmd)

			rootCmd.SetArgs(tt.args)
			err := rootCmd.Execute()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tt.wantErr, err.Error())
			}
		})
	}
}

func TestUpdateAzureConnectionFlagValidation(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "no credential flags",
			args:    []string{"update", "azure", "connection", "my-conn"},
			wantErr: "at least one of --directory-id, --application-id, or --client-secret is required",
		},
		{
			name:    "no name and no id arg",
			args:    []string{"update", "azure", "connection", "--client-secret", "s"},
			wantErr: "accepts 1 arg(s), received 0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetCmdFlags(updateAzureConnectionCmd)

			rootCmd.SetArgs(tt.args)
			err := rootCmd.Execute()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tt.wantErr, err.Error())
			}
		})
	}
}

// A secret read from stdin stays in the run: the flag keeps "-", so the
// resolved value never lands in state the command tree holds across runs.
func TestAzureConnectionStdinSecretNotWrittenToFlag(t *testing.T) {
	tests := []struct {
		name    string
		cmd     func() *cobra.Command
		args    []string
		wantErr string
	}{
		{
			name:    "create",
			cmd:     newCreateAzureConnectionCmd,
			args:    []string{"--name", "c", "--type", "federatedIdentityCredential", "--client-secret", "-"},
			wantErr: "only supported for --type clientSecret",
		},
		{
			name:    "update",
			cmd:     newUpdateAzureConnectionCmd,
			args:    []string{"c", "--client-secret", "-"},
			wantErr: "", // fails at setup: the isolated home has no config
		},
	}
	// Update gets past validation to setup; keep it off the host's config.
	home := t.TempDir()
	t.Chdir(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("DTCTL_CONFIG", filepath.Join(home, "config.yaml"))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.cmd()
			var errOut bytes.Buffer
			ctx := withInvocation(context.Background(), &invocation{
				stdin:  strings.NewReader("stdin-secret\n"),
				stdout: &bytes.Buffer{},
				stderr: &errOut,
			})
			c.SetArgs(tt.args)
			c.SetOut(&bytes.Buffer{})
			c.SetErr(&errOut)
			err := c.ExecuteContext(ctx)
			if err == nil {
				t.Fatal("expected the run to fail before reaching the API")
			}
			if tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if got := c.Flags().Lookup("client-secret").Value.String(); got != "-" {
				t.Errorf("--client-secret flag = %q after the run, want \"-\"", got)
			}
			if strings.Contains(errOut.String(), "stdin-secret") {
				t.Errorf("stderr shows the secret: %q", errOut.String())
			}
		})
	}
}
