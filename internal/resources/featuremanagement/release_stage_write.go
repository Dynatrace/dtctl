package featuremanagement

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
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
	// Moved are the other stages of its type whose display order was
	// rewritten to make room for it at its position.
	Moved []string
}

// stagePlacement is how a stage reaches a position among the stages of its
// type: the displayOrder it gets, and the other stages that must move first.
type stagePlacement struct {
	displayOrder int
	moves        []sdkfm.ReleaseStageOrder
	// undo holds the moved stages' display orders before the move, to put
	// them back when the write that follows the move fails.
	undo []sdkfm.ReleaseStageOrder
}

// The API's displayOrder ranges over 0 to 100.
const maxStageDisplayOrder = 100

// placeStage plans putting target at position n (from 1) among the stages
// of its type. stages are the project's stages, target included when it
// exists already; target carries the type and name it will have, which the
// API orders by (display order, then name).
//
// The API stores displayOrder as given and allows ties, so the position is
// not the value: a stage is placed by choosing a displayOrder that sorts it
// between its new neighbours. Usually one value fits and only the target is
// written. When none does (the neighbours tie and the names sort the wrong
// way, or the range is used up), the stages of the type are renumbered 0, 1,
// 2... in the new order, and only those whose value changes are moved.
func placeStage(stages []ReleaseStage, target ReleaseStage, n int, projectKey string) (stagePlacement, error) {
	var others []ReleaseStage
	current := 0
	for _, s := range stages {
		if s.Key == target.Key {
			if s.Type == target.Type {
				current = s.OrderDisplay
			}
			continue
		}
		if s.Type == target.Type {
			others = append(others, s)
		}
	}
	sort.SliceStable(others, func(i, j int) bool { return ReleaseStageLess(others[i], others[j]) })
	count := len(others) + 1
	if n > count {
		return stagePlacement{}, fmt.Errorf("--display-order %d is out of range: project %s has %d %s stage(s) counting this one, so positions run from 1 to %d",
			n, projectKey, count, strings.ToLower(string(target.Type)), count)
	}
	if current == n {
		return stagePlacement{displayOrder: target.DisplayOrder}, nil
	}
	var prev, next *ReleaseStage
	if n >= 2 {
		prev = &others[n-2]
	}
	if n-1 < len(others) {
		next = &others[n-1]
	}
	fits := func(v int) bool {
		c := target
		c.DisplayOrder = v
		return (prev == nil || ReleaseStageLess(*prev, c)) && (next == nil || ReleaseStageLess(c, *next))
	}
	lo, hi := 0, maxStageDisplayOrder
	if prev != nil {
		lo = prev.DisplayOrder
	}
	if next != nil {
		hi = next.DisplayOrder
	}
	for v := lo; v <= hi; v++ {
		if fits(v) {
			return stagePlacement{displayOrder: v}, nil
		}
	}
	if count > maxStageDisplayOrder+1 {
		return stagePlacement{}, fmt.Errorf("cannot place release stage %s: its type has more stages than display orders", target.Key)
	}
	order := append(append(append([]ReleaseStage{}, others[:n-1]...), target), others[n-1:]...)
	var p stagePlacement
	for i, s := range order {
		if s.Key == target.Key {
			p.displayOrder = i
		} else if s.DisplayOrder != i {
			p.moves = append(p.moves, sdkfm.ReleaseStageOrder{Key: s.Key, DisplayOrder: i, Version: s.Version})
			p.undo = append(p.undo, sdkfm.ReleaseStageOrder{Key: s.Key, DisplayOrder: s.DisplayOrder})
		}
	}
	return p, nil
}

// moveStages writes the moves a placement needs, in one reorder.
func (h *Handler) moveStages(projectKey string, p stagePlacement) ([]string, error) {
	if len(p.moves) == 0 {
		return nil, nil
	}
	if _, err := h.sdk.ReorderReleaseStages(context.Background(), projectKey, sdkfm.ReleaseStageReorder{Items: p.moves}); err != nil {
		return nil, conflictError(err, fmt.Sprintf("the release stages of project %q", projectKey), "", 0)
	}
	keys := make([]string, len(p.moves))
	for i, m := range p.moves {
		keys[i] = m.Key
	}
	return keys, nil
}

