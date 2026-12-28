package auth

import (
	"sort"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/stability"
	"github.com/Dynatrace/dtctl/sdk/session"
)

// developmentResources maps each ResourceScopes entry that belongs to a
// development-tier feature to that feature's opt-in key. Login requests these
// resources' scopes only when the feature is enabled, so a released build's
// login scope list does not change because an unfinished command exists in
// the tree. The safety-level composition (safetyLevelScopes) never reads them.
var developmentResources = map[string]string{
	"feature-management/project":                "feature-management",
	"feature-management/release-stage":          "feature-management",
	"feature-management/feature":                "feature-management",
	"feature-management/feature-targeting":      "feature-management",
	"feature-management/feature-targeting-rule": "feature-management",
	"feature-management/context-attribute":      "feature-management",
	"feature-management/sdk-key":                "feature-management",
	"feature-management/override":               "feature-management",
}

// DevelopmentResourceFeatures returns a copy of the resource-to-feature map,
// for the cmd test that checks every key names a registered feature.
func DevelopmentResourceFeatures() map[string]string {
	out := make(map[string]string, len(developmentResources))
	for r, f := range developmentResources {
		out[r] = f
	}
	return out
}

// developmentSharedWrites is the access each development-tier resource adds
// from readwrite-all upward. Feature Management configuration is shared, so
// its writes are refused at readwrite-mine (design decision 12) and their
// scopes are not requested there.
var developmentSharedWrites = map[string][]Access{
	"feature-management/project":                {AccessWrite},
	"feature-management/release-stage":          {AccessWrite},
	"feature-management/context-attribute":      {AccessWrite, AccessDelete},
	"feature-management/sdk-key":                {AccessWrite},
	"feature-management/feature":                {AccessWrite, AccessDelete},
	"feature-management/feature-targeting":      {AccessWrite, AccessDelete},
	"feature-management/feature-targeting-rule": {AccessWrite, AccessDelete},
}

// developmentUnrestrictedAccess is the access a development-tier resource
// adds only at dangerously-unrestricted: the deletes dtctl gates like a
// bucket delete (OperationDeleteBucket), because they take every resource
// that depends on them along.
var developmentUnrestrictedAccess = map[string][]Access{
	"feature-management/project":       {AccessDelete},
	"feature-management/release-stage": {AccessDelete},
	"feature-management/sdk-key":       {AccessDelete},
}

// developmentSharedWriteExtras are scopes a development-tier resource's
// writes need beyond its ResourceScopes entry, requested with
// developmentSharedWrites. A feature's descriptive update has a scope of its
// own, so that tidying descriptions can be granted without behavior changes.
var developmentSharedWriteExtras = map[string][]string{
	"feature-management/feature": {"feature-management:features.metadata:write"},
}

