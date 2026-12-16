package wait

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Dynatrace/dtctl/internal/exec"
	"github.com/Dynatrace/dtctl/internal/output"
	sdkquery "github.com/Dynatrace/dtctl/sdk/api/query"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// WaitConfig configures the wait operation
type WaitConfig struct {
	Query        string
	Condition    Condition
	Timeout      time.Duration
	MaxAttempts  int // 0 = unlimited
	Backoff      BackoffConfig
	QueryOptions exec.DQLExecuteOptions
	OutputFormat string
	Quiet        bool
	Verbose      bool
	ProgressOut  io.Writer // Where to write progress messages (default: os.Stderr, even if Out is set)
	Out          io.Writer // Where PrintResults writes (default: os.Stdout); progress goes to ProgressOut
}

// QueryWaiter polls a query until a condition is met
type QueryWaiter struct {
	executor *exec.DQLExecutor
	config   WaitConfig
}

// FailureReason says why a wait ended without its condition being met. The
// command maps it to the documented exit code, so the waiter and the command
// share these constants rather than matching strings.
type FailureReason string

const (
	// FailureTimeout: the timeout ended the wait, during the initial delay, an
	// attempt or the pause between attempts.
	FailureTimeout FailureReason = "timeout"
	// FailureMaxAttempts: every allowed attempt ran without meeting the condition.
	FailureMaxAttempts FailureReason = "max attempts exceeded"
	// FailureQueryError: the query failed in a way a retry cannot fix.
	FailureQueryError FailureReason = "query error"
)

// Result contains the result of a wait operation
type Result struct {
	Success       bool
	Attempts      int
	Elapsed       time.Duration
	RecordCount   int64
	Records       []map[string]any
	FailureReason FailureReason
	// PartialCause is set when the last completed attempt returned a result
	// that a limit cut short (one of the exec.Partial* causes). Its count was
	// a lower bound, so it could not settle the condition.
	PartialCause string
}

// partialCause returns the first truncation cause the response's
// notifications report, or "" for a complete result.
func partialCause(result *exec.DQLQueryResponse) string {
	for _, n := range result.GetNotifications() {
		if cause := exec.PartialCause(n); cause != "" {
			return cause
		}
	}
	return ""
}

// DescribePartialCause names a truncation cause for progress and failure
// output.
func DescribePartialCause(cause string) string {
	switch cause {
	case exec.PartialScanLimit:
		return "the scan limit stopped the scan early"
	case exec.PartialResultLimit:
		return "the result was truncated to the record/byte limit"
	case exec.PartialTimeout:
		return "the fetch timed out"
	case exec.PartialConsumption:
		return "the query hit a consumption limit"
	}
	return "the result was cut short (" + cause + ")"
}

// NewQueryWaiter creates a new query waiter
func NewQueryWaiter(executor *exec.DQLExecutor, config WaitConfig) *QueryWaiter {
	// Set default progress output to stderr if not specified
	if config.ProgressOut == nil {
		config.ProgressOut = os.Stderr
	}
	return &QueryWaiter{
		executor: executor,
		config:   config,
	}
}

