package apply

import (
	"net/http"
	"strings"
	"testing"
)

// TestApplySettings_AdminAccess pins #873: `apply --admin-access` on a settings
// object must send adminAccess=true on the existence check as well as on the
// update, in the real run and the dry run alike. Without it on the GET, an
// object owned by someone else is a 403 or reads as missing before the PUT is
// reached.
func TestApplySettings_AdminAccess(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		seen := map[string]string{}
		srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
			settingsDryRunObjectPrefix: func(w http.ResponseWriter, r *http.Request) {
				seen[r.Method] = r.URL.Query().Get("adminAccess")
				if strings.TrimPrefix(r.URL.Path, settingsDryRunObjectPrefix) != "obj-873" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPut {
					w.WriteHeader(http.StatusOK)
					w.Write([]byte(`{"code":200,"objectId":"obj-873"}`))
					return
				}
				w.Write([]byte(`{"objectId":"obj-873","schemaId":"builtin:synthetic.schema","schemaVersion":"1","scope":"environment","summary":"Pipeline","value":{"name":"Pipeline"}}`))
			},
			"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			},
		})

		_, err := NewApplier(c).Apply(
			[]byte(`{"objectId":"obj-873","schemaId":"builtin:synthetic.schema","scope":"environment","value":{"name":"Pipeline"}}`),
			ApplyOptions{AdminAccess: true, DryRun: dryRun},
		)
		srv.Close()
		if err != nil {
			t.Fatalf("dryRun=%v: Apply: %v", dryRun, err)
		}

		methods := []string{http.MethodGet, http.MethodPut}
		if dryRun {
			methods = []string{http.MethodGet}
			if _, put := seen[http.MethodPut]; put {
				t.Errorf("dry run sent a PUT")
			}
		}
		for _, method := range methods {
			if seen[method] != "true" {
				t.Errorf("dryRun=%v: %s adminAccess = %q, want \"true\"", dryRun, method, seen[method])
			}
		}
	}
}
