package featuremanagement

import (
	"context"
	"sort"
	"strings"

	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// ReleaseStageType re-exports the SDK's release stage type.
type ReleaseStageType = sdkfm.ReleaseStageType

// ReleaseStage is the CLI view of a release stage. JSON and YAML keys are the
// API's own, in the API's order; the *Display fields exist only for the table.
type ReleaseStage struct {
	Kind           string           `json:"kind" yaml:"kind" table:"-"`
	Key            string           `json:"key" yaml:"key" table:"KEY"`
	Name           string           `json:"name" yaml:"name" table:"NAME"`
	Description    string           `json:"description" yaml:"description" table:"DESCRIPTION,wide"`
	Type           ReleaseStageType `json:"type" yaml:"type" table:"TYPE"`
	Guarded        *bool            `json:"guarded,omitempty" yaml:"guarded,omitempty" table:"-"`
	GuardedDisplay string           `json:"-" yaml:"-" table:"GUARDED"`
	DisplayOrder   int              `json:"displayOrder" yaml:"displayOrder" table:"-"`
	// OrderDisplay is the stage's position among the stages of its type,
	// counting from 1 as --display-order does; displayOrder is the API's
	// raw value, which may skip numbers and tie. Zero means unknown.
	OrderDisplay        int              `json:"-" yaml:"-" table:"ORDER,wide"`
	ModificationInfo    ModificationInfo `json:"modificationInfo" yaml:"modificationInfo" table:"-"`
	LastModifiedDisplay string           `json:"-" yaml:"-" table:"LAST_MODIFIED,wide"`
	ResourceContext     *ResourceContext `json:"resourceContext,omitempty" yaml:"resourceContext,omitempty" table:"-"`
	Version             int              `json:"version" yaml:"version" table:"VERSION,wide"`
}

// IsGuarded reports the stage's guarded setting, which the API defaults to
// false when absent.
func (r *ReleaseStage) IsGuarded() bool { return r.Guarded != nil && *r.Guarded }

func fromSDKReleaseStage(s *sdkfm.ReleaseStageDetails) ReleaseStage {
	r := ReleaseStage{
		Kind:             KindReleaseStage,
		Key:              s.Key,
		Name:             s.Name,
		Description:      s.Description,
		Type:             s.Type,
		Guarded:          s.Guarded,
		DisplayOrder:     s.DisplayOrder,
		ModificationInfo: s.ModificationInfo,
		ResourceContext:  s.ResourceContext,
		Version:          s.Version,
	}
	r.GuardedDisplay = onOff(r.IsGuarded())
	r.LastModifiedDisplay = displayTime(s.ModificationInfo.LastModifiedTime)
	return r
}

// ListReleaseStages returns a project's release stages in release order:
// by environment type (development, staging, production), then by display
// order within the type, ties broken by name as the API does. The API cannot
// sort by it, so the order is applied here, and each stage's OrderDisplay is
// its position within its type.
func (h *Handler) ListReleaseStages(projectKey string) ([]ReleaseStage, error) {
	list, err := h.sdk.ListReleaseStages(context.Background(), projectKey, sdkfm.ListOptions{})
	if err != nil {
		return nil, err
	}
	stages := make([]ReleaseStage, len(list.Items))
	for i := range list.Items {
		stages[i] = fromSDKReleaseStage(&list.Items[i])
	}
	SortReleaseStages(stages)
	return stages, nil
}

// releaseStageTypeRank orders environment types as a feature is released
// through them; an unknown type goes last.
func releaseStageTypeRank(t ReleaseStageType) int {
	switch strings.ToUpper(string(t)) {
	case "DEVELOPMENT":
		return 0
	case "STAGING":
		return 1
	case "PRODUCTION":
		return 2
	}
	return 3
}

// ReleaseStageLess reports whether a sorts before b within one environment
// type: by display order, ties broken by name as the API does, then by key.
func ReleaseStageLess(a, b ReleaseStage) bool {
	if a.DisplayOrder != b.DisplayOrder {
		return a.DisplayOrder < b.DisplayOrder
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.Key < b.Key
}

// SortReleaseStages sorts stages into release order and sets each one's
// OrderDisplay, its 1-based position among the stages of its type.
func SortReleaseStages(stages []ReleaseStage) {
	sort.SliceStable(stages, func(i, j int) bool {
		ri, rj := releaseStageTypeRank(stages[i].Type), releaseStageTypeRank(stages[j].Type)
		if ri != rj {
			return ri < rj
		}
		if stages[i].Type != stages[j].Type {
			return stages[i].Type < stages[j].Type
		}
		return ReleaseStageLess(stages[i], stages[j])
	})
	n := 0
	for i := range stages {
		if i == 0 || stages[i].Type != stages[i-1].Type {
			n = 0
		}
		n++
		stages[i].OrderDisplay = n
	}
}

// PlaceReleaseStage sets rs.OrderDisplay, its position among the stages of
// its type, which takes the project's other stages to know. It is best
// effort: when they cannot be listed, OrderDisplay stays unknown.
func (h *Handler) PlaceReleaseStage(projectKey string, rs *ReleaseStage) {
	stages, err := h.ListReleaseStages(projectKey)
	if err != nil {
		return
	}
	for _, s := range stages {
		if s.Key == rs.Key {
			rs.OrderDisplay = s.OrderDisplay
			return
		}
	}
}

// GetReleaseStage returns one release stage of a project by key or name.
func (h *Handler) GetReleaseStage(projectKey, keyOrName string) (*ReleaseStage, error) {
	r, err := resolveKeyOrName("release stage", keyOrName,
		func(key string) (ReleaseStage, error) {
			s, err := h.sdk.GetReleaseStage(context.Background(), projectKey, key)
			if err != nil {
				return ReleaseStage{}, err
			}
			return fromSDKReleaseStage(s), nil
		},
		func() ([]ReleaseStage, error) { return h.ListReleaseStages(projectKey) },
		func(r ReleaseStage) string { return r.Key },
		func(r ReleaseStage) string { return r.Name },
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}
