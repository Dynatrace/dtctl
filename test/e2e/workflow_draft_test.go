//go:build integration
// +build integration

package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/resources/workflow"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
	"github.com/Dynatrace/dtctl/test/integration"
)

// TestWorkflowDraftLifecycle drives the draft commands through the real
// binary against a tenant. The unit tests mock the server; this pins the
// server behaviour they assume: a PUT to an unknown id creates an undeployed
// workflow (201), the live GET returns it, the first draft of a deployed
// workflow is a create, deleting the draft of an undeployed workflow deletes
// the workflow, and deploy makes the draft live.
func TestWorkflowDraftLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the dtctl binary; skipped in -short mode")
	}
	env := integration.SetupIntegration(t)
	defer env.Cleanup.Cleanup(t)

	exe := integration.BuildDtctl(t)
	cfg := integration.WriteCLIConfig(t, integration.CLIConfig{
		Environment: os.Getenv("DTCTL_INTEGRATION_ENV"),
		Token:       os.Getenv("DTCTL_INTEGRATION_TOKEN"),
	})
	run := func(args ...string) (int, string, string) {
		t.Helper()
		return integration.RunDtctl(t, exe, cfg, nil, args...)
	}
	handler := workflow.NewHandler(env.Client)
	dir := t.TempDir()

	// writeWorkflow writes a workflow file without an id.
	writeWorkflow := func(name string, fixture []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, fixture, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// applyDraft runs `apply workflow --draft` in agent mode and returns the
	// result.
	type applyResult struct {
		Action string `json:"action"`
		ID     string `json:"id"`
		Draft  bool   `json:"draft"`
	}
	applyDraft := func(args ...string) applyResult {
		t.Helper()
		code, stdout, stderr := run(append([]string{"apply", "workflow", "--draft", "--agent"}, args...)...)
		if code != 0 {
			t.Fatalf("apply --draft %v: exit %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		var envelope struct {
			OK     bool        `json:"ok"`
			Result applyResult `json:"result"`
		}
		if err := json.Unmarshal([]byte(stdout), &envelope); err != nil || !envelope.OK {
			t.Fatalf("apply --draft %v: envelope %q: %v", args, stdout, err)
		}
		return envelope.Result
	}

	mustRun := func(args ...string) string {
		t.Helper()
		code, stdout, stderr := run(args...)
		if code != 0 {
			t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, code, stdout, stderr)
		}
		return stdout
	}

	isNotFound := func(err error) bool { return errors.Is(err, httpclient.ErrNotFound) }

	wfFile := writeWorkflow("wf.json", integration.WorkflowFixture(env.TestPrefix))
	var id string

	t.Run("apply --draft without an id creates an undeployed workflow and stamps the id", func(t *testing.T) {
		res := applyDraft("-f", wfFile, "--write-id")
		if res.ID == "" || res.Action != "created" || !res.Draft {
			t.Fatalf("result = %+v, want a created draft with an id", res)
		}
		id = res.ID
		env.Cleanup.Track("workflow", id, env.TestPrefix+"-workflow")

		written, _ := os.ReadFile(wfFile)
		if !strings.Contains(string(written), id) {
			t.Errorf("--write-id did not stamp %s into the file", id)
		}
		live, err := handler.Get(id)
		if err != nil {
			t.Fatalf("live GET of the undeployed workflow: %v", err)
		}
		if live.IsDeployed {
			t.Error("a workflow created through its draft must not be deployed")
		}
	})
	if id == "" {
		t.FailNow()
	}

	t.Run("get --draft reads the draft back", func(t *testing.T) {
		var draft workflow.Workflow
		if err := json.Unmarshal([]byte(mustRun("get", "workflow", id, "--draft", "-o", "json", "--plain")), &draft); err != nil {
			t.Fatal(err)
		}
		if draft.ID != id || draft.IsDeployed || len(draft.Tasks) == 0 {
			t.Errorf("draft = %+v", draft)
		}
	})

	t.Run("exec --draft runs the undeployed workflow without deploying it", func(t *testing.T) {
		out := mustRun("exec", "workflow", id, "--draft", "--agent")
		var envelope struct {
			OK     bool `json:"ok"`
			Result struct {
				State string `json:"state"`
				Draft bool   `json:"draft"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(out), &envelope); err != nil || !envelope.OK || !envelope.Result.Draft || envelope.Result.State != "SUCCESS" {
			t.Errorf("exec --draft envelope = %s (%v)", out, err)
		}
		if live, err := handler.Get(id); err != nil || live.IsDeployed {
			t.Errorf("after exec --draft: deployed=%v err=%v, want still undeployed", live != nil && live.IsDeployed, err)
		}
	})

	t.Run("previews and verify", func(t *testing.T) {
		if got := mustRun("exec", "preview-expression", `{{ "a" ~ "b" }}`, "--workflow", wfFile, "--plain"); got != "ab\n" {
			t.Errorf("preview-expression = %q, want ab", got)
		}

		ctxFile := writeWorkflow("ctx.json", []byte(`{"input":{"name":"simulated"}}`))
		if got := mustRun("exec", "preview-expression", `{{ input()["name"] }}`, "--workflow", wfFile, "--expression-context", ctxFile, "--plain"); got != "simulated\n" {
			t.Errorf("preview-expression --expression-context = %q, want the simulated input", got)
		}

		if got := mustRun("exec", "preview-schedule-trigger", `{"trigger":{"type":"interval","intervalMinutes":30},"timezone":"UTC"}`, "--plain"); strings.TrimSpace(got) == "" {
			t.Error("preview-schedule-trigger printed no executions")
		}

		mustRun("verify", "event-trigger", `{"type":"event","value":{"eventType":"events","query":"event.type == \"x\""}}`, "--plain")
		if code, stdout, stderr := run("verify", "event-trigger", `{"type":"event","value":{"eventType":"events","query":"((( not a matcher"}}`, "--plain"); code != 1 {
			t.Errorf("invalid trigger: exit %d, want 1\nstdout: %s\nstderr: %s", code, stdout, stderr)
		}
	})

	t.Run("deploy --dry-run previews a first deploy, deploy makes it live", func(t *testing.T) {
		if out := mustRun("deploy", "workflow", id, "--dry-run", "--plain"); !strings.Contains(out, "first deploy") {
			t.Errorf("dry run = %q, want a first deploy", out)
		}
		if live, _ := handler.Get(id); live == nil || live.IsDeployed {
			t.Fatal("deploy --dry-run deployed the workflow")
		}
		mustRun("deploy", "workflow", id, "--plain")
		live, err := handler.Get(id)
		if err != nil || !live.IsDeployed {
			t.Fatalf("after deploy: %+v, %v, want deployed", live, err)
		}
	})

	t.Run("delete --draft without a draft fails and deletes nothing", func(t *testing.T) {
		code, _, stderr := run("delete", "workflow", id, "--draft", "--plain")
		if code == 0 || !strings.Contains(stderr, "has no draft") {
			t.Errorf("exit %d, stderr %q, want a no-draft error", code, stderr)
		}
		if _, err := handler.Get(id); err != nil {
			t.Fatalf("the live workflow must survive: %v", err)
		}
	})

	t.Run("the first draft of a deployed workflow is created, the next one updated", func(t *testing.T) {
		if res := applyDraft("-f", wfFile, "--dry-run"); res.Action != "created" || !res.Draft {
			t.Errorf("dry run before the first draft = %+v, want created", res)
		}
		if res := applyDraft("-f", wfFile); res.Action != "created" {
			t.Errorf("first draft = %+v, want created", res)
		}
		if res := applyDraft("-f", wfFile, "--dry-run"); res.Action != "updated" || !res.Draft {
			t.Errorf("dry run with a draft = %+v, want updated", res)
		}
		if res := applyDraft("-f", wfFile); res.Action != "updated" {
			t.Errorf("second draft = %+v, want updated", res)
		}
	})

	t.Run("delete --draft on a deployed workflow keeps the live workflow", func(t *testing.T) {
		mustRun("delete", "workflow", id, "--draft", "--plain")
		if _, err := handler.Get(id); err != nil {
			t.Fatalf("live workflow gone after delete --draft: %v", err)
		}
		if _, err := handler.GetDraft(id); !isNotFound(err) {
			t.Errorf("draft still there after delete --draft: %v", err)
		}
	})

	t.Run("delete --draft on an undeployed workflow deletes the workflow", func(t *testing.T) {
		other := writeWorkflow("other.json", integration.WorkflowFixtureModified(env.TestPrefix))
		res := applyDraft("-f", other, "--write-id")
		env.Cleanup.Track("workflow", res.ID, env.TestPrefix+"-workflow-modified")

		mustRun("delete", "workflow", res.ID, "--draft", "--plain")
		if _, err := handler.Get(res.ID); !isNotFound(err) {
			t.Errorf("undeployed workflow survived delete --draft: %v", err)
		}
		env.Cleanup.Untrack("workflow", res.ID)
	})
}
