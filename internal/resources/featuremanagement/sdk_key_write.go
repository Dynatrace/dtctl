package featuremanagement

import (
	"context"
	"fmt"
	"strings"

	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// SDKKeyCreateResult is a created SDK key, in full: it is created to be
// used, so the caller needs the secret.
type SDKKeyCreateResult struct {
	Key *SDKKey
	// Existing is how many keys of the same type the stage already had,
	// which a caller may have meant to reuse.
	Existing int
}

// CreateSDKKey creates an SDK key of type t in a release stage, given by key
// or name.
func (h *Handler) CreateSDKKey(projectKey, releaseStageKeyOrName string, t SDKKeyType) (*SDKKeyCreateResult, error) {
	stage, err := h.GetReleaseStage(projectKey, releaseStageKeyOrName)
	if err != nil {
		return nil, err
	}
	existing, err := h.ListSDKKeys(projectKey, stage.Key, SDKKeyListOptions{Types: []SDKKeyType{t}})
	if err != nil {
		return nil, err
	}
	d, err := h.sdk.CreateSDKKey(context.Background(), projectKey, stage.Key, sdkfm.SDKKeyCreate{Type: t})
	if err != nil {
		return nil, err
	}
	k := fromSDKSDKKey(stage.Key, d, true)
	return &SDKKeyCreateResult{Key: &k, Existing: len(existing)}, nil
}

// DeleteSDKKey revokes an SDK key of a release stage. The key is given in
// full, masked (as get fm sdk-keys prints it) or as its public identifier;
// it returns the key masked.
func (h *Handler) DeleteSDKKey(projectKey, releaseStageKeyOrName, sdkKey string) (string, error) {
	stageKey, full, err := h.FindSDKKey(projectKey, releaseStageKeyOrName, sdkKey)
	if err != nil {
		return "", err
	}
	return h.RevokeSDKKey(projectKey, stageKey, full)
}

// FindSDKKey resolves an SDK key of a release stage, given in full, masked
// or as its public identifier, to the stage's key and the SDK key in full,
// so a caller can confirm what it names before revoking it.
func (h *Handler) FindSDKKey(projectKey, releaseStageKeyOrName, sdkKey string) (stageKey, fullKey string, err error) {
	stage, err := h.GetReleaseStage(projectKey, releaseStageKeyOrName)
	if err != nil {
		return "", "", err
	}
	want := strings.TrimSpace(sdkKey)
	if want == "" {
		return "", "", fmt.Errorf("no SDK key given; list them with 'dtctl get fm sdk-keys --stage %s'", stage.Key)
	}
	keys, err := h.ListSDKKeys(projectKey, stage.Key, SDKKeyListOptions{Reveal: true})
	if err != nil {
		return "", "", err
	}
	id := sdkfm.SDKKeyPublicID(want)
	if id == "" {
		id = want // a public identifier alone
	}
	for _, k := range keys {
		// id is never empty here, so a listed key whose shape gives no
		// public identifier matches only when given whole.
		if k.SDKKey == want || sdkfm.SDKKeyPublicID(k.SDKKey) == id {
			return stage.Key, k.SDKKey, nil
		}
	}
	return "", "", fmt.Errorf("release stage %s has no SDK key %s; list them with 'dtctl get fm sdk-keys --stage %s'", stage.Key, MaskSDKKeyArg(want), stage.Key)
}

// RevokeSDKKey revokes an SDK key FindSDKKey resolved and returns it masked.
func (h *Handler) RevokeSDKKey(projectKey, stageKey, fullKey string) (string, error) {
	return sdkfm.MaskSDKKey(fullKey), h.sdk.DeleteSDKKey(context.Background(), projectKey, stageKey, fullKey)
}

// MaskSDKKeyArg shows an SDK key a caller typed without its secret: masked
// when it has one, else as its public identifier, and never whole.
func MaskSDKKeyArg(arg string) string {
	if m := sdkfm.MaskSDKKey(arg); m != "" {
		return m
	}
	if m := sdkfm.MaskSDKKey(arg + ".x"); m != "" {
		return m
	}
	return redactedSDKKey
}
