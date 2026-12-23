package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/Dynatrace/dtctl/internal/aidetect"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/safety"
)

// Agent safety is an opt-in guard for users who want dtctl to keep an AI agent
// from loosening the safety levels they set: once turned on, dtctl running
// under an agent refuses to raise a context's safety level and gives a context
// created without --safety-level the level readonly.
//
// It is a convenience and not a boundary. An agent runs as the same OS user as
// its user: it can edit the config file, change the environment, create a new
// context with an explicit --safety-level, or delete and recreate one. What
// stops an agent is the scopes of the token it can reach. The guard only
// catches an agent that takes the convenient route, which is why it is off
// unless the user asks for it.
//
// It is turned on with DTCTL_AGENT_SAFETY=strict or, durably, with
// preferences.agent-safety: strict in the config. The variable, when set,
// decides in both directions, so a user can run one command with
// DTCTL_AGENT_SAFETY=off while the config says strict.
const (
	envAgentSafety       = "DTCTL_AGENT_SAFETY"
	agentSafetyConfigKey = "preferences.agent-safety"
	agentSafetyStrict    = "strict"
	agentSafetyOff       = "off"
)

// underAgent reports whether an AI agent runs this command. Unlike agentMode
// it ignores --no-agent and an explicit output format: those choose the shape
// of the output, and must not also switch off a guardrail the user turned on.
func underAgent(ctx context.Context) bool {
	if agentMode(ctx) {
		return true
	}
	return currentSession(ctx) == nil && aidetect.Detect().Detected
}

// parseAgentSafety reads a value of DTCTL_AGENT_SAFETY or
// preferences.agent-safety. An empty value is unset.
func parseAgentSafety(v string) (strict, set, ok bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return false, false, true
	case agentSafetyStrict:
		return true, true, true
	case agentSafetyOff:
		return false, true, true
	}
	return false, false, false
}

// agentSafetyOptedIn reports whether the user turned agent safety on: with
// DTCTL_AGENT_SAFETY, which wins when set, or else with
// preferences.agent-safety in cfg. When cfg is an auto-discovered project
// config, the global config is consulted too, and strict in either one counts:
// a cloned .dtctl.yaml can turn the guard on, never off. cfg may be nil when
// the command has none loaded; then the config is loaded here.
func agentSafetyOptedIn(ctx context.Context, cfg *config.Config) (bool, error) {
	raw := getenv(ctx, envAgentSafety)
	strict, set, ok := parseAgentSafety(raw)
	if !ok {
		return false, &invalidInputError{err: fmt.Errorf("%s=%q is not a valid value (valid values: %s, %s)",
			envAgentSafety, raw, agentSafetyStrict, agentSafetyOff)}
	}
	if set {
		return strict, nil
	}

	if cfg == nil {
		loaded, err := loadConfig(ctx)
		if err != nil {
			return false, nil
		}
		cfg = loaded
	}
	if strict, _, _ := parseAgentSafety(cfg.Preferences.AgentSafety); strict {
		return true, nil
	}
	if cfg.IsLocal() {
		if global, err := config.LoadFrom(config.DefaultConfigPath()); err == nil {
			strict, _, _ := parseAgentSafety(global.Preferences.AgentSafety)
			return strict, nil
		}
	}
	return false, nil
}

