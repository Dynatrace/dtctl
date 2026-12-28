package cmd

import (
	"context"
	"encoding/json"
	"testing"
)

const testIntentURL = "https://example.apps.dynatrace.com/ui/intent/dynatrace.notebooks/view-query#%7B%7D"

func TestPrintIntentURL_PlainIsTheBareURL(t *testing.T) {
	withAgentMode(t, false)
	got := captureStdout(t, func() {
		if err := printIntentURL(context.Background(), testIntentURL); err != nil {
			t.Fatalf("printIntentURL: %v", err)
		}
	})
	if got != testIntentURL+"\n" {
		t.Errorf("got %q, want the URL on one line", got)
	}
}

// In agent mode the URL used to be printed bare, followed by the fallback
// envelope with a null result: stdout was two documents and the envelope
// carried no URL.
func TestPrintIntentURL_AgentModePutsTheURLInTheEnvelope(t *testing.T) {
	withAgentMode(t, true)
	got := captureStdout(t, func() {
		if err := printIntentURL(context.Background(), testIntentURL); err != nil {
			t.Fatalf("printIntentURL: %v", err)
		}
	})
	var env struct {
		OK      bool              `json:"ok"`
		Result  map[string]string `json:"result"`
		Context struct {
			Verb     string `json:"verb"`
			Resource string `json:"resource"`
		} `json:"context"`
	}
	if err := json.Unmarshal([]byte(got), &env); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	if !env.OK || env.Result["url"] != testIntentURL {
		t.Errorf("envelope does not carry the URL: %s", got)
	}
	if env.Context.Verb != "open" || env.Context.Resource != "intent" {
		t.Errorf("context = %+v, want verb open, resource intent", env.Context)
	}
}
