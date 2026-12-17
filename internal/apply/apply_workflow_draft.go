package apply

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/Dynatrace/dtctl/internal/resources/workflow"
	"github.com/Dynatrace/dtctl/internal/safety"
)

// applyWorkflowDraft puts a workflow to its draft. The draft endpoint upserts
// by path id, so a file without an id gets a client-side one; an unknown id
// creates an undeployed workflow.
func (a *Applier) applyWorkflowDraft(data []byte, opts ApplyOptions) (ApplyResult, error) {
	var wf map[string]interface{}
	if err := json.Unmarshal(data, &wf); err != nil {
		return nil, fmt.Errorf("failed to parse workflow JSON: %w", err)
	}

	handler := workflow.NewHandler(a.client).WithAdminAccess(opts.AdminAccess)

	id, _ := wf["id"].(string)
	hadID := id != ""
	op, ownership := safety.OperationCreate, safety.OwnershipUnknown

	if !hadID {
		id = uuid.NewString()
		// The server rejects a body id that differs from the path id. Inject
		// it into the bytes rather than re-encoding wf: decoding to
		// interface{} rounds every number through float64.
		var err error
		if data, err = injectID(data, id); err != nil {
			return nil, fmt.Errorf("failed to inject workflow id: %w", err)
		}
	} else if existing, err := handler.Get(id); err != nil {
		if lookupErr := lookupError("workflow", id, err); lookupErr != nil {
			return nil, lookupErr
		}
	} else {
		op, ownership = safety.OperationUpdate, a.determineOwnership(existing.Owner)
	}

	if err := a.checkSafety(op, ownership); err != nil {
		return nil, err
	}

	result, created, err := handler.PutDraft(id, data)
	if err != nil {
		return nil, fmt.Errorf("failed to apply workflow draft: %w", err)
	}

	action := ActionUpdated
	var warnings []string
	switch {
	case created && (opts.WriteID || hadID):
		a.applyWriteBack(a.sourceFile, result.ID, "workflow", opts.WriteID, hadID, &warnings)
	case created:
		a.printDraftWriteIDHint(a.sourceFile, result.ID)
	case opts.WriteID && opts.OverrideID != "":
		// The recovery the hint prints: --id names the draft, the file has no
		// id yet, and the apply is an update. Stamp it, or the next plain
		// apply creates another workflow. A no-op when the file has an id.
		a.applyWriteBack(a.sourceFile, result.ID, "workflow", true, false, &warnings)
	}
	if created {
		action = ActionCreated
	}

	return &WorkflowApplyResult{
		ApplyResultBase: ApplyResultBase{
			Action:       action,
			ResourceType: "workflow",
			ID:           result.ID,
			Name:         result.Title,
			Warnings:     warnings,
		},
		Draft: true,
	}, nil
}

// dryRunWorkflowDraft resolves the action as applyWorkflowDraft and the server
// do, with reads only: without an id, or with an id no workflow has, the apply
// creates a workflow; on an existing workflow it creates the draft unless one
// exists already.
func (a *Applier) dryRunWorkflowDraft(doc map[string]interface{}, opts ApplyOptions) (ApplyResult, error) {
	id, _ := doc["id"].(string)
	title, _ := doc["title"].(string)
	result := &DryRunResult{
		ApplyResultBase: ApplyResultBase{Action: ActionCreated, ResourceType: string(ResourceWorkflow), ID: id, Name: title},
		Draft:           true,
	}
	if id == "" {
		return result, nil
	}

	handler := workflow.NewHandler(a.client).WithAdminAccess(opts.AdminAccess)
	existing, err := handler.Get(id)
	if err != nil {
		if lookupErr := lookupError("workflow", id, err); lookupErr != nil {
			return nil, lookupErr
		}
		return result, nil
	}
	if result.Name == "" {
		result.Name = existing.Title
	}
	if _, err := handler.GetDraft(id); err != nil {
		if lookupErr := lookupError("workflow draft", id, err); lookupErr != nil {
			return nil, lookupErr
		}
		return result, nil
	}
	result.Action = ActionUpdated
	return result, nil
}

// printDraftWriteIDHint is printWriteIDHint for a draft: the generic hint omits
// --draft, and following it would apply the live workflow instead.
func (a *Applier) printDraftWriteIDHint(sourceFile, resourceID string) {
	if sourceFile == "" || sourceFile == StdinSourceFile || resourceID == "" {
		return
	}
	fmt.Fprintf(a.stderrW(),
		"Hint: to update this workflow's draft in future runs without creating duplicates:\n"+
			"  dtctl apply workflow -f %s --draft --write-id --id %s\n",
		sourceFile, resourceID,
	)
}
