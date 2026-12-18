package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/suggest"
)

// secretFlagValue resolves a flag that carries a secret (a token, a client
// secret). The value "-" reads the secret from stdin, so it never appears in
// the process list or in shell history. A literal secret on the command line
// still works, with a warning naming the safer alternatives; a ${VAR}
// reference, which a config stores unresolved, passes through silently.
func secretFlagValue(ctx context.Context, flag, value string) (string, error) {
	if value == "-" {
		// Only stdin: a secret flag never names a file, so this does not go
		// through readFileFlag, which would also accept a path.
		in := invocationStdin(ctx)
		if in.isTerminal {
			return "", &suggest.FlagError{Flag: flag, Message: fmt.Sprintf(
				"--%s - reads the secret from stdin, but stdin is a terminal; pipe it in (printenv MY_SECRET | dtctl ... --%s -)",
				flag, flag)}
		}
		data, err := io.ReadAll(in.r)
		if err != nil {
			return "", fmt.Errorf("failed to read --%s from stdin: %w", flag, err)
		}
		secret := strings.TrimSpace(string(data))
		if secret == "" {
			return "", errors.New("--" + flag + " -: stdin held no secret")
		}
		return secret, nil
	}
	if value != "" && !config.IsEnvReference(value) {
		output.FprintWarning(currentStderr(ctx),
			"--%s on the command line is visible to other local users in the process list "+
				"and kept in shell history; pass --%s - to read it from stdin", flag, flag)
	}
	return value, nil
}