// Wait executes the wait operation
func (w *QueryWaiter) Wait(ctx context.Context) (*Result, error) {
	startTime := time.Now()

	// Apply timeout to context
	if w.config.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, w.config.Timeout)
		defer cancel()
	}

	// Print initial message (unless quiet)
	if !w.config.Quiet {
		fmt.Fprintf(w.config.ProgressOut, "Waiting for condition: %s\n", w.config.Condition.String())
		if w.config.Verbose {
			fmt.Fprintf(w.config.ProgressOut, "Query: %s\n", w.config.Query)
			timeoutStr := "none"
			if w.config.Timeout > 0 {
				timeoutStr = w.config.Timeout.String()
			}
			attemptsStr := "unlimited"
			if w.config.MaxAttempts > 0 {
				attemptsStr = fmt.Sprintf("%d", w.config.MaxAttempts)
			}
			fmt.Fprintf(w.config.ProgressOut, "Timeout: %s, Max attempts: %s\n", timeoutStr, attemptsStr)
			fmt.Fprintln(w.config.ProgressOut)
		}
	}

	// Initial delay if configured
	if w.config.Backoff.InitialDelay > 0 {
		if w.config.Verbose {
			fmt.Fprintf(w.config.ProgressOut, "Initial delay: %s\n", w.config.Backoff.InitialDelay)
		}
		select {
		case <-time.After(w.config.Backoff.InitialDelay):
		case <-ctx.Done():
			// The same failure as a timeout that ends during an attempt, and
			// the same exit code: the timeout covers the initial delay too.
			elapsed := time.Since(startTime)
			if !w.config.Quiet {
				fmt.Fprintf(w.config.ProgressOut, "\nTimeout reached during initial delay\n")
				fmt.Fprintf(w.config.ProgressOut, "Elapsed: %s\n", elapsed.Round(100*time.Millisecond))
			}
			return &Result{
				Success:       false,
				Attempts:      0,
				Elapsed:       elapsed,
				FailureReason: FailureTimeout,
			}, ctx.Err()
		}
	}

	attempt := 0
	lastPartial := "" // truncation cause of the last completed attempt
	for {
		// Check max attempts
		if w.config.MaxAttempts > 0 && attempt >= w.config.MaxAttempts {
			elapsed := time.Since(startTime)
			if !w.config.Quiet {
				fmt.Fprintf(w.config.ProgressOut, "\nMax attempts (%d) exceeded\n", w.config.MaxAttempts)
				w.printPartialNote(lastPartial)
				fmt.Fprintf(w.config.ProgressOut, "Elapsed: %s\n", elapsed.Round(100*time.Millisecond))
			}
			return &Result{
				Success:       false,
				Attempts:      attempt,
				Elapsed:       elapsed,
				FailureReason: FailureMaxAttempts,
				PartialCause:  lastPartial,
			}, nil
		}

		attemptStartTime := time.Now()

		// Show attempt number (unless quiet)
		attemptsDisplay := "∞"
		if w.config.MaxAttempts > 0 {
			attemptsDisplay = fmt.Sprintf("%d", w.config.MaxAttempts)
		}

		if w.config.Verbose {
			fmt.Fprintf(w.config.ProgressOut, "Attempt %d/%s at %s\n",
				attempt+1, attemptsDisplay, attemptStartTime.Format(time.RFC3339))
		}

		// Execute query
		// Bound to ctx, so the --timeout deadline (or an embedding caller going
		// away) cancels the in-flight query instead of only the next attempt.
		result, err := w.executor.ExecuteQueryWithContext(ctx, w.config.Query, w.config.QueryOptions)
		if err != nil {
			// Query execution error - retry unless context cancelled
			if ctx.Err() != nil {
				elapsed := time.Since(startTime)
				w.printTimeout(lastPartial, elapsed)
				return &Result{
					Success:       false,
					Attempts:      attempt + 1,
					Elapsed:       elapsed,
					FailureReason: FailureTimeout,
					PartialCause:  lastPartial,
				}, ctx.Err()
			}

			// Permanent query errors (e.g. a malformed DQL query) can never
			// succeed, so retrying with backoff is pointless — fail fast.
			if isPermanentQueryError(err) {
				elapsed := time.Since(startTime)
				if !w.config.Quiet {
					fmt.Fprintf(w.config.ProgressOut, "\nQuery error (not retryable): %s\n", httpclient.ErrorText(err))
					fmt.Fprintf(w.config.ProgressOut, "Elapsed: %s\n", elapsed.Round(100*time.Millisecond))
				}
				return &Result{
					Success:       false,
					Attempts:      attempt + 1,
					Elapsed:       elapsed,
					FailureReason: FailureQueryError,
				}, nil
			}

			// Transient error - log and retry
			if w.config.Verbose {
				fmt.Fprintf(w.config.ProgressOut, "  Query error: %v (will retry)\n", err)
			}
		} else {
			// Extract records
			records := result.Records
			if result.Result != nil && len(result.Result.Records) > 0 {
				records = result.Result.Records
			}
			recordCount := int64(len(records))

			queryDuration := time.Since(attemptStartTime)
			if w.config.Verbose {
				fmt.Fprintf(w.config.ProgressOut, "  Query executed in %s\n", queryDuration.Round(time.Millisecond))
				fmt.Fprintf(w.config.ProgressOut, "  Result: %d record(s)\n", recordCount)
			}

			// A result that a limit cut short holds only part of the records
			// the query matches, so its count is a lower bound. It settles a
			// condition only if every larger count would meet it too (any,
			// count-gte, count-gt); for none or an upper bound, the rows the
			// scan never read could contradict it, so the attempt is retried.
			cause := partialCause(result)
			lastPartial = cause
			if cause != "" && w.config.Verbose {
				fmt.Fprintf(w.config.ProgressOut, "  Result is partial: %s\n", DescribePartialCause(cause))
			}
			conclusive := cause == "" || w.config.Condition.HoldsForLowerBound()

			// Evaluate condition
			if conclusive && w.config.Condition.Evaluate(recordCount) {
				elapsed := time.Since(startTime)
				if !w.config.Quiet {
					if w.config.Verbose {
						fmt.Fprintf(w.config.ProgressOut, "  Condition met!\n\n")
					}
					recordStr := "records"
					if recordCount == 1 {
						recordStr = "record"
					}
					fmt.Fprintf(w.config.ProgressOut, "Success! Condition '%s' satisfied after %d attempt(s)\n",
						w.config.Condition.String(), attempt+1)
					fmt.Fprintf(w.config.ProgressOut, "Found %d %s in %s\n",
						recordCount, recordStr, elapsed.Round(100*time.Millisecond))
				}
				return &Result{
					Success:     true,
					Attempts:    attempt + 1,
					Elapsed:     elapsed,
					RecordCount: recordCount,
					Records:     records,
				}, nil
			}

			// Condition not met - continue retrying
			if w.config.Verbose {
				if !conclusive {
					fmt.Fprintf(w.config.ProgressOut, "  Not conclusive: the result is partial")
				} else {
					fmt.Fprintf(w.config.ProgressOut, "  Condition not met")
				}
			} else if !w.config.Quiet {
				recordStr := "records"
				if recordCount == 1 {
					recordStr = "record"
				}
				fmt.Fprintf(w.config.ProgressOut, "Attempt %d/%s: %d %s found",
					attempt+1, attemptsDisplay, recordCount, recordStr)
				if cause != "" {
					fmt.Fprintf(w.config.ProgressOut, " (partial: %s)", DescribePartialCause(cause))
				}
			}
		}

		// Calculate next interval
		interval := CalculateNextInterval(attempt, w.config.Backoff)

		if !w.config.Quiet {
			fmt.Fprintf(w.config.ProgressOut, ", retrying in %s...\n", interval.Round(100*time.Millisecond))
		}
		if w.config.Verbose {
			fmt.Fprintln(w.config.ProgressOut)
		}

		// Wait for next attempt
		select {
		case <-time.After(interval):
			// Continue to next attempt
		case <-ctx.Done():
			elapsed := time.Since(startTime)
			w.printTimeout(lastPartial, elapsed)
			return &Result{
				Success:       false,
				Attempts:      attempt + 1,
				Elapsed:       elapsed,
				FailureReason: FailureTimeout,
				PartialCause:  lastPartial,
			}, ctx.Err()
		}

		attempt++
	}
}

