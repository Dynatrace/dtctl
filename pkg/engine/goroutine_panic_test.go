package engine_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/Dynatrace/dtctl/pkg/engine"
)

// activeVersionPanicTransport answers the extension listing in memory and
// panics on the active-version lookup that `get extensions` runs on goroutines
// of its own, the way a bug in a response handler would.
type activeVersionPanicTransport struct {
	panics atomic.Int32
}

func (rt *activeVersionPanicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/environment-configuration") {
		rt.panics.Add(1)
		panic("active-version lookup exploded")
	}
	body := `{"items":[{"extensionName":"com.example.one","version":"1.0.0"},{"extensionName":"com.example.two","version":"2.0.0"}],"totalCount":2}`
	if !strings.HasPrefix(req.URL.Path, "/platform/extensions/") {
		body = `{"buckets":[{"bucketName":"after_the_panic","table":"logs","status":"active","retentionDays":35,"version":1,"updatable":true}]}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

// TestConcurrent_PanicInACommandsGoroutineFailsOnlyThatCommand: a concurrent
// engine serves many tenants in one process, and a panic that no recover on
// its own goroutine stops ends that process, with every tenant's in-flight
// command. The invocation goroutine recovers its own; this covers the
// goroutines a command starts. Without the recover the test binary dies here.
//
// The panic comes back to the command as an error, so it fails the command
// through the usual error handling: in agent mode the caller gets an error
// envelope, and the host's tracer records the invocation's span as failed.
func TestConcurrent_PanicInACommandsGoroutineFailsOnlyThatCommand(t *testing.T) {
	recorder, _, _ := installHostTelemetry(t)

	for _, tc := range []struct {
		name, command string
		agent         bool
	}{
		{name: "plain", command: "get extensions --plain"},
		{name: "agent", command: "get extensions --agent", agent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder.Reset()
			rt := &activeVersionPanicTransport{}
			eng := engine.New(engine.DefaultLimits(), engine.WithConcurrentExecution(2), engine.WithTransport(rt))

			res, err := eng.Execute(context.Background(), engine.Request{
				Command:        tc.command,
				EnvironmentURL: "https://tenant.example.invalid",
				Token:          "tenant-token",
			})
			require.NoError(t, err)
			require.Positive(t, rt.panics.Load(), "the active-version lookup must have run, and panicked")
			require.NotZero(t, res.ExitCode, "a panic must fail the command, not print a partial listing; stdout: %s", res.Stdout)
			require.NotContains(t, string(res.Stdout), "com.example.one", "a failed command prints no listing")

			if tc.agent {
				var env engine.Envelope
				require.NoError(t, json.Unmarshal(res.Stdout, &env), "agent mode must still print an envelope; stdout: %s stderr: %s", res.Stdout, res.Stderr)
				require.False(t, env.OK)
				require.NotNil(t, env.Error)
				require.Contains(t, env.Error.Message, "active-version lookup exploded")
			} else {
				out := string(res.Stdout) + string(res.Stderr)
				require.Contains(t, out, "panic in a goroutine of the command: active-version lookup exploded",
					"the caller gets the command's own error report")
				require.NotContains(t, out, "internal error",
					"the panic must be reported as the command's error, not by the invocation's last-resort recovery")
			}

			var invocation sdktrace.ReadOnlySpan
			for _, s := range recorder.Ended() {
				if s.Name() == "dtctl get extensions" {
					invocation = s
				}
			}
			require.NotNil(t, invocation, "the host's tracer recorded no invocation span")
			require.Equal(t, codes.Error, invocation.Status().Code, "the invocation's span must be marked failed")

			// The engine, its slots and its process carry on.
			res, err = eng.Execute(context.Background(), engine.Request{
				Command:        "get buckets --plain",
				EnvironmentURL: "https://tenant.example.invalid",
				Token:          "tenant-token",
			})
			require.NoError(t, err)
			require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)
			require.Contains(t, string(res.Stdout), "after_the_panic")
		})
	}
}
