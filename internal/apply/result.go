package apply

// ApplyResult is the interface implemented by all apply result types.
// Each resource type has its own concrete struct embedding ApplyResultBase.
type ApplyResult interface {
	applyResult() // unexported marker method — prevents external implementation
}

// ApplyResultBase contains fields common to all apply results.
// Embed this in every per-resource result type.
type ApplyResultBase struct {
	Action       string   `json:"action"       yaml:"action"       table:"ACTION"`
	ResourceType string   `json:"resourceType" yaml:"resourceType" table:"TYPE"`
	ID           string   `json:"id"           yaml:"id"           table:"ID"`
	Name         string   `json:"name,omitempty" yaml:"name,omitempty" table:"NAME"`
	Warnings     []string `json:"warnings,omitempty" yaml:"warnings,omitempty" table:"-"`
}

func (ApplyResultBase) applyResult() {} // satisfies ApplyResult interface

// Action constants
const (
	ActionCreated   = "created"
	ActionUpdated   = "updated"
	ActionUnchanged = "unchanged"
)

// WorkflowApplyResult is the result of applying a workflow resource.
type WorkflowApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	// Draft is set when the draft was applied, not the live workflow.
	Draft bool `json:"draft,omitempty" yaml:"draft,omitempty" table:"-"`
}

// SchedulingRuleApplyResult is the result of applying a scheduling rule resource.
type SchedulingRuleApplyResult struct {
	ApplyResultBase `yaml:",inline"`
}

// DashboardApplyResult is the result of applying a dashboard resource.
type DashboardApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	URL             string `json:"url,omitempty"       yaml:"url,omitempty"       table:"URL,wide"`
	TileCount       int    `json:"tileCount,omitempty" yaml:"tileCount,omitempty" table:"TILES"`
	// Version is last so that -o wide appends its column.
	Version int `json:"version,omitempty" yaml:"version,omitempty" table:"VERSION,wide"`
}

// NotebookApplyResult is the result of applying a notebook resource.
type NotebookApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	URL             string `json:"url,omitempty"          yaml:"url,omitempty"          table:"URL,wide"`
	SectionCount    int    `json:"sectionCount,omitempty" yaml:"sectionCount,omitempty" table:"SECTIONS"`
	// Version is last so that -o wide appends its column.
	Version int `json:"version,omitempty" yaml:"version,omitempty" table:"VERSION,wide"`
}

// DocumentApplyResult is the result of applying a document of a custom type
// (any type other than dashboard or notebook, e.g. "launchpad" or "acme:config").
type DocumentApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	URL             string   `json:"url,omitempty"     yaml:"url,omitempty"     table:"URL,wide"`
	Version         int      `json:"version,omitempty" yaml:"version,omitempty" table:"VERSION,wide"`
	Labels          []string `json:"labels,omitempty"  yaml:"labels,omitempty"  table:"-"`
}

// SLOApplyResult is the result of applying an SLO resource.
type SLOApplyResult struct {
	ApplyResultBase `yaml:",inline"`
}

// BucketApplyResult is the result of applying a bucket resource.
type BucketApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	Status          string `json:"status,omitempty" yaml:"status,omitempty" table:"STATUS"`
}

// SettingsApplyResult is the result of applying a settings object.
type SettingsApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	SchemaID        string `json:"schemaId,omitempty" yaml:"schemaId,omitempty" table:"SCHEMA"`
	Scope           string `json:"scope,omitempty"    yaml:"scope,omitempty"    table:"SCOPE"`
	Summary         string `json:"summary,omitempty"  yaml:"summary,omitempty"  table:"-"`
}

// ConnectionApplyResult is the result of applying a cloud connection (Azure or GCP).
type ConnectionApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	SchemaID        string `json:"schemaId,omitempty" yaml:"schemaId,omitempty" table:"SCHEMA"`
	Scope           string `json:"scope,omitempty"    yaml:"scope,omitempty"    table:"SCOPE"`
}

// MonitoringConfigApplyResult is the result of applying a monitoring config (Azure or GCP).
type MonitoringConfigApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	Scope           string `json:"scope,omitempty" yaml:"scope,omitempty" table:"SCOPE"`
}

// ExtensionConfigApplyResult is the result of applying an extension monitoring configuration.
type ExtensionConfigApplyResult struct {
	ApplyResultBase `yaml:",inline"`
	ExtensionName   string `json:"extensionName,omitempty" yaml:"extensionName,omitempty" table:"EXTENSION"`
	Scope           string `json:"scope,omitempty"         yaml:"scope,omitempty"         table:"SCOPE"`
}

// SegmentApplyResult is the result of applying a filter segment.
type SegmentApplyResult struct {
	ApplyResultBase `yaml:",inline"`
}

// AnomalyDetectorApplyResult is the result of applying a custom anomaly detector.
type AnomalyDetectorApplyResult struct {
	ApplyResultBase `yaml:",inline"`
}

// DryRunResult is the result of a dry-run apply operation.
// It reports what would happen without actually modifying anything.
type DryRunResult struct {
	ApplyResultBase `yaml:",inline"`
	URL             string   `json:"url,omitempty"        yaml:"url,omitempty"        table:"URL,wide"`
	ItemCount       int      `json:"itemCount,omitempty"  yaml:"itemCount,omitempty"  table:"ITEMS"`
	ItemType        string   `json:"itemType,omitempty"   yaml:"itemType,omitempty"   table:"-"`
	ExistingName    string   `json:"existingName,omitempty" yaml:"existingName,omitempty" table:"-"`
	ExtensionName   string   `json:"extensionName,omitempty" yaml:"extensionName,omitempty" table:"EXTENSION"`
	Scope           string   `json:"scope,omitempty"      yaml:"scope,omitempty"      table:"SCOPE"`
	ValidationWarns []string `json:"validationWarnings,omitempty" yaml:"validationWarnings,omitempty" table:"-"`
	// Draft is set when the apply would write a workflow's draft, not the
	// live workflow (`apply workflow --draft --dry-run`).
	Draft bool `json:"draft,omitempty" yaml:"draft,omitempty" table:"-"`
}
