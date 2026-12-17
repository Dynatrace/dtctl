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
		// The server rejects a body id that differs from the path id.
		wf["id"] = id
		var err error
		if data, err = json.Marshal(wf); err != nil {
			return nil, fmt.Errorf("failed to encode workflow JSON: %w", err)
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
	if created {
		action = ActionCreated
		if opts.WriteID || hadID {
			a.applyWriteBack(a.sourceFile, result.ID, "workflow", opts.WriteID, hadID, &warnings)
		} else {
			a.printDraftWriteIDHint(a.sourceFile, result.ID)
		}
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
