package featuremanagement

// Group is the canonical name of the Feature Management command group, and
// the prefix of every kind below. `fm` is its alias.
const Group = "feature-management"

// Kinds name what a Feature Management object is. get and describe add the
// matching one as a flat top-level `kind` field to every object they print in
// a structured format (-o json|yaml, the agent envelope), so an exported file
// says what it holds: the API's own payloads cannot be told apart by their
// fields. Typed apply checks it and strips it before sending.
const (
	KindProject          = Group + "/project"
	KindReleaseStage     = Group + "/release-stage"
	KindFeature          = Group + "/feature"
	KindFeatureTargeting = Group + "/feature-targeting"
	// KindFeatureTargetingRule is one rule of a stage's targeting. No read
	// prints it (rules are read through feature-targeting); it names the
	// rule writes in the agent envelope.
	KindFeatureTargetingRule = Group + "/feature-targeting-rule"
	KindContextAttribute     = Group + "/context-attribute"
	KindSDKKey               = Group + "/sdk-key"
	KindOverride             = Group + "/override"
)

// FeatureTargetingDocument is a stage's targeting as get and describe print
// it: the API's read model unchanged, plus its kind.
type FeatureTargetingDocument struct {
	Kind             string `json:"kind" yaml:"kind"`
	FeatureTargeting `yaml:",inline"`
}

// TargetingDocuments adds the kind to each stage's targeting, in order.
func TargetingDocuments(items []FeatureTargeting) []FeatureTargetingDocument {
	docs := make([]FeatureTargetingDocument, len(items))
	for i, ft := range items {
		docs[i] = FeatureTargetingDocument{Kind: KindFeatureTargeting, FeatureTargeting: ft}
	}
	return docs
}

// ProjectOverride is one feature the caller overrides, as `get fm overrides`
// prints it: the API's item unchanged, plus its kind.
type ProjectOverride struct {
	Kind               string `json:"kind" yaml:"kind"`
	FeatureMyOverrides `yaml:",inline"`
}

// ProjectOverrideDocuments adds the kind to each feature's overrides.
func ProjectOverrideDocuments(items []FeatureMyOverrides) []ProjectOverride {
	docs := make([]ProjectOverride, len(items))
	for i, o := range items {
		docs[i] = ProjectOverride{Kind: KindOverride, FeatureMyOverrides: o}
	}
	return docs
}
