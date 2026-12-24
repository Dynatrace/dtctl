package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSecretFlagValue_ReadsStdin(t *testing.T) {
	var errOut bytes.Buffer
	ctx := withInvocation(context.Background(), &invocation{
		stdin:  strings.NewReader("dt0c01.SECRET\n"),
		stderr: &errOut,
	})
	got, err := secretFlagValue(ctx, "token", "-")
	if err != nil {
		t.Fatal(err)
	}
	if got != "dt0c01.SECRET" {
		t.Errorf("secret = %q, want the trimmed stdin", got)
	}
	if errOut.Len() != 0 {
		t.Errorf("stdin secret warned: %q", errOut.String())
	}

	ctx = withInvocation(context.Background(), &invocation{stdin: strings.NewReader("  \n")})
	if _, err := secretFlagValue(ctx, "token", "-"); err == nil {
		t.Error("empty stdin must be an error, not an empty secret")
	}
}

func TestSecretFlagValue_WarnsOnLiteral(t *testing.T) {
	var errOut bytes.Buffer
	ctx := withInvocation(context.Background(), &invocation{stderr: &errOut})
	got, err := secretFlagValue(ctx, "client-secret", "s3cr3t")
	if err != nil || got != "s3cr3t" {
		t.Fatalf("got (%q, %v), want the literal back", got, err)
	}
	if !strings.Contains(errOut.String(), "--client-secret -") {
		t.Errorf("warning = %q, want it to name --client-secret -", errOut.String())
	}

	errOut.Reset()
	if _, err := secretFlagValue(ctx, "token", "${DT_API_TOKEN}"); err != nil {
		t.Fatal(err)
	}
	if errOut.Len() != 0 {
		t.Errorf("env reference warned: %q", errOut.String())
	}
}
