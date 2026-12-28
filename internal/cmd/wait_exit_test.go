package cmd

import (
	"context"
	"fmt"
	"testing"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/exec"
	"github.com/Dynatrace/dtctl/internal/wait"
)

// TestWaitFailureExit: every failure reason maps to its documented exit code,
// and a wait whose last result was partial says so in its envelope (#817, #828).
func TestWaitFailureExit(t *testing.T) {
	cases := []struct {
		reason wait.FailureReason
		code   int
	}{
		{wait.FailureTimeout, 1},
		{wait.FailureMaxAttempts, 2},
		{wait.FailureQueryError, 3},
	}
	for _, tc := range cases {
		exit := waitFailureExit(&wait.Result{FailureReason: tc.reason})
		if exit.code != tc.code {
			t.Errorf("%q exits %d, want %d", tc.reason, exit.code, tc.code)
		}
		if exit.cause != nil {
			t.Errorf("%q without a partial result has cause %v, want none", tc.reason, exit.cause)
		}
	}

	exit := waitFailureExit(&wait.Result{FailureReason: wait.FailureMaxAttempts, PartialCause: exec.PartialScanLimit})
	if exit.code != 2 {
		t.Errorf("partial max-attempts exits %d, want 2", exit.code)
	}
	detail := errorToDetail(context.Background(), exit.cause)
	if detail.Code != "error" || len(detail.Suggestions) == 0 {
		t.Errorf("partial max-attempts envelope = %+v, want code error with a suggestion", detail)
	}
	detail = errorToDetail(context.Background(), waitFailureExit(&wait.Result{FailureReason: wait.FailureTimeout, PartialCause: exec.PartialTimeout}).cause)
	if detail.Code != "timeout" {
		t.Errorf("partial timeout envelope code = %q, want timeout", detail.Code)
	}
}

// TestQueryInterruptedErrorDetail: a query its context ended fails with exit
// code 1 and an envelope code of its own (#816).
func TestQueryInterruptedErrorDetail(t *testing.T) {
	cancelled := fmt.Errorf("wrapped: %w", &exec.QueryInterruptedError{Err: context.Canceled})
	if got := errorToDetail(context.Background(), cancelled).Code; got != "cancelled" {
		t.Errorf("cancelled query code = %q, want cancelled", got)
	}
	deadline := &exec.QueryInterruptedError{Err: context.DeadlineExceeded}
	if got := errorToDetail(context.Background(), deadline).Code; got != "timeout" {
		t.Errorf("deadline query code = %q, want timeout", got)
	}
	for _, err := range []error{cancelled, deadline} {
		if code := exitCodeForError(err); code != client.ExitError {
			t.Errorf("exitCodeForError(%v) = %d, want %d", err, code, client.ExitError)
		}
	}
}
