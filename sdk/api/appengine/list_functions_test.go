package appengine

import (
	"context"
	"net/http"
	"testing"
)

// TestListFunctions_OrderIsStable: an app's functions come out by name, the
// same on every call, so a page of the list can be continued from where it
// ended. The manifest holds them as a JSON object, which has no order.
func TestListFunctions_OrderIsStable(t *testing.T) {
	h := newActionServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"apps":[{"id":"my.app","name":"My app",
			"resourceStatus":{"subResourceTypes":["FUNCTIONS"]},
			"manifest":{"functions":{"zeta":{},"alpha":{},"mu":{},"beta":{},"omega":{},"kappa":{}}}}]}`))
	})
	want := []string{"alpha", "beta", "kappa", "mu", "omega", "zeta"}
	for range 20 {
		fns, err := h.ListFunctions(context.Background(), "")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range fns {
			got = append(got, f.FunctionName)
		}
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	}
}
