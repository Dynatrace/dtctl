package output

import "testing"

func TestSummarizeSnapshotForTable(t *testing.T) {
	tests := []struct {
		name string
		rec  map[string]interface{}
		want string
	}{
		{
			name: "typical snapshot with frame and traceback",
			rec: map[string]interface{}{
				"parsed_snapshot": map[string]interface{}{
					"rookout": map[string]interface{}{
						"frame": map[string]interface{}{
							"filename": "App.java",
							"function": "main",
							"line":     42,
							"locals": map[string]interface{}{
								"x": 1, "y": 2, "z": 3,
							},
						},
						"traceback": []interface{}{"frame1", "frame2"},
					},
				},
			},
			want: "main() at App.java:42 | 3 locals, 2 frames",
		},
		{
			name: "no locals, no traceback",
			rec: map[string]interface{}{
				"parsed_snapshot": map[string]interface{}{
					"rookout": map[string]interface{}{
						"frame": map[string]interface{}{
							"filename": "App.java",
							"function": "run",
							"line":     10,
						},
					},
				},
			},
			want: "run() at App.java:10",
		},
		{
			name: "no parsed_snapshot — unchanged",
			rec: map[string]interface{}{
				"snapshot.id": "abc",
			},
			want: "", // no parsed_snapshot to summarize
		},
		{
			name: "unknown structure — fallback",
			rec: map[string]interface{}{
				"parsed_snapshot": map[string]interface{}{
					"custom": map[string]interface{}{
						"a": 1, "b": 2,
					},
				},
			},
			want: "<2 fields>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			records := []map[string]interface{}{tt.rec}
			summarized := SummarizeSnapshotForTable(records)
			if len(summarized) != 1 {
				t.Fatalf("expected 1 record, got %d", len(summarized))
			}
			result, ok := summarized[0]["parsed_snapshot"].(string)
			if tt.want == "" {
				if ok {
					t.Fatalf("expected no summary, got %q", result)
				}
				return
			}
			if !ok {
				t.Fatalf("expected string summary, got %T: %v", summarized[0]["parsed_snapshot"], summarized[0]["parsed_snapshot"])
			}
			if result != tt.want {
				t.Fatalf("summary = %q, want %q", result, tt.want)
			}
			// Verify input records are not mutated
			if orig, exists := records[0]["parsed_snapshot"]; exists {
				if _, isString := orig.(string); isString {
					t.Fatal("original record was mutated: parsed_snapshot should still be a map")
				}
			}
		})
	}
}
