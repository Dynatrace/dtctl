package exec

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/output"
)

// A spilled query that ran with filter segments must record in its sidecar the
// segments Grail received, on the buffered and the streamed spill path alike;
// without them the recorded query reads other rows (#830).
func TestE2E_SpillSidecarRecordsTheSegmentsGrailReceived(t *testing.T) {
	segments := []FilterSegmentRef{
		{ID: "seg-a"},
		{ID: "seg-b", Variables: []FilterSegmentVariable{{Name: "host", Values: []string{"HOST-1", "HOST-2"}}}},
	}
	for _, tc := range []struct {
		name     string
		format   string // the jsonl spill streams, the json spill is buffered
		streamed bool
	}{
		{"buffered", "json", false},
		{"streamed", "jsonl", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent map[string]json.RawMessage
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(body, &sent); err != nil {
					t.Errorf("request body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(DQLQueryResponse{State: "SUCCEEDED", Result: &DQLResult{Records: manyRecords(50)}})
			}))
			t.Cleanup(srv.Close)
			c, err := client.NewForTesting(srv.URL, "test-token")
			if err != nil {
				t.Fatal(err)
			}

			out := runAndCapture(t, func() error {
				return NewDQLExecutor(c).ExecuteWithOptions("fetch logs", DQLExecuteOptions{
					OutputFormat: "json",
					AgentMode:    true,
					Segments:     segments,
					Spill:        SpillOptions{Mode: SpillAlways, Threshold: 200, Dir: t.TempDir(), Format: tc.format},
				})
			})
			var env struct {
				Result struct {
					Kind string `json:"kind"`
					Path string `json:"path"`
				} `json:"result"`
				Context struct {
					Streamed bool `json:"streamed"`
				} `json:"context"`
			}
			if err := json.Unmarshal([]byte(out), &env); err != nil {
				t.Fatalf("stdout is not one envelope: %v\n%s", err, out)
			}
			if env.Result.Kind != output.KindResultFile || env.Context.Streamed != tc.streamed {
				t.Fatalf("kind=%q streamed=%v, want %q streamed=%v", env.Result.Kind, env.Context.Streamed, output.KindResultFile, tc.streamed)
			}

			data, err := os.ReadFile(output.SidecarPathFor(env.Result.Path))
			if err != nil {
				t.Fatal(err)
			}
			var sidecar map[string]json.RawMessage
			if err := json.Unmarshal(data, &sidecar); err != nil {
				t.Fatal(err)
			}

			var got, want interface{}
			if err := json.Unmarshal(sidecar["segments"], &got); err != nil || got == nil {
				t.Fatalf("sidecar segments = %s (err %v), want the request's filterSegments\n%s", sidecar["segments"], err, data)
			}
			if err := json.Unmarshal(sent["filterSegments"], &want); err != nil || want == nil {
				t.Fatalf("request carried no filterSegments: %s", sent["filterSegments"])
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("sidecar segments = %s, want what Grail received: %s", sidecar["segments"], sent["filterSegments"])
			}
		})
	}
}
