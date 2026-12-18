package apply

import (
	"encoding/json"
	"fmt"

	"github.com/Dynatrace/dtctl/internal/resources/bucket"
	"github.com/Dynatrace/dtctl/internal/safety"
)

// applyBucket applies a bucket resource
func (a *Applier) applyBucket(data []byte, opts ApplyOptions) (ApplyResult, error) {
	var b bucket.BucketCreate
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("failed to parse bucket JSON: %w", err)
	}

	handler := bucket.NewHandler(a.client)

	// Check if bucket exists
	existing, err := handler.Get(b.BucketName)
	if err != nil {
		if lookupErr := lookupError("bucket", b.BucketName, err); lookupErr != nil {
			return nil, lookupErr
		}

		// Bucket doesn't exist, create it
		if err := a.checkSafety(safety.OperationCreate, safety.OwnershipUnknown); err != nil {
			return nil, err
		}
		result, err := handler.Create(b)
		if err != nil {
			return nil, fmt.Errorf("failed to create bucket: %w", err)
		}
		var warnings []string
		a.stderrWarn(&warnings, "Bucket creation can take up to 1 minute to complete")
		return &BucketApplyResult{
			ApplyResultBase: ApplyResultBase{
				Action:       ActionCreated,
				ResourceType: "bucket",
				ID:           result.BucketName,
				Name:         result.BucketName,
				Warnings:     warnings,
			},
			Status: result.Status,
		}, nil
	}

	// Update existing bucket
	if err := a.checkSafety(safety.OperationUpdate, safety.OwnershipUnknown); err != nil {
		return nil, err
	}
	update := bucket.BucketUpdate{
		DisplayName:   b.DisplayName,
		RetentionDays: b.RetentionDays,
	}

	if err := handler.Update(b.BucketName, existing.Version, update); err != nil {
		return nil, fmt.Errorf("failed to update bucket: %w", err)
	}

	return &BucketApplyResult{
		ApplyResultBase: ApplyResultBase{
			Action:       ActionUpdated,
			ResourceType: "bucket",
			ID:           b.BucketName,
			Name:         b.BucketName,
		},
		Status: existing.Status,
	}, nil
}

// bucketNameOf reads the bucket name the way applyBucket does: by decoding
// into the bucket struct, whose field matches "bucketName" in any case.
func bucketNameOf(data []byte) string {
	var b bucket.BucketCreate
	if err := json.Unmarshal(data, &b); err != nil {
		return ""
	}
	return b.BucketName
}

// dryRunBucket resolves create vs update as applyBucket does: by the
// bucketName, looked up on the server.
func (a *Applier) dryRunBucket(data []byte) (ApplyResult, error) {
	name := bucketNameOf(data)
	result := &DryRunResult{ApplyResultBase: ApplyResultBase{Action: ActionCreated, ResourceType: string(ResourceBucket), Name: name}}
	if _, err := bucket.NewHandler(a.client).Get(name); err != nil {
		if lookupErr := lookupError("bucket", name, err); lookupErr != nil {
			return nil, lookupErr
		}
		return result, nil
	}
	result.Action = ActionUpdated
	result.ID = name
	return result, nil
}
