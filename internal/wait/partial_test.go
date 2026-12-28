package wait

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/exec"
)

// scanLimitedResponse is a finished query with the given records whose scan
// the scan limit stopped early.
func scanLimitedResponse(records []map[string]interface{}) exec.DQLQueryResponse {
	return exec.DQLQueryResponse{
		State: "SUCCEEDED",
		Result: &exec.DQLResult{
			Records: records,
			Metadata: &exec.DQLMetadata{Grail: &exec.GrailMetadata{Notifications: []exec.QueryNotification{{
				Severity:         "WARNING",
				NotificationType: "SCAN_LIMIT_GBYTES",
				Message:          "Your execution was stopped after 500 gigabytes of data were scanned.",
			}}}},
		},
	}
}

func serveResponse(resp exec.DQLQueryResponse) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func fastConfig(cond Condition, out *bytes.Buffer) WaitConfig {
	return WaitConfig{
		Query:       "fetch logs",
		Condition:   cond,
		MaxAttempts: 2,
		ProgressOut: out,
		Backoff:     BackoffConfig{MinInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 2},
	}
}

// TestWait_ScanLimitedResultDoesNotSatisfyUpperBounds: a result the scan limit
// cut short gives only a lower bound on the count, so it must not satisfy none
// or an upper-bound/exact condition (#817). The waiter retries and its failure
// output names the cap.
func TestWait_ScanLimitedResultDoesNotSatisfyUpperBounds(t *testing.T) {
	for _, spec := range []string{"none", "count=0", "count-lte=0", "count-lt=1"} {
		t.Run(spec, func(t *testing.T) {
			executor, cleanup := newWaiterTestExecutor(t, serveResponse(scanLimitedResponse(nil)))
			defer cleanup()
			cond, err := ParseCondition(spec)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			result, err := NewQueryWaiter(executor, fastConfig(cond, &out)).Wait(context.Background())
			if err != nil {
				t.Fatalf("Wait() error = %v", err)
			}
			if result.Success {
				t.Fatalf("a scan-limited empty result satisfied %q", spec)
			}
			if result.FailureReason != FailureMaxAttempts || result.Attempts != 2 {
				t.Errorf("FailureReason = %q after %d attempts, want %q after 2", result.FailureReason, result.Attempts, FailureMaxAttempts)
			}
			if result.PartialCause != exec.PartialScanLimit {
				t.Errorf("PartialCause = %q, want %q", result.PartialCause, exec.PartialScanLimit)
			}
			for _, want := range []string{"partial: the scan limit stopped the scan early", "Last result was partial", "--default-scan-limit-gbytes"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("progress output lacks %q:\n%s", want, out.String())
				}
			}
		})
	}
}

// TestWait_ScanLimitedResultSatisfiesLowerBounds: the rows a capped scan did
// find are real, so any, count-gte and count-gt are settled by them.
func TestWait_ScanLimitedResultSatisfiesLowerBounds(t *testing.T) {
	records := []map[string]interface{}{{"a": 1}, {"a": 2}}
	for _, spec := range []string{"any", "count-gte=2", "count-gt=1"} {
		t.Run(spec, func(t *testing.T) {
			executor, cleanup := newWaiterTestExecutor(t, serveResponse(scanLimitedResponse(records)))
			defer cleanup()
			cond, err := ParseCondition(spec)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			result, err := NewQueryWaiter(executor, fastConfig(cond, &out)).Wait(context.Background())
			if err != nil {
				t.Fatalf("Wait() error = %v", err)
			}
			if !result.Success || result.Attempts != 1 {
				t.Errorf("Success = %v after %d attempts, want success on the first", result.Success, result.Attempts)
			}
		})
	}
}

// TestWait_TimeoutDuringInitialDelay: a timeout that ends during the initial
// delay is the same failure as any other timeout (#828), so the command maps
// it to the same exit code.
func TestWait_TimeoutDuringInitialDelay(t *testing.T) {
	executor, cleanup := newWaiterTestExecutor(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no query should run during the initial delay, got %s", r.URL.Path)
	})
	defer cleanup()

	var out bytes.Buffer
	config := WaitConfig{
		Query:       "fetch logs",
		Condition:   Condition{Type: ConditionTypeAny, Operator: OpGreater, Value: 0},
		Timeout:     20 * time.Millisecond,
		ProgressOut: &out,
		Backoff:     BackoffConfig{InitialDelay: time.Second, MinInterval: time.Millisecond, MaxInterval: time.Millisecond, Multiplier: 2},
	}
	result, err := NewQueryWaiter(executor, config).Wait(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if result.FailureReason != FailureTimeout {
		t.Errorf("FailureReason = %q, want %q", result.FailureReason, FailureTimeout)
	}
	if !strings.Contains(out.String(), "Timeout reached") {
		t.Errorf("progress output lacks the timeout notice:\n%s", out.String())
	}
}

// TestWait_TimeoutDuringAttemptReportsIt: a timeout that ends while an attempt
// is in flight prints the same notice as any other timeout, with the note that
// the previous result was partial.
func TestWait_TimeoutDuringAttemptReportsIt(t *testing.T) {
	var executes atomic.Int32
	release := make(chan struct{})
	executor, cleanup := newWaiterTestExecutor(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "query:execute"):
			if executes.Add(1) == 1 {
				serveResponse(scanLimitedResponse(nil))(w, r)
				return
			}
			// The second attempt keeps running; its poll stalls until the
			// timeout cancels it.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"state":"RUNNING","requestToken":"tok"}`))
		case strings.HasSuffix(r.URL.Path, "query:poll"):
			select {
			case <-r.Context().Done():
			case <-release:
			}
		default:
			w.WriteHeader(http.StatusOK) // the best-effort query:cancel
		}
	})
	defer cleanup()
	defer close(release) // runs before cleanup, so Close never waits on a stalled handler

	var out bytes.Buffer
	config := fastConfig(Condition{Type: ConditionTypeNone, Operator: OpEqual, Value: 0}, &out)
	config.MaxAttempts = 0
	config.Timeout = 300 * time.Millisecond
	result, err := NewQueryWaiter(executor, config).Wait(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if result.FailureReason != FailureTimeout || result.PartialCause != exec.PartialScanLimit {
		t.Errorf("result = %+v, want a timeout after a scan-limited attempt", result)
	}
	for _, want := range []string{"Timeout reached", "Last result was partial", "Elapsed:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("progress output lacks %q:\n%s", want, out.String())
		}
	}
}
