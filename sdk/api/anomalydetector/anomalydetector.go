// Package anomalydetector reads custom Davis anomaly detectors: settings
// objects of the builtin:davis.anomaly-detectors schema, decoded into their
// common fields.
package anomalydetector

import (
	"context"
	"fmt"
	"sort"

	"github.com/Dynatrace/dtctl/sdk/api/settings"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

const (
	// SchemaID is the settings schema that holds custom anomaly detectors.
	SchemaID = "builtin:davis.anomaly-detectors"
	// Scope is the settings scope the detectors live in.
	Scope = "environment"
)

// listChunkSize is the page size List asks the Settings API for.
const listChunkSize = 500

// AnomalyDetector is a custom anomaly detector. Value is the settings object's
// full value; the other fields are read from it.
type AnomalyDetector struct {
	ObjectID      string `json:"objectId"`
	SchemaVersion string `json:"schemaVersion,omitempty"`

	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	Source      string `json:"source,omitempty"`
	// EventType is the event.type property of the event template.
	EventType string `json:"eventType,omitempty"`
	// AnalyzerName is the analyzer's fully qualified name, for example
	// dt.statistics.ui.anomaly_detection.StaticThresholdAnomalyDetectionAnalyzer.
	AnalyzerName string `json:"analyzerName,omitempty"`
	// AnalyzerInput holds the analyzer's input parameters as key/value pairs.
	AnalyzerInput map[string]string `json:"analyzerInput,omitempty"`

	Value map[string]any `json:"value"`
}

// ListOptions filters List.
type ListOptions struct {
	// Enabled keeps only enabled (true) or disabled (false) detectors; nil
	// keeps all.
	Enabled *bool
}

// Handler reads anomaly detectors.
type Handler struct {
	settings *settings.Handler
}

// NewHandler returns a Handler that reads through c.
func NewHandler(c *httpclient.Client) *Handler {
	return &Handler{settings: settings.NewHandler(c)}
}

// List returns the custom anomaly detectors, sorted by title.
func (h *Handler) List(ctx context.Context, opts ListOptions) ([]AnomalyDetector, error) {
	list, err := h.settings.ListObjects(ctx, SchemaID, Scope, listChunkSize)
	if err != nil {
		return nil, fmt.Errorf("list anomaly detectors: %w", err)
	}
	detectors := make([]AnomalyDetector, 0, len(list.Items))
	for _, obj := range list.Items {
		d := FromSettingsObject(obj)
		if opts.Enabled != nil && d.Enabled != *opts.Enabled {
			continue
		}
		detectors = append(detectors, d)
	}
	sort.SliceStable(detectors, func(i, j int) bool { return detectors[i].Title < detectors[j].Title })
	return detectors, nil
}

// Get returns the anomaly detector with the given object ID.
func (h *Handler) Get(ctx context.Context, objectID string) (*AnomalyDetector, error) {
	obj, err := h.settings.Get(ctx, objectID)
	if err != nil {
		return nil, fmt.Errorf("get anomaly detector %q: %w", objectID, err)
	}
	if obj.SchemaID != "" && obj.SchemaID != SchemaID {
		return nil, fmt.Errorf("get anomaly detector %q: settings object has schema %q, not %q", objectID, obj.SchemaID, SchemaID)
	}
	d := FromSettingsObject(*obj)
	return &d, nil
}

// FromSettingsObject decodes a settings object of SchemaID.
func FromSettingsObject(obj settings.SettingsObject) AnomalyDetector {
	v := obj.Value
	d := AnomalyDetector{
		ObjectID:      obj.ObjectID,
		SchemaVersion: obj.SchemaVersion,
		Value:         v,
	}
	d.Title, _ = v["title"].(string)
	d.Description, _ = v["description"].(string)
	d.Enabled, _ = v["enabled"].(bool)
	d.Source, _ = v["source"].(string)
	if analyzer, ok := v["analyzer"].(map[string]any); ok {
		d.AnalyzerName, _ = analyzer["name"].(string)
		d.AnalyzerInput = keyValues(analyzer["input"])
	}
	if template, ok := v["eventTemplate"].(map[string]any); ok {
		d.EventType = keyValues(template["properties"])["event.type"]
	}
	return d
}

// keyValues reads a list of {key, value} objects, the Settings API's form for
// analyzer input and event properties, or a plain map, into a map.
func keyValues(raw any) map[string]string {
	out := map[string]string{}
	switch typed := raw.(type) {
	case []any:
		for _, item := range typed {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if k, _ := obj["key"].(string); k != "" {
				out[k] = fmt.Sprint(obj["value"])
			}
		}
	case map[string]any:
		for k, v := range typed {
			out[k] = fmt.Sprint(v)
		}
	}
	return out
}
