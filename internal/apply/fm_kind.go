package apply

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
)

// FeatureManagementFileError is returned when untyped apply is handed a file
// that get or describe exported from Feature Management: its top-level kind
// starts with "feature-management/". Untyped apply knows none of those kinds,
// and its field sniffing would otherwise route the file somewhere it does not
// belong (a feature's `type: RELEASE` reads as a document type), so the file
// is refused before any request and the error names the typed command.
type FeatureManagementFileError struct {
	// Kind is the file's kind, e.g. feature-management/feature.
	Kind string
	// File is the path to show in the suggested command; "" shows <file>.
	File string
	// FeatureKey and ReleaseStageKey fill the feature-targeting command's
	// arguments when the file carries them.
	FeatureKey      string
	ReleaseStageKey string
}

// Resource is the kind without its group, e.g. feature.
func (e *FeatureManagementFileError) Resource() string {
	return strings.TrimPrefix(e.Kind, featuremanagement.Group+"/")
}

// Command is the typed apply for the file, or "" when its kind has none.
func (e *FeatureManagementFileError) Command() string {
	file := e.File
	if file == "" {
		file = "<file>"
	}
	switch e.Kind {
	case featuremanagement.KindFeature:
		return "dtctl apply fm feature -f " + file
	case featuremanagement.KindFeatureTargeting:
		feature, stage := e.FeatureKey, e.ReleaseStageKey
		if feature == "" {
			feature = "<featureKey>"
		}
		if stage == "" {
			stage = "<releaseStageKey>"
		}
		return fmt.Sprintf("dtctl apply fm feature-targeting %s --stage %s -f %s", feature, stage, file)
	}
	return ""
}

func (e *FeatureManagementFileError) Error() string {
	if cmd := e.Command(); cmd != "" {
		return fmt.Sprintf("this is a Feature Management file (kind %s); apply it with: %s", e.Kind, cmd)
	}
	return fmt.Sprintf("this is a Feature Management file (kind %s); Feature Management %s files can't be applied yet", e.Kind, e.Resource())
}

// DetectFeatureManagementFile returns a *FeatureManagementFileError when any
// document of a YAML or JSON file (every document of a multi-document YAML
// file, and every element of a top-level list) has a kind in the Feature
// Management group, and nil otherwise, including when the file does not
// parse: reporting that is Apply's job. file is the path shown in the error.
func DetectFeatureManagementFile(data []byte, file string) error {
	// A kind in the group names it, so a file without the name anywhere is
	// not one, and is not decoded here at all.
	if !bytes.Contains(data, []byte(featuremanagement.Group)) {
		return nil
	}
	var docs []interface{}
	if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		// JSON: decoded as JSON, since YAML refuses the tab indentation
		// JSON allows.
		var doc interface{}
		if err := json.Unmarshal(trimmed, &doc); err != nil {
			return nil
		}
		docs = append(docs, doc)
	} else {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		for {
			var doc interface{}
			if err := dec.Decode(&doc); err != nil {
				// io.EOF ends the file; any other error is a parse failure,
				// which Apply reports in its own words.
				break
			}
			docs = append(docs, doc)
		}
	}
	for _, doc := range docs {
		items := []interface{}{doc}
		if list, ok := doc.([]interface{}); ok {
			items = list
		}
		for _, item := range items {
			if e := fmFileError(item, file); e != nil {
				return e
			}
		}
	}
	return nil
}

func fmFileError(item interface{}, file string) *FeatureManagementFileError {
	m, ok := item.(map[string]interface{})
	if !ok {
		return nil
	}
	kind, _ := m["kind"].(string)
	if !strings.HasPrefix(kind, featuremanagement.Group+"/") {
		return nil
	}
	e := &FeatureManagementFileError{Kind: kind, File: file}
	e.FeatureKey, _ = m["featureKey"].(string)
	e.ReleaseStageKey, _ = m["releaseStageKey"].(string)
	return e
}