// unmoveStages puts the stages a placement moved back where they were, after
// the write that followed the move failed with writeErr. The reorder and the
// write are two requests, so without this a failed write would leave the
// other stages moved. It reads the stages again for their current versions.
// It returns writeErr, saying so when the stages could not be put back.
func (h *Handler) unmoveStages(projectKey string, p stagePlacement, writeErr error) error {
	if len(p.undo) == 0 {
		return writeErr
	}
	keys := make([]string, len(p.undo))
	for i, u := range p.undo {
		keys[i] = u.Key
	}
	restore := func() error {
		stages, err := h.ListReleaseStages(projectKey)
		if err != nil {
			return err
		}
		version := map[string]int{}
		for _, s := range stages {
			version[s.Key] = s.Version
		}
		items := make([]sdkfm.ReleaseStageOrder, len(p.undo))
		for i, u := range p.undo {
			v, ok := version[u.Key]
			if !ok {
				return fmt.Errorf("release stage %s no longer exists", u.Key)
			}
			items[i] = sdkfm.ReleaseStageOrder{Key: u.Key, DisplayOrder: u.DisplayOrder, Version: v}
		}
		_, err = h.sdk.ReorderReleaseStages(context.Background(), projectKey, sdkfm.ReleaseStageReorder{Items: items})
		return err
	}
	if err := restore(); err != nil {
		return fmt.Errorf("%w; release stages %s of project %s were already moved to make room and could not be moved back (%v): check the order with 'dtctl get fm release-stages -o wide'",
			writeErr, strings.Join(keys, ", "), projectKey, err)
	}
	return writeErr
}

// CreateReleaseStage creates a release stage. position, when not zero, puts
// it there among the stages of its type, counting from 1, and takes
// precedence over body.DisplayOrder.
func (h *Handler) CreateReleaseStage(projectKey string, body ReleaseStageCreate, position int) (*ReleaseStageWriteResult, error) {
	var moved []string
	var p stagePlacement
	if position > 0 {
		stages, err := h.ListReleaseStages(projectKey)
		if err != nil {
			return nil, err
		}
		p, err = placeStage(stages, ReleaseStage{Key: body.Key, Name: body.Name, Type: body.Type}, position, projectKey)
		if err != nil {
			return nil, err
		}
		if moved, err = h.moveStages(projectKey, p); err != nil {
			return nil, err
		}
		body.DisplayOrder = &p.displayOrder
	}
	d, err := h.sdk.CreateReleaseStage(context.Background(), projectKey, body)
	if err != nil {
		return nil, h.unmoveStages(projectKey, p, err)
	}
	r := fromSDKReleaseStage(d)
	r.OrderDisplay = position
	return &ReleaseStageWriteResult{Stage: &r, Changed: true, Moved: moved}, nil
}

// ReleaseStageChange is a release stage update; nil fields are kept.
type ReleaseStageChange struct {
	Name, Description *string
	Type              *ReleaseStageType
	Guarded           *bool
	// Position moves the stage to this place among the stages of its type,
	// counting from 1 (--display-order); it is not the API's displayOrder.
	Position *int
}

// UpdateReleaseStage changes a release stage's fields. It sends back
// everything it read, with the version it read.
func (h *Handler) UpdateReleaseStage(projectKey, keyOrName string, c ReleaseStageChange, opts WriteOptions) (*ReleaseStageWriteResult, error) {
	d, err := withReleaseStageKey(h, projectKey, keyOrName, func(key string) (*sdkfm.ReleaseStageDetails, error) {
		return h.sdk.GetReleaseStage(context.Background(), projectKey, key)
	})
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
	var placement stagePlacement
	if c.Position != nil {
		stages, err := h.ListReleaseStages(projectKey)
		if err != nil {
			return nil, err
		}
		target := fromSDKReleaseStage(d)
		target.Name, target.Type = body.Name, body.Type
		if placement, err = placeStage(stages, target, *c.Position, projectKey); err != nil {
			return nil, err
		}
		body.DisplayOrder = placement.displayOrder
	}
	if sameJSON(before, body) && len(placement.moves) == 0 {
		s := fromSDKReleaseStage(d)
		if c.Position != nil {
			s.OrderDisplay = *c.Position
		}
		return &ReleaseStageWriteResult{Stage: &s}, nil
	}
	// With an expected version, a stale stage fails before anything moves.
	if opts.ExpectedVersion != "" && opts.ExpectedVersion != strconv.Itoa(d.Version) {
		return nil, opts.conflict(httpclient.NewAPIError(http.StatusConflict, "version mismatch", ""), fmt.Sprintf("release stage %q", d.Key), d.Version)
	}
	moved, err := h.moveStages(projectKey, placement)
	if err != nil {
		return nil, err
	}
	if sameJSON(before, body) {
		// Only the others moved; the stage keeps its value.
		s := fromSDKReleaseStage(d)
		s.OrderDisplay = *c.Position
		return &ReleaseStageWriteResult{Stage: &s, Changed: true, Moved: moved}, nil
	}
	updated, err := h.sdk.UpdateReleaseStage(context.Background(), projectKey, d.Key, body, opts.version(d.Version))
	if err != nil {
		return nil, h.unmoveStages(projectKey, placement, opts.conflict(err, fmt.Sprintf("release stage %q", d.Key), d.Version))
	}
	s := fromSDKReleaseStage(updated)
	if c.Position != nil {
		s.OrderDisplay = *c.Position
	}
	return &ReleaseStageWriteResult{Stage: &s, Changed: true, Moved: moved}, nil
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
