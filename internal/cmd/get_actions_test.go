package cmd

import (
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/stability"
)

// runGetActions executes a fresh `get actions` command. Every case here must
// fail validation before setup, so none of them needs a config or a server.
func runGetActions(t *testing.T, args ...string) error {
	t.Helper()
	c := newGetActionsCmd()
	c.SetArgs(args)
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	c.SilenceUsage = true
	c.SilenceErrors = true
	return c.Execute()
}

func TestGetActions_RejectsUnusableInput(t *testing.T) {
	const id = "example.app:send-thing"

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"--app with an id", []string{id, "--app", "other.app"}, "--app is a list filter and cannot be combined with an id"},
		{"--name with an id", []string{id, "--name", "jira"}, "--name is a list filter and cannot be combined with an id"},
		{"--filter with an id", []string{id, "--filter", "app.id = 'x'"}, "--filter is a list filter and cannot be combined with an id"},
		// An explicitly empty value is still a value the user typed.
		{"empty --app with an id", []string{id, "--app", ""}, "--app is a list filter"},
		{"a second id", []string{id, "example.app:other"}, "accepts at most 1 arg(s), received 2"},
		{"--name over the limit", []string{"--name", strings.Repeat("x", 257)}, "--name is 257 characters, the maximum is 256"},
		{"--filter over the limit", []string{"--filter", strings.Repeat("x", 257)}, "--filter is 257 characters, the maximum is 256"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runGetActions(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestValidateGetActionsInput_CountsCharactersNotBytes(t *testing.T) {
	c := newGetActionsCmd()
	// 256 characters, 768 bytes: at the limit, so accepted.
	if err := c.Flags().Set("name", strings.Repeat("日", 256)); err != nil {
		t.Fatal(err)
	}
	if err := validateGetActionsInput(c, nil); err != nil {
		t.Fatalf("256 multi-byte characters were refused: %v", err)
	}
}

// Both commands of the action resource carry the same tier, so a caller never
// finds `get actions` released while `describe action` is still gated.
func TestActionCommandsShareOneTier(t *testing.T) {
	for _, c := range []*cobra.Command{newGetActionsCmd(), newDescribeActionCmd()} {
		if got := stability.Of(c); got != stability.Experimental {
			t.Errorf("%s: tier = %v, want experimental", c.Name(), got)
		}
		if got := stability.Since(c); got != actionsSince {
			t.Errorf("%s: since = %q, want %q", c.Name(), got, actionsSince)
		}
	}
}
