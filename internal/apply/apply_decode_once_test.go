package apply

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/safety"
)

// documentServer answers the documents API for an existing document "dash-1"
// owned by owner, and counts the lookups of the current user, who is "user-1"
// unless userStatus refuses the lookup.
func documentServer(t *testing.T, owner string, userStatus int, lookups *atomic.Int32) *Applier {
	t.Helper()
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) {
			lookups.Add(1)
			if userStatus != http.StatusOK {
				w.WriteHeader(userStatus)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"userId":"user-1","userName":"u","emailAddress":"u@example.invalid"}`))
		},
		"/platform/document/v1/documents/dash-1/metadata": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "dash-1", "name": "Dash", "type": "dashboard", "version": 3, "owner": owner,
			})
		},
		"/platform/document/v1/documents/dash-1": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "dash-1", "name": "Dash", "type": "dashboard", "version": 4, "owner": owner,
			})
		},
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			boundary := "resp-boundary"
			w.Header().Set("Content-Type", fmt.Sprintf("multipart/form-data; boundary=%s", boundary))
			fmt.Fprintf(w,
				"--%s\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n{\"id\":\"dash-new\",\"name\":\"New\",\"type\":\"dashboard\",\"version\":1}\r\n--%s--\r\n",
				boundary, boundary)
		},
	})
	t.Cleanup(srv.Close)
	return NewApplier(c)
}

// The current user is looked up for an ownership check, and only then: a dry
// run and a create send no lookup, while an update sends one and reaches the
// verdict a lookup made up front gave.
func TestApplyLooksUpTheUserOnlyToCheckOwnership(t *testing.T) {
	const (
		update = `{"id":"dash-1","type":"dashboard","name":"Dash","content":{"tiles":[],"version":19}}`
		create = `{"type":"dashboard","name":"New","content":{"tiles":[],"version":19}}`
	)
	for name, tc := range map[string]struct {
		payload     string
		dryRun      bool
		level       config.SafetyLevel
		owner       string
		userStatus  int
		wantLookups int32
		wantErr     string
	}{
		"dry run of an update": {
			payload: update, dryRun: true, level: config.SafetyLevelReadWriteMine,
			owner: "user-2", userStatus: http.StatusOK, wantLookups: 0,
		},
		"create": {
			payload: create, level: config.SafetyLevelReadWriteMine,
			userStatus: http.StatusOK, wantLookups: 0,
		},
		"update of one's own document": {
			payload: update, level: config.SafetyLevelReadWriteMine,
			owner: "user-1", userStatus: http.StatusOK, wantLookups: 1,
		},
		"update of another user's document": {
			payload: update, level: config.SafetyLevelReadWriteMine,
			owner: "user-2", userStatus: http.StatusOK, wantLookups: 1,
			wantErr: "does not allow modifying resources owned by others",
		},
		"update of another user's document where all may be changed": {
			payload: update, level: config.SafetyLevelReadWriteAll,
			owner: "user-2", userStatus: http.StatusOK, wantLookups: 1,
		},
		"update when the user cannot be looked up": {
			payload: update, level: config.SafetyLevelReadWriteMine,
			owner: "user-1", userStatus: http.StatusUnauthorized, wantLookups: 1,
			wantErr: "requires ownership verification",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var lookups atomic.Int32
			a := documentServer(t, tc.owner, tc.userStatus, &lookups).
				WithSafetyChecker(safety.NewChecker("test", &config.Context{SafetyLevel: tc.level}))

			_, err := a.Apply([]byte(tc.payload), ApplyOptions{DryRun: tc.dryRun})
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("Apply() error = %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("Apply() error = %v, want one containing %q", err, tc.wantErr)
			}
			if got := lookups.Load(); got != tc.wantLookups {
				t.Errorf("user lookups = %d, want %d", got, tc.wantLookups)
			}
		})
	}
}

// An applier that applies several files looks the user up once.
func TestApplyLooksUpTheUserOnce(t *testing.T) {
	var lookups atomic.Int32
	a := documentServer(t, "user-1", http.StatusOK, &lookups)
	for range 3 {
		if _, err := a.Apply([]byte(`{"id":"dash-1","type":"dashboard","name":"Dash","content":{"tiles":[],"version":19}}`), ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
	}
	if got := lookups.Load(); got != 1 {
		t.Errorf("user lookups = %d, want 1", got)
	}
}

// A dry run counts and validates a document's content from its decoded form,
// rather than extracting the content's bytes and decoding those again. It
// must report what the bytes give.
func TestDocumentDryRunReportsWhatTheContentsBytesGive(t *testing.T) {
	for name, payload := range map[string]string{
		"dashboard":                   `{"id":"dash-1","type":"dashboard","name":"D","content":{"version":19,"tiles":[{"type":"markdown"},{"type":"data"}]}}`,
		"dashboard with tiles by key": `{"id":"dash-1","type":"dashboard","name":"D","content":{"version":19,"tiles":{"0":{},"1":{}}}}`,
		"dashboard without a version": `{"id":"dash-1","type":"dashboard","name":"D","content":{"tiles":[{}]}}`,
		"dashboard as direct content": `{"id":"dash-1","type":"dashboard","name":"D","tiles":[{},{},{}],"version":19}`,
		"double-nested dashboard":     `{"id":"dash-1","type":"dashboard","name":"D","content":{"content":{"tiles":[{}],"version":19}}}`,
		"dashboard without content":   `{"id":"dash-1","type":"dashboard","name":"D"}`,
		"repeated content key":        `{"id":"dash-1","type":"dashboard","name":"D","content":{"tiles":[{}]},"content":{"tiles":[{},{}],"version":19}}`,
		"notebook":                    `{"id":"dash-1","type":"notebook","name":"N","content":{"sections":[{"id":"s1"},{"id":"s2"}]}}`,
		"notebook as direct content":  `{"id":"dash-1","type":"notebook","name":"N","sections":[{"id":"s1"}]}`,
		"notebook without sections":   `{"id":"dash-1","type":"notebook","name":"N","content":{}}`,
		"another document type":       `{"id":"dash-1","type":"launchpad","name":"L","content":{"blocks":[1,2]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var doc map[string]interface{}
			if err := json.Unmarshal([]byte(payload), &doc); err != nil {
				t.Fatal(err)
			}
			docType, _ := doc["type"].(string)
			want, err := ExtractDocumentPayload([]byte(payload), doc, docType)
			if err != nil {
				t.Fatal(err)
			}
			contentData, wantWarnings := want.Content, want.Warnings
			wantCount := countDocumentItems(contentData, docType)

			var lookups atomic.Int32
			results, err := documentServer(t, "user-1", http.StatusOK, &lookups).
				Apply([]byte(payload), ApplyOptions{DryRun: true})
			if err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			res, ok := results[0].(*DryRunResult)
			if !ok {
				t.Fatalf("result is %T, want *DryRunResult", results[0])
			}
			if res.ItemCount != wantCount {
				t.Errorf("item count = %d, want %d", res.ItemCount, wantCount)
			}
			if !reflect.DeepEqual(res.ValidationWarns, wantWarnings) {
				t.Errorf("warnings = %q, want %q", res.ValidationWarns, wantWarnings)
			}
		})
	}
}

