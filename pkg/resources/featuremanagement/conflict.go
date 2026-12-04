package featuremanagement

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// conflictError explains a 409 on a write to what ("feature \"x\""). The API
// error stays wrapped, so the agent envelope still reports the conflict code.
//
// expected is the version the caller asserted with --expected-version, or ""
// for a read-modify-write, which sends the version it read: read. With an
// expected version, rerunning the same command fails the same way, so the
// error names both versions and what to do instead; without one, a rerun
// reads afresh and is the fix.
func conflictError(err error, what, expected string, read int) error {
	if !errors.Is(err, httpclient.ErrConflict) {
		return err
	}
	if expected == "" {
		return fmt.Errorf("%s changed since it was read; re-run to retry: %w", what, err)
	}
	if expected == strconv.Itoa(read) {
		return fmt.Errorf("%s was at the expected version %s, but changed again while writing; read it again before retrying: %w", what, expected, err)
	}
	return fmt.Errorf("%s changed since version %s (--expected-version): it is at version %d now. Review what changed, then retry with --expected-version %d, or leave the flag out to write over the current version: %w",
		what, expected, read, read, err)
}
