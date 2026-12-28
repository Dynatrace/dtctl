package anomalydetector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

const objectsPath = "/platform/classic/environment-api/v2/settings/objects"

func newTestClient(t *testing.T, handler http.Handler) *httpclient.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := httpclient.New(srv.URL, httpclient.WithToken("dt0c01.test"))
	if err != nil {
		t.Fatalf("httpclient.New: %v", err)
	}
	return c
}

const detectorsPage = `{"items":[
 {"objectId":"b","schemaVersion":"1.0.1","value":{
   "title":"Zeta","enabled":false,"source":"dtctl","description":"second",
   "analyzer":{"name":"dt.statistics.ui.anomaly_detection.AutoAdaptiveAnomalyDetectionAnalyzer","input":[]},
   "eventTemplate":{"properties":[{"key":"event.type","value":"CUSTOM_ALERT"}]}}},
 {"objectId":"a","schemaVersion":"1.0.1","value":{
   "title":"Alpha","enabled":true,
   "analyzer":{"name":"dt.statistics.ui.anomaly_detection.StaticThresholdAnomalyDetectionAnalyzer",
     "input":[{"key":"threshold","value":90},{"key":"alertCondition","value":"ABOVE"}]},
   "eventTemplate":{"properties":[{"key":"event.name","value":"High CPU"},{"key":"event.type","value":"ERROR_EVENT"}]}}}
],"totalCount":2}`

func TestList(t *testing.T) {
	var schema, scope string
	h := NewHandler(newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != objectsPath {
			http.NotFound(w, r)
			return
		}
		schema, scope = r.URL.Query().Get("schemaIds"), r.URL.Query().Get("scopes")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(detectorsPage))
	})))

	got, err := h.List(context.Background(), ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if schema != SchemaID || scope != Scope {
		t.Errorf("query schemaIds=%q scopes=%q, want %q %q", schema, scope, SchemaID, Scope)
	}
	if len(got) != 2 || got[0].Title != "Alpha" || got[1].Title != "Zeta" {
		t.Fatalf("List = %+v, want Alpha then Zeta", got)
	}
	a := got[0]
	if a.ObjectID != "a" || !a.Enabled || a.EventType != "ERROR_EVENT" ||
		a.AnalyzerName != "dt.statistics.ui.anomaly_detection.StaticThresholdAnomalyDetectionAnalyzer" ||
		a.AnalyzerInput["threshold"] != "90" || a.AnalyzerInput["alertCondition"] != "ABOVE" || a.Value["title"] != "Alpha" {
		t.Errorf("Alpha decoded as %+v", a)
	}
	if z := got[1]; z.Enabled || z.Source != "dtctl" || z.Description != "second" || z.EventType != "CUSTOM_ALERT" {
		t.Errorf("Zeta decoded as %+v", z)
	}

	enabled := true
	got, err = h.List(context.Background(), ListOptions{Enabled: &enabled})
	if err != nil {
		t.Fatalf("List enabled: %v", err)
	}
	if len(got) != 1 || got[0].ObjectID != "a" {
		t.Errorf("List enabled = %+v, want only a", got)
	}
}

func TestListError(t *testing.T) {
	h := NewHandler(newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"code":403,"message":"missing settings:objects:read"}}`, http.StatusForbidden)
	})))
	if _, err := h.List(context.Background(), ListOptions{}); err == nil {
		t.Fatal("List succeeded on a 403")
	}
}

func TestGetRejectsOtherSchemas(t *testing.T) {
	h := NewHandler(newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"objectId":"x","schemaId":"builtin:alerting.profile","value":{}}`))
	})))
	if _, err := h.Get(context.Background(), "x"); err == nil {
		t.Fatal("Get accepted an object of another schema")
	}
}

func TestGet(t *testing.T) {
	h := NewHandler(newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != objectsPath+"/a" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"objectId":"a","schemaId":"builtin:davis.anomaly-detectors","schemaVersion":"1.0.1","value":{"title":"Alpha","enabled":true,"analyzer":{"name":"x","input":{"threshold":5}}}}`))
	})))
	d, err := h.Get(context.Background(), "a")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if d.Title != "Alpha" || !d.Enabled || d.SchemaVersion != "1.0.1" || d.AnalyzerInput["threshold"] != "5" {
		t.Errorf("Get = %+v", d)
	}
}
