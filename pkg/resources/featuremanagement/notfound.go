package featuremanagement

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// NotFoundError is a resource that does not exist, said in dtctl's words
// rather than the API's. It unwraps to a 404 API error, so the agent envelope
// reports not_found and the exit code is the not-found one, as for a 404 the
// API reported itself.
type NotFoundError struct {
	msg string
	api *httpclient.APIError
}

func (e *NotFoundError) Error() string { return e.msg }

func (e *NotFoundError) Unwrap() error { return e.api }

// notFound returns a NotFoundError with a formatted message.
func notFound(format string, a ...any) error {
	msg := fmt.Sprintf(format, a...)
	return &NotFoundError{msg: msg, api: httpclient.NewAPIError(http.StatusNotFound, msg, "")}
}

// ExplainNotFound turns the API's 404 for a path naming a project and,
// optionally, a release stage into an error naming the one that does not
// exist. The API answers a missing project or stage with an error about the
// entity the path addresses (the stage's targeting, say), which names
// neither. err is returned unchanged when it is not a key miss, is already
// explained, or both the project and the stage exist.
//
// It costs requests only on the failure path: one for the project and, with
// a stage, one for the stage and one to list the project's stages.
func (h *Handler) ExplainNotFound(err error, projectKey, stageKey string) error {
	var explained *NotFoundError
	if err == nil || errors.As(err, &explained) || !isKeyMiss(err) || projectKey == "" {
		return err
	}
	ctx := context.Background()
	if _, perr := h.sdk.GetProject(ctx, projectKey); perr != nil {
		if isKeyMiss(perr) {
			return notFound("project %q not found", projectKey)
		}
		return err
	}
	if stageKey == "" {
		return err
	}
	if _, serr := h.sdk.GetReleaseStage(ctx, projectKey, stageKey); serr == nil || !isKeyMiss(serr) {
		return err
	}
	if stages, lerr := h.ListReleaseStages(projectKey); lerr == nil && len(stages) > 0 {
		keys := make([]string, len(stages))
		for i, s := range stages {
			keys[i] = s.Key
		}
		return notFound("release stage %q not found in project %s (stages: %s)", stageKey, projectKey, strings.Join(keys, ", "))
	}
	return notFound("release stage %q not found in project %s", stageKey, projectKey)
}
