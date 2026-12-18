package session

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ProfileEnvVar is the environment variable that selects the active command
// profile, taking precedence over any context-bound profile.
const ProfileEnvVar = "DTCTL_PROFILE"

// ProfileFull is the reserved name for the unrestricted command tree. Selecting
// it (via env or context) is equivalent to selecting no profile at all.
const ProfileFull = "full"

// Profile is a default-deny allowlist of commands. It shapes every discovery
// surface at once (--help, `dtctl commands`, shell completion) and hard-blocks
// invocation of any command outside the set. See
// docs/dev/COMMAND_PROFILES_DESIGN.md.
type Profile struct {
	// Name is the profile's key in the profiles map (or the built-in preset
	// name). It is populated at resolution time and never serialized — the map
	// key already carries it.
	Name string `json:"-" yaml:"-"`
	// Description is a human-readable summary of the profile's purpose.
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	// Commands is the allowlist of command-path prefixes. An entry matches a
	// command when it equals or is a segment-prefix of that command's path, so
	// listing a parent verb (e.g. "describe") includes its whole subtree. There
	// is no denylist — everything not matched (and not always-available) is masked.
	Commands []string `json:"commands,omitempty" yaml:"commands,omitempty"`
}

// alwaysAvailableCommands is the irreducible core allowed regardless of the
// active profile: the machine-readable catalog an agent bootstraps from and the
// universal help escape hatch. Both are pure discovery — they run no operation,
// read no data, and mutate nothing. Matching is segment-prefix based, so
// "commands" covers "commands howto".
//
// Everything else — including config, ctx, completion, and version — is subject
// to the allowlist. This is deliberate: config/ctx can mutate credentials and
// switch environments, so a locked-down agent profile must be able to withhold
// them. A profile that wants any of these simply lists it (e.g.
// commands: [query, config]).
var alwaysAvailableCommands = []string{
	"commands", // agents must always be able to read the catalog
	"help",     // universal help escape hatch
}

// builtinProfiles are the topical presets shipped with dtctl so products need
// not hand-author YAML. Names are deliberately topical (never permission words
// like "readonly" — that axis belongs to safety levels). The "full" profile is
// handled specially (no filtering) and is therefore not listed here.
//
// User-defined profiles in config take precedence over a preset of the same name.
var builtinProfiles = map[string]Profile{
	"query": {
		Description: "DQL queries plus Davis analyzers for investigation agents",
		Commands:    []string{"query", "get analyzers", "describe analyzer", "exec analyzer", "verify analyzer", "inventory"},
	},
	"investigate": {
		Description: "Read-only incident triage: query, logs, and resource discovery",
		Commands:    []string{"query", "logs", "get", "find", "describe", "inventory"},
	},
}

// BuiltinProfileNames returns the sorted names of the built-in presets (excluding
// the special "full" profile). Used for docs/validation surfaces.
func BuiltinProfileNames() []string {
	names := make([]string, 0, len(builtinProfiles))
	for name := range builtinProfiles {
		names = append(names, name)
	}
	return names
}

// ResolveProfile determines the active profile using the precedence
//
//	DTCTL_PROFILE env  >  context-bound profile  >  none (= full)
//
// It returns nil for the full (unrestricted) command tree — the default and
// backward-compatible behavior. A referenced profile name that does not exist
// (as a user profile or built-in preset) is a fast, explicit error rather than
// a silent fallback to full, which would be a surprising surface expansion.
func (c *Config) ResolveProfile() (*Profile, error) {
	return c.resolveProfile(c.getenv(ProfileEnvVar))
}

// resolveProfile is the testable core of ResolveProfile with the environment
// value injected explicitly.
func (c *Config) resolveProfile(envProfile string) (*Profile, error) {
	name := strings.TrimSpace(envProfile)
	source := ProfileEnvVar
	if name == "" {
		// Fall back to the current context's binding. A missing/invalid context
		// is not an error here — it simply means no context-bound profile.
		if ctx, err := c.CurrentContextObj(); err == nil {
			name = strings.TrimSpace(ctx.Profile)
			source = fmt.Sprintf("context %q", c.CurrentContext)
			// An auto-discovered local config borrows a credential the global
			// config owns, and with it the profile the global config bound to
			// that credential: the local file can neither drop that binding nor
			// replace it with a wider one. Its own binding applies only where
			// the global config binds none.
			if c.IsLocal() {
				if b, ok := c.globalBindings[ctx.TokenRef]; ok && b.profile != "" {
					name = b.profile
					source = fmt.Sprintf("the global context bound to token-ref %q", ctx.TokenRef)
				}
			}
		}
	}

	if name == "" || name == ProfileFull {
		return nil, nil // full command tree
	}

	p, ok := c.lookupProfile(name)
	if !ok {
		return nil, fmt.Errorf("profile %q (from %s) is not defined; "+
			"define it under 'profiles:' in the config or use one of the built-in profiles (%s)",
			name, source, strings.Join(append([]string{ProfileFull}, BuiltinProfileNames()...), ", "))
	}
	return &p, nil
}

// lookupProfile resolves a profile name to its definition. User-defined profiles
// take precedence over built-in presets of the same name.
//
// An auto-discovered local config resolves names against the global config's
// profiles instead of its own, so it cannot redefine a profile (built-in or
// user-defined) that the user bound to restrict an agent.
func (c *Config) lookupProfile(name string) (Profile, bool) {
	defs := c.Profiles
	if c.IsLocal() {
		defs = c.globalProfiles
	}
	if p, ok := defs[name]; ok {
		p.Name = name
		return p, true
	}
	if p, ok := builtinProfiles[name]; ok {
		p.Name = name
		return p, true
	}
	return Profile{}, false
}