// developmentCommandScopes is CommandScopes for development-tier commands:
// what a command needs when its resource's scopes at its access level do not
// say it. It is kept apart from CommandScopes, whose entries every safety
// level's login must cover, because login requests these only with the
// feature's opt-in (LoginScopes).
var developmentCommandScopes = map[string][]string{
	// Targeting writes read the stage first, and a rule write also reads the
	// feature (for its variants) and the context attributes (for each
	// condition's value type). enable and disable write the targeting.
	"create feature-management/feature-targeting-rule": fmRuleWriteScopes,
	"update feature-management/feature-targeting-rule": fmRuleWriteScopes,
	"delete feature-management/feature-targeting-rule": fmTargetingWriteScopes,
	"enable feature-management/feature-targeting":      fmTargetingWriteScopes,
	"disable feature-management/feature-targeting":     fmTargetingWriteScopes,

	// Feature updates and deletes read the feature first. A descriptive
	// update writes with features.metadata:write instead of features:write;
	// the catalog lists the full update's scope, the common case.
	"update feature-management/feature": {"feature-management:features:read", "feature-management:features:write"},
	"delete feature-management/feature": {"feature-management:features:read", "feature-management:features:delete"},

	// Project updates and deletes read the project first.
	"update feature-management/project": {"feature-management:projects:read", "feature-management:projects:write"},
	"delete feature-management/project": {"feature-management:projects:read", "feature-management:projects:delete"},

	// Release stage updates and deletes read the stage first.
	"update feature-management/release-stage": {"feature-management:release-stages:read", "feature-management:release-stages:write"},
	"delete feature-management/release-stage": {"feature-management:release-stages:read", "feature-management:release-stages:delete"},

	// Context attribute updates read the attribute first; deletes also read
	// its usage, to refuse one a rule still references.
	"update feature-management/context-attribute": {"feature-management:context-attributes:read", "feature-management:context-attributes:write"},
	"delete feature-management/context-attribute": {"feature-management:context-attributes:read", "feature-management:context-attributes:delete"},

	// A typed apply reads what it replaces. A targeting apply also runs the
	// rule checks, which read the feature and the context attributes.
	"apply feature-management/feature":           {"feature-management:features:read", "feature-management:features:write"},
	"apply feature-management/feature-targeting": fmRuleWriteScopes,

	// SDK key writes resolve the stage and list its keys: a create to count
	// the keys of its type, a delete to find the full key a masked one names.
	"create feature-management/sdk-key": {"feature-management:release-stages:read", "feature-management:sdk-keys:read", "feature-management:sdk-keys:write"},
	"delete feature-management/sdk-key": {"feature-management:release-stages:read", "feature-management:sdk-keys:read", "feature-management:sdk-keys:delete"},

	// The audit log is a Grail query over dt.system.events, not a Feature
	// Management API call, so it needs the storage scopes and none of FM's.
	// Every safety level's login already requests both.
	"history feature-management/project": fmAuditScopes,
	"history feature-management/feature": fmAuditScopes,
}

// fmAuditScopes read the Feature Management audit events in dt.system.events.
var fmAuditScopes = []string{"storage:system:read", "storage:buckets:read"}

var (
	fmTargetingWriteScopes = []string{
		"feature-management:release-stage-targetings:read",
		"feature-management:release-stage-targetings:write",
	}
	fmRuleWriteScopes = append(append([]string{}, fmTargetingWriteScopes...),
		"feature-management:features:read",
		"feature-management:context-attributes:read",
	)
)

// LoginScopes returns the scopes interactive login requests: the safety
// level's set, plus the scopes of development-tier resources whose feature is
// in enabled. With nothing enabled it equals GetScopesForSafetyLevel.
//
// Every level gets the gated resources' read scopes. Their write scopes
// follow the same per-level rules as addAllExtras: developmentSharedWrites
// joins from readwrite-all upward, developmentUnrestrictedAccess only at
// dangerously-unrestricted.
func LoginScopes(level config.SafetyLevel, enabled map[string]bool) []string {
	s := newScopeSet()
	s.add(safetyLevelScopes(level)...)
	resources := make([]string, 0, len(developmentResources))
	for r := range developmentResources {
		resources = append(resources, r)
	}
	sort.Strings(resources)
	for _, resource := range resources {
		if stability.Enabled(developmentResources[resource], enabled) {
			s.addResource(resource, AccessRead)
			if grantsSharedWrites(level) {
				s.addResource(resource, developmentSharedWrites[resource]...)
				s.add(developmentSharedWriteExtras[resource]...)
			}
			if level == config.SafetyLevelDangerouslyUnrestricted {
				s.addResource(resource, developmentUnrestrictedAccess[resource]...)
			}
		}
	}
	return s.list
}

// OAuthConfigFromEnvironmentURLForLogin is OAuthConfigFromEnvironmentURLWithSafety
// with LoginScopes in place of the safety level's set.
func OAuthConfigFromEnvironmentURLForLogin(environmentURL string, safetyLevel config.SafetyLevel, enabled map[string]bool) *OAuthConfig {
	return session.OAuthConfigFromEnvironmentURL(environmentURL, safetyLevel, LoginScopes(safetyLevel, enabled))
}

// grantsSharedWrites reports whether a safety level allows modifying shared
// resources: readwrite-all and dangerously-unrestricted.
func grantsSharedWrites(level config.SafetyLevel) bool {
	if level == "" {
		level = config.DefaultSafetyLevel
	}
	return level == config.SafetyLevelReadWriteAll || level == config.SafetyLevelDangerouslyUnrestricted
}
