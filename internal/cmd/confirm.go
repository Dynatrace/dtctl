package cmd

import (
	"context"

	"github.com/Dynatrace/dtctl/internal/prompt"
)

// The confirmation prompts of internal/cmd/ go through these helpers, never through
// internal/prompt directly. They read the answer from the invocation's stdin and
// write the question to its stderr: stdout carries only the command's result,
// so `-o json` or an agent envelope stays a parseable document even when a
// prompt was shown first (#813). Guard: TestConfirmPromptsUseSharedHelpers.

// confirm asks a yes/no question.
func confirm(ctx context.Context, message string) bool {
	return prompt.ConfirmWith(currentStdin(ctx), currentStderr(ctx), message)
}

// confirmDeletion describes the resource about to be deleted and asks yes/no.
func confirmDeletion(ctx context.Context, resourceType, name, id string) bool {
	return prompt.ConfirmDeletionWith(currentStdin(ctx), currentStderr(ctx), resourceType, name, id)
}

// confirmDataDeletion asks the user to type the resource name to confirm an
// irreversible data deletion.
func confirmDataDeletion(ctx context.Context, resourceType, name string) bool {
	return prompt.ConfirmDataDeletionWith(currentStdin(ctx), currentStderr(ctx), resourceType, name)
}