// Detection's object serves the handler of the very bytes it decoded only:
// bytes rewritten by --id, or equal bytes elsewhere, are decoded afresh.
func TestDetectionsObjectServesTheSameBytesOnly(t *testing.T) {
	var lookups atomic.Int32
	results, err := documentServer(t, "user-1", http.StatusOK, &lookups).Apply(
		[]byte(`{"id":"dash-old","type":"dashboard","name":"D","content":{"tiles":[],"version":19}}`),
		ApplyOptions{DryRun: true, OverrideID: "dash-1"})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if res := results[0].(*DryRunResult); res.ID != "dash-1" || res.Action != ActionUpdated {
		t.Errorf("dry run with --id = %q %q, want an update of dash-1", res.Action, res.ID)
	}

	data := []byte(`{"type":"dashboard","name":"D"}`)
	det := detected{data: data, doc: map[string]interface{}{"kept": true}}
	if got, _ := det.object(data); got["kept"] != true {
		t.Error("the bytes detection decoded were decoded again")
	}
	if got, _ := det.object([]byte(`{"type":"dashboard","name":"D"}`)); got["kept"] != nil || got["name"] != "D" {
		t.Errorf("an equal copy of the bytes got %v, want a fresh decode", got)
	}
	if got, _ := (detected{}).object(data); got["name"] != "D" {
		t.Errorf("without detection's object, got %v, want a fresh decode", got)
	}
}

// Apply keeps nothing of one call on the Applier, so calls on one Applier may
// overlap: each gets its own file's result.
func TestApplyCallsOnOneApplierMayOverlap(t *testing.T) {
	var lookups atomic.Int32
	a := documentServer(t, "user-1", http.StatusOK, &lookups)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			name := fmt.Sprintf("dashboard-%d", i)
			payload := fmt.Sprintf(`{"id":"dash-1","type":"dashboard","name":%q,"content":{"tiles":[%s],"version":19}}`,
				name, strings.TrimSuffix(strings.Repeat("{},", i), ","))
			results, err := a.Apply([]byte(payload), ApplyOptions{DryRun: true})
			if err != nil {
				t.Errorf("Apply(%s) error = %v", name, err)
				return
			}
			if res := results[0].(*DryRunResult); res.Name != name || res.ItemCount != i {
				t.Errorf("Apply(%s) = %q with %d items, want %d", name, res.Name, res.ItemCount, i)
			}
		})
	}
	wg.Wait()
}