// ProfileExists reports whether a profile name is resolvable — either "full",
// a user-defined profile, or a built-in preset. Used by config-management
// commands to warn on likely typos when binding a profile to a context.
func (c *Config) ProfileExists(name string) bool {
	if name == ProfileFull {
		return true
	}
	_, ok := c.lookupProfile(name)
	return ok
}

// Validate checks a profile supplied as data (an embedding host's definition).
// It refuses a missing name, a name with whitespace or "full", and an entry
// that is blank, contains a flag token or starts with "dtctl": entries are
// command paths relative to the root. An empty Commands list is valid. Entries
// are not checked against the command tree.
func (p *Profile) Validate() error {
	switch {
	case p.Name == "":
		return errors.New("profile definition has no name")
	case strings.IndexFunc(p.Name, unicode.IsSpace) >= 0:
		return fmt.Errorf("profile name %q must not contain whitespace", p.Name)
	case p.Name == ProfileFull:
		return fmt.Errorf("profile name %q is reserved for the unrestricted command tree", p.Name)
	}
	for i, entry := range p.Commands {
		segments := strings.Fields(entry)
		if len(segments) == 0 {
			return fmt.Errorf("profile %q: command entry %d is blank", p.Name, i)
		}
		if segments[0] == "dtctl" {
			return fmt.Errorf("profile %q: command entry %q must not start with \"dtctl\"; "+
				"entries are paths relative to the root (%q)",
				p.Name, entry, strings.Join(segments[1:], " "))
		}
		for _, seg := range segments {
			if strings.HasPrefix(seg, "-") {
				return fmt.Errorf("profile %q: command entry %q contains the flag %q; "+
					"entries are command paths and allow every flag of the command they name",
					p.Name, entry, seg)
			}
		}
	}
	return nil
}

// Allows reports whether a command identified by its space-joined path (relative
// to the root command, e.g. "get workflows") is visible/runnable under this
// profile. A command is allowed when:
//
//  1. it is in the always-available set, or
//  2. it is at or below an allowlisted entry (the entry is a segment-prefix of
//     the path — listing "describe" allows "describe analyzer"), or
//  3. it is an ancestor of an allowlisted entry (the path is a segment-prefix of
//     the entry — a parent verb stays reachable so its allowed child can be run).
//
// Everything else is masked. A parent allowed only to reach an entry must not
// run on its own; see AllowsOnlyAsAncestor.
func (p *Profile) Allows(path string) bool {
	return p.grants(path) || p.AllowsOnlyAsAncestor(path)
}

// AllowsOnlyAsAncestor reports whether path is allowed only because an entry
// sits below it. Such a command stays visible so the entry can be reached,
// but must not run on its own: "apply extension-config" does not allow
// "apply -f <file>".
func (p *Profile) AllowsOnlyAsAncestor(path string) bool {
	if p.grants(path) {
		return false
	}
	for _, entry := range p.Commands {
		if segmentPrefix(path, entry) {
			return true
		}
	}
	return false
}

// grants reports whether path is always available or at or below an entry.
func (p *Profile) grants(path string) bool {
	for _, entry := range alwaysAvailableCommands {
		if segmentPrefix(entry, path) {
			return true
		}
	}
	for _, entry := range p.Commands {
		if segmentPrefix(entry, path) {
			return true
		}
	}
	return false
}

// segmentPrefix reports whether prefix matches the leading whole segments of
// path. Segments are split on whitespace, so "get" is a prefix of "get
// workflows" but not of an unrelated "getterm"-style command. An empty prefix
// never matches (the root command is handled separately by the caller).
//
// Building the command tree calls it for every command against every entry,
// several times, so it compares the two strings in place, byte by byte, and
// stops at the first difference. On reaching a byte outside ASCII, which may
// start a Unicode space, it splits the strings as strings.Fields does.
func segmentPrefix(prefix, path string) bool {
	i, j := 0, 0
	matched := false
	for {
		for i < len(prefix) && asciiSpace[prefix[i]] {
			i++
		}
		for j < len(path) && asciiSpace[path[j]] {
			j++
		}
		if i == len(prefix) {
			return matched
		}
		for ; i < len(prefix) && !asciiSpace[prefix[i]]; i, j = i+1, j+1 {
			switch {
			case prefix[i] >= utf8.RuneSelf || j < len(path) && path[j] >= utf8.RuneSelf:
				return segmentPrefixFields(prefix, path)
			case j == len(path) || path[j] != prefix[i]:
				return false
			}
		}
		// The prefix's segment ended; the path's must end with it.
		switch {
		case j == len(path) || asciiSpace[path[j]]:
			matched = true
		case path[j] >= utf8.RuneSelf:
			return segmentPrefixFields(prefix, path)
		default:
			return false
		}
	}
}

// asciiSpace marks the ASCII bytes unicode.IsSpace reports as space.
var asciiSpace = [256]bool{'\t': true, '\n': true, '\v': true, '\f': true, '\r': true, ' ': true}

// segmentPrefixFields is segmentPrefix for strings that may hold a Unicode
// space.
func segmentPrefixFields(prefix, path string) bool {
	ps := strings.Fields(prefix)
	xs := strings.Fields(path)
	if len(ps) == 0 || len(ps) > len(xs) {
		return false
	}
	for i, seg := range ps {
		if xs[i] != seg {
			return false
		}
	}
	return true
}
