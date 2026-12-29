package featuremanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/client"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// An empty key must not match a listed key whose shape gives no public
// identifier: that would revoke a key the caller never named.
func TestDeleteSDKKey_EmptyArgumentDeletesNothing(t *testing.T) {
	list := sdkfm.SDKKeyList{Server: []sdkfm.SDKKeyDetails{
		{SDKKey: "dt01.server_us_Known00001." + testSDKKeySecret, Type: "server"},
		{SDKKey: "weird-" + testSDKKeySecret, Type: "server"},
	}}
	stage := sdkfm.ReleaseStageDetails{Key: "production", Name: "Production"}
	base := sdkfm.BasePath + "/projects/checkout/release-stages"
	var deletes []string
	mux := http.NewServeMux()
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.ReleaseStageList{Items: []sdkfm.ReleaseStageDetails{stage}})
	})
	mux.HandleFunc(base+"/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes = append(deletes, r.URL.String())
			w.WriteHeader(http.StatusNoContent)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, base+"/") {
		case "production/sdk-keys":
			_ = json.NewEncoder(w).Encode(list)
		case "production":
			_ = json.NewEncoder(w).Encode(stage)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := client.NewForTesting(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(c)
	for _, arg := range []string{"", "   "} {
		if _, err := h.DeleteSDKKey("checkout", "production", arg); err == nil {
			t.Errorf("DeleteSDKKey(%q): expected an error", arg)
		}
	}
	if len(deletes) != 0 {
		t.Fatalf("deleted %v", deletes)
	}
	// The odd key is still deletable when given whole.
	if _, err := h.DeleteSDKKey("checkout", "production", "weird-"+testSDKKeySecret); err != nil || len(deletes) != 1 {
		t.Fatalf("whole odd key: err = %v, deletes = %v", err, deletes)
	}
}