// printTimeout reports a timeout that ended the wait, during an attempt or
// between attempts, with the partial-result note when the last attempt's
// result was cut short.
func (w *QueryWaiter) printTimeout(lastPartial string, elapsed time.Duration) {
	if w.config.Quiet {
		return
	}
	fmt.Fprintf(w.config.ProgressOut, "\nTimeout reached\n")
	w.printPartialNote(lastPartial)
	fmt.Fprintf(w.config.ProgressOut, "Elapsed: %s\n", elapsed.Round(100*time.Millisecond))
}

// printPartialNote explains, on a failed wait, that the last attempt's result
// was cut short and so could not settle the condition.
func (w *QueryWaiter) printPartialNote(cause string) {
	if cause == "" {
		return
	}
	fmt.Fprintf(w.config.ProgressOut, "Last result was partial (%s); its count could not settle '%s'. %s\n",
		DescribePartialCause(cause), w.config.Condition.String(), PartialRemedy(cause))
}

// PartialRemedy names what lets the query read its whole timeframe.
func PartialRemedy(cause string) string {
	switch cause {
	case exec.PartialScanLimit:
		return "Narrow the timeframe or filters, or raise --default-scan-limit-gbytes."
	case exec.PartialResultLimit:
		return "Aggregate in DQL (| summarize count()), or raise --max-result-records / --max-result-bytes."
	case exec.PartialTimeout:
		return "Narrow the timeframe or filters, or raise --fetch-timeout-seconds."
	case exec.PartialConsumption:
		return "Narrow the timeframe or filters."
	}
	return ""
}

// isPermanentQueryError reports whether a query execution error is permanent —
// i.e. re-running the identical query cannot succeed. A structured DQL error
// with a 4xx status means the query or request itself is rejected (parse
// errors, unknown fields, invalid arguments), so retrying is futile. HTTP 408
// (request timeout) and 429 (too many requests) are the transient exceptions
// and remain retryable. Non-QueryError failures (network blips, 5xx) are
// treated as transient.
//
// A FAILED state is permanent for the same reason: the backend ran the query
// and it failed, so the identical query will fail again. The other state
// errors stay retryable on purpose — an expired result (HTTP 410) is fixed by
// exactly the re-run this waiter is about to do, a server-side cancellation
// says nothing about the query itself, and an unrecognized state that outlived
// the poll deadline may still be running on the backend.
func isPermanentQueryError(err error) bool {
	var stateErr *exec.QueryStateError
	if errors.As(err, &stateErr) {
		return stateErr.State == sdkquery.StateFailed && !stateErr.TimedOut
	}

	var qErr *exec.QueryError
	if !errors.As(err, &qErr) {
		return false
	}
	switch qErr.StatusCode {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	}
	return qErr.StatusCode >= 400 && qErr.StatusCode < 500
}

// PrintResults prints the query results if output format is specified
func (w *QueryWaiter) PrintResults(result *Result) error {
	if w.config.OutputFormat == "" || result.Records == nil {
		return nil
	}

	printer := output.NewPrinterWithOpts(output.PrinterOptions{Format: w.config.OutputFormat, Writer: w.config.Out})
	if w.config.OutputFormat == "table" {
		if len(result.Records) == 0 {
			return nil
		}
		return printer.PrintList(result.Records)
	}

	// For JSON/YAML, wrap in records object
	return printer.Print(map[string]any{"records": result.Records})
}
