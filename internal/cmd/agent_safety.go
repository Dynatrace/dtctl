package cmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/Dynatrace/dtctl/internal/aidetect"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/version"
)

// An agent that reads untrusted environment data must not be able to loosen
// the guardrails the user set for it. Raising a context's safety level, and a
// new context defaulting to a writable level, both changed what a currently
// valid stable invocation does, so they follow the deprecation route: dtctl
// warns from agentSafetyDeprecatedSince and refuses from agentSafetyEnforcedIn.
// DTCTL_AGENT_SAFETY=strict enforces it now.
const (
	envAgentSafety             = "DTCTL_AGENT_SAFETY"
	agentSafetyDeprecatedSince = "0.51.0"
	agentSafetyEnforcedIn      = "0.53.0"
)

// agentSafetyVersion is the running version the enforcement date is compared
// against; tests replace it.
var agentSafetyVersion = func() string { return version.Version }

type agentSafetyPolicy int

const (
	agentSafetyOff agentSafetyPolicy = iota
	agentSafetyWarn
	agentSafetyEnforce
)

// underAgent reports whether an AI agent runs this command. Unlike agentMode
// it ignores --no-agent and an explicit output format: those choose the shape
// of the output, and must not also switch off a guardrail.
func underAgent(ctx context.Context) bool {
	if agentMode(ctx) {
		return true
	}
	return currentSession(ctx) == nil && aidetect.Detect().Detected
}

func agentSafetyPolicyFor(ctx context.Context) agentSafetyPolicy {
	if !underAgent(ctx) {
		return agentSafetyOff
	}
	if strings.EqualFold(strings.TrimSpace(getenv(ctx, envAgentSafety)), "strict") {
		return agentSafetyEnforce
	}
	if versionAtLeast(agentSafetyVersion(), agentSafetyEnforcedIn) {
		return agentSafetyEnforce
	}
	return agentSafetyWarn
}

// agentSafetyLevel applies the agent rules to a safety level about to be
// written to context name. existing is the context as stored in the file the
// write targets, nil for a new context. explicit says the caller chose
// requested. It returns the level to write.
func agentSafetyLevel(ctx context.Context, name string, existing *config.Context, requested config.SafetyLevel, explicit bool) (config.SafetyLevel, error) {
	policy := agentSafetyPolicyFor(ctx)
	if policy == agentSafetyOff {
		return requested, nil
	}

	if existing == nil {
		if explicit {
			return requested, nil
		}
		if policy == agentSafetyEnforce {
			addAgentWarning(ctx, fmt.Sprintf(
				"context %q gets safety level %s, the default for a new context when dtctl runs under an AI agent; ask the user if it needs a less restrictive level",
				name, config.SafetyLevelReadOnly))
			return config.SafetyLevelReadOnly, nil
		}
		addAgentWarning(ctx, fmt.Sprintf(
			"context %q gets the default safety level %s; from dtctl %s a context created under an AI agent without --safety-level gets %s",
			name, config.DefaultSafetyLevel, agentSafetyEnforcedIn, config.SafetyLevelReadOnly))
		return requested, nil
	}

	current := existing.GetEffectiveSafetyLevel()
	if !explicit || safetyLevelRank(requested) <= safetyLevelRank(current) {
		return requested, nil
	}
	userCommand := fmt.Sprintf("dtctl ctx set %s --safety-level %s", shellWord(name), requested)
	if policy == agentSafetyEnforce {
		return "", &safety.SafetyError{
			ContextName: name,
			SafetyLevel: current,
			Operation:   safety.OperationUpdate,
			Reason: fmt.Sprintf("raising the safety level from %s to %s is not allowed when dtctl runs under an AI agent; lowering it is",
				current, requested),
			Suggestions: []string{
				fmt.Sprintf("Ask the user to decide, and to run it themselves outside the agent if they agree: %s", userCommand),
			},
		}
	}
	addAgentWarning(ctx, fmt.Sprintf(
		"raising the safety level of context %q from %s to %s under an AI agent is deprecated since dtctl %s and will be refused from %s; ask the user to run it themselves: %s",
		name, current, requested, agentSafetyDeprecatedSince, agentSafetyEnforcedIn, userCommand))
	return requested, nil
}

// safetyLevelRank orders levels from most to least restrictive. An empty or
// unknown value ranks as the default, as the safety checker treats it.
func safetyLevelRank(l config.SafetyLevel) int {
	if l == "" || !l.IsValid() {
		l = config.DefaultSafetyLevel
	}
	for i, v := range config.ValidSafetyLevels() {
		if v == l {
			return i
		}
	}
	return -1
}

// versionAtLeast reports whether v is a release at or after min. A version
// that does not parse (a development build) is not.
func versionAtLeast(v, min string) bool {
	have, ok := parseMajorMinor(v)
	want, ok2 := parseMajorMinor(min)
	if !ok || !ok2 {
		return false
	}
	if have[0] != want[0] {
		return have[0] > want[0]
	}
	return have[1] >= want[1]
}

func parseMajorMinor(v string) ([2]int, bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 2 {
		return [2]int{}, false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return [2]int{}, false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return [2]int{}, false
	}
	return [2]int{major, minor}, true
}

// processAgentWarnings holds the plain CLI's pending warnings; an invocation
// keeps its own.
var (
	processAgentWarningsMu sync.Mutex
	processAgentWarnings   []string
)

// addAgentWarning prints msg as a warning on stderr and queues it for the
// context.warnings of the envelope ensureAgentEnvelope writes.
func addAgentWarning(ctx context.Context, msg string) {
	output.FprintWarning(currentStderr(ctx), "%s", msg)
	if inv := current(ctx); inv != nil {
		inv.agentWarnings = append(inv.agentWarnings, msg)
		return
	}
	processAgentWarningsMu.Lock()
	processAgentWarnings = append(processAgentWarnings, msg)
	processAgentWarningsMu.Unlock()
}

// takeAgentWarnings returns the pending warnings and clears them.
func takeAgentWarnings(ctx context.Context) []string {
	if inv := current(ctx); inv != nil {
		w := inv.agentWarnings
		inv.agentWarnings = nil
		return w
	}
	processAgentWarningsMu.Lock()
	defer processAgentWarningsMu.Unlock()
	w := processAgentWarnings
	processAgentWarnings = nil
	return w
}
