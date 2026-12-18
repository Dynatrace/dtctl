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

// secretFlagValue resolves a secret flag. "-" reads the secret from stdin; a
// literal secret prints a warning.
func secretFlagValue(ctx context.Context, flag, value string) (string, error) {
	if value == "-" {
		// Not readFileFlag: a secret flag never names a file.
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
