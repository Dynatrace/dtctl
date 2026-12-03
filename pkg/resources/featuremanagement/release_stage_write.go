package featuremanagement

import (
	"context"
	"fmt"

	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// ReleaseStageCreate re-exports the SDK's release stage create body.
type ReleaseStageCreate = sdkfm.ReleaseStageCreate

// ReleaseStageFile reads a release stage from a create file: the API's
// ReleaseStageCreate fields, or a stage exported with get -o yaml.
func ReleaseStageFile(projectKey string) ResourceFile {
	return ResourceFile{
		Kind:     KindReleaseStage,
		ReadOnly: []string{"modificationInfo", "resourceContext", "version"},
		Parents:  map[string]string{"projectKey": projectKey},
	}
}

// ReleaseStageWriteResult is the outcome of a release stage write.
type ReleaseStageWriteResult struct {
	// Stage is the stage after the write, or as read when nothing changed.
	Stage *ReleaseStage
	// Changed is false when the stage already was what the command asked
	// for, so nothing was sent.
	Changed bool
}

// CreateReleaseStage creates a release stage.
func (h *Handler) CreateReleaseStage(projectKey string, body ReleaseStageCreate) (*ReleaseStageWriteResult, error) {
	d, err := h.sdk.CreateReleaseStage(context.Background(), projectKey, body)
	if err != nil {
		return nil, err
	}
	r := fromSDKReleaseStage(d)
	return &ReleaseStageWriteResult{Stage: &r, Changed: true}, nil
}

// ReleaseStageChange is a release stage update; nil fields are kept.
type ReleaseStageChange struct {
	Name, Description *string
	Type              *ReleaseStageType
	Guarded           *bool
	DisplayOrder      *int
}

// UpdateReleaseStage changes a release stage's fields. It sends back
// everything it read, with the version it read.
func (h *Handler) UpdateReleaseStage(projectKey, keyOrName string, c ReleaseStageChange, opts WriteOptions) (*ReleaseStageWriteResult, error) {
	r, err := h.GetReleaseStage(projectKey, keyOrName)
	if err != nil {
		return nil, err
	}
	d, err := h.sdk.GetReleaseStage(context.Background(), projectKey, r.Key)
	if err != nil {
		return nil, err
	}
	body := sdkfm.NewReleaseStageUpdate(d)
	before := sdkfm.NewReleaseStageUpdate(d)
	if c.Name != nil {
		body.Name = *c.Name
	}
	if c.Description != nil {
		body.Description = *c.Description
	}
	if c.Type != nil {
		body.Type = *c.Type
	}
	if c.Guarded != nil {
		g := *c.Guarded
		body.Guarded = &g
	}
	if c.DisplayOrder != nil {
		body.DisplayOrder = *c.DisplayOrder
	}
	if sameJSON(before, body) {
		s := fromSDKReleaseStage(d)
		return &ReleaseStageWriteResult{Stage: &s}, nil
	}
	updated, err := h.sdk.UpdateReleaseStage(context.Background(), projectKey, d.Key, body, opts.version(d.Version))
	if err != nil {
		return nil, conflictError(err, fmt.Sprintf("release stage %q", d.Key))
	}
	s := fromSDKReleaseStage(updated)
	return &ReleaseStageWriteResult{Stage: &s, Changed: true}, nil
}

// DeleteReleaseStage deletes a release stage, its SDK keys and every
// feature's targeting in it, and returns the key it deleted.
func (h *Handler) DeleteReleaseStage(projectKey, keyOrName string) (string, error) {
	r, err := h.GetReleaseStage(projectKey, keyOrName)
	if err != nil {
		return "", err
	}
	return r.Key, h.sdk.DeleteReleaseStage(context.Background(), projectKey, r.Key)
}
