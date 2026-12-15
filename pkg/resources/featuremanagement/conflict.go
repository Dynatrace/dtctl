package featuremanagement

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// explainedError is an API failure dtctl can explain: msg says what happened
// and what to do, and replaces the API's text. It unwraps to the API error,
// so the agent envelope keeps its code and status, and its Suggestions say
// what msg says in place of the generic advice for the status.
type explainedError struct {
	msg    string
	err    error
	advice []string
}

func (e *explainedError) Error() string { return e.msg }

func (e *explainedError) Unwrap() error { return e.err }

// Suggestions is the advice the agent envelope carries.
func (e *explainedError) Suggestions() []string { return e.advice }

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
		return &explainedError{
			msg:    fmt.Sprintf("%s changed since it was read; re-run to retry: %v", what, err),
			err:    err,
			advice: []string{"re-run the same command: it reads the current version first"},
		}
	}
	if expected == strconv.Itoa(read) {
		return &explainedError{
			msg:    fmt.Sprintf("%s was at the expected version %s, but changed again while writing; read it again before retrying: %v", what, expected, err),
			err:    err,
			advice: []string{"read it again, then retry with the version it shows as --expected-version"},
		}
	}
	mismatch := fmt.Sprintf("%s changed since version %s (--expected-version): it is at version %d now", what, expected, read)
	if n, perr := strconv.Atoi(expected); perr != nil || n > read {
		mismatch = fmt.Sprintf("%s: version %s (--expected-version) doesn't match the current version %d", what, expected, read)
	}
	return &explainedError{
		msg: fmt.Sprintf("%s. Review what changed, then retry with --expected-version %d, or leave the flag out to write over the current version: %v",
			mismatch, read, err),
		err: err,
		advice: []string{
			fmt.Sprintf("review what changed, then retry with --expected-version %d", read),
			"or leave --expected-version out to write over the current version",
		},
	}
}

// rolloutsDisabledError explains the 412 the service answers a rollout with
// on an environment without the stepped-rollouts capability, in place of
// the API's text; any other error is returned as it is.
func rolloutsDisabledError(err error) error {
	var apiErr *httpclient.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusPreconditionFailed ||
		!strings.Contains(strings.ToLower(httpclient.ErrorText(apiErr)), "rollout") {
		return err
	}
	return &explainedError{
		msg: "rollouts are not enabled on this environment: a rule with a rollout or a bucketing key needs the stepped-rollouts capability, so leave both out",
		err: err,
		advice: []string{
			"leave out the rollout and the bucketing key (--rollout, --bucketing-key): the rule then serves its variant to every matching request",
		},
	}
}