// agentSafetyLevel applies agent safety to a safety level about to be written
// to context name. cfg is the config the command loaded, nil if none.
// existing is the context as stored in the file the write targets, nil for a
// new context. explicit says the caller chose requested. It returns the level
// to write, and whether that is readonly given in place of the default.
//
// Without agent safety turned on, or outside an agent, it returns requested.
func agentSafetyLevel(ctx context.Context, cfg *config.Config, name string, existing *config.Context, requested config.SafetyLevel, explicit bool) (config.SafetyLevel, bool, error) {
	if !underAgent(ctx) {
		return requested, false, nil
	}
	on, err := agentSafetyOptedIn(ctx, cfg)
	if err != nil || !on {
		return requested, false, err
	}

	if existing == nil {
		if explicit {
			return requested, false, nil
		}
		output.FprintWarning(currentStderr(ctx),
			"Context %q gets safety level %s: agent safety gives a context created under an AI agent without --safety-level that level. Ask the user if it needs another.",
			name, config.SafetyLevelReadOnly)
		return config.SafetyLevelReadOnly, true, nil
	}

	current := existing.GetEffectiveSafetyLevel()
	if !explicit || safetyLevelRank(requested) <= safetyLevelRank(current) {
		return requested, false, nil
	}
	return "", false, &safety.SafetyError{
		ContextName: name,
		SafetyLevel: current,
		Operation:   safety.OperationUpdate,
		Reason: fmt.Sprintf("agent safety is on, and it does not let dtctl raise a safety level when an AI agent runs it (from %s to %s); lowering it is allowed",
			current, requested),
		Suggestions: []string{
			fmt.Sprintf("Ask the user to decide, and to run it themselves outside the agent if they agree: dtctl ctx set %s --safety-level %s",
				shellWord(name), requested),
		},
	}
}

// agentSafetySharedTokenError refuses a browser login that agent safety gave
// readonly in place of the default when its token, tokenName, is shared with
// contexts whose levels request scopes readonly does not (narrowed): the login
// would replace their token with a narrower one. Outside agent safety the
// login only warns about it, because the level it requests is one the user
// chose; this one nobody chose.
func agentSafetySharedTokenError(contextName, environment, tokenName string, narrowed []tokenPeer, local bool) error {
	use := "uses"
	if len(narrowed) > 1 {
		use = "use"
	}
	ownToken := fmt.Sprintf("Give the new context a token reference of its own: dtctl auth login --context %s --environment %s --token-name <new-token-name>",
		shellWord(contextName), shellWord(environment))
	if local {
		ownToken += " (in a project directory, once a context in the global config binds that name to this environment)"
	}
	return &safety.SafetyError{
		ContextName: contextName,
		SafetyLevel: config.SafetyLevelReadOnly,
		Operation:   safety.OperationUpdate,
		Reason: fmt.Sprintf("agent safety gives the new context %s, and its login would replace token %q, which %s %s with scopes %s does not request",
			config.SafetyLevelReadOnly, tokenName, joinNames(peerLabels(narrowed)), use, config.SafetyLevelReadOnly),
		Suggestions: []string{
			ownToken,
			"Or ask the user which safety level the new context should have",
		},
	}
}

// refuseAgentSafetyOff keeps an agent from turning agent safety off in the
// config while it is on: that loosens the guard the same way raising a level
// does. Turning it on, or leaving it as it is, is allowed.
func refuseAgentSafetyOff(ctx context.Context, cfg *config.Config, value string) error {
	if strict, _, _ := parseAgentSafety(value); strict || !underAgent(ctx) {
		return nil
	}
	on, err := agentSafetyOptedIn(ctx, cfg)
	if err != nil || !on {
		return err
	}
	return &safety.SafetyError{
		ContextName: cfg.CurrentContext,
		SafetyLevel: currentSafetyLevelOf(cfg),
		Operation:   safety.OperationUpdate,
		Reason:      "agent safety is on, and it does not let an AI agent turn it off",
		Suggestions: []string{
			fmt.Sprintf("Ask the user to decide, and to run it themselves outside the agent if they agree: dtctl config set %s %s",
				agentSafetyConfigKey, shellWord(value)),
		},
	}
}

// currentSafetyLevelOf returns the level of cfg's current context, for an
// error that names it; empty when there is none.
func currentSafetyLevelOf(cfg *config.Config) config.SafetyLevel {
	if c, err := cfg.CurrentContextObj(); err == nil {
		return c.GetEffectiveSafetyLevel()
	}
	return ""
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
