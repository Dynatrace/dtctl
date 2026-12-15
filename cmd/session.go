package cmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/stability"
	"github.com/Dynatrace/dtctl/internal/vfs"
)

// Session is a per-invocation target + credential override for embedded
// callers. When set on RunOptions, the invocation runs against exactly this
// environment and token: the host's config file, contexts, keyring, and
// credential env vars are all out of the picture, which is what a multi-tenant
// service needs — every request brings its own tenant
// (docs/dev/SERVICE_ENGINE_DESIGN.md).
//
// A session replaces credential *resolution*, not command *policy*: blocking
// commands that make no sense service-side (config, ctx, login) is the
// engine's job, on top of this seam.
type Session struct {
	// EnvironmentURL is the Dynatrace environment to run against
	// (e.g. https://abc12345.apps.dynatrace.com). Required.
	EnvironmentURL string
	// Token authenticates every API call of this invocation. Required.
	Token string
	// SafetyLevel bounds mutating operations for this invocation
	// (readonly | readwrite-mine | readwrite-all | dangerously-unrestricted).
	// Empty selects the dtctl default (readwrite-all).
	SafetyLevel config.SafetyLevel
	// MinStability is the stability floor for this invocation: the weakest
	// contract a command or flag may offer and still be reachable
	// (stable | experimental). `development` is rejected — that tier is gated
	// at registration, a stage earlier than the floor, and a session has no
	// opt-in for it.
	//
	// Empty selects SessionDefaultMinStability — `stable`, which is *stricter*
	// than the CLI's default. The difference is deliberate: the CLI's default
	// admits experimental surface because a human or interactive agent reads
	// the `[Experimental]` badge and decides. An embedded caller reads no
	// badge, and a service request is unattended automation by construction —
	// precisely what "may change in any release" is a warning to. A host that
	// wants the wider surface asks for it in this field.
	MinStability config.StabilityLevel
	// StabilityExceptions admit individual below-floor commands and flags,
	// each written as a command path optionally suffixed with one flag
	// ("get breakpoints", "query --decode-snapshots"). Naming a command also
	// admits the flags that are below the floor only because that command is;
	// a flag with a weaker contract of its own needs its own entry.
	//
	// This is the field a host reaches for rather than lowering the floor: a
	// floor of `experimental` grants the entire experimental surface, including
	// flags added to already-allowed stable commands in a later release, which
	// is almost never what a service intended.
	StabilityExceptions []string
	// NoDeprecated makes this invocation refuse every deprecated command and
	// flag, as if the removal release had already happened. It is how a host
	// finds out it still depends on something scheduled to go while that is
	// still a test failure rather than an outage.
	//
	// Orthogonal to MinStability: a deprecated command is stable in shape and
	// passes any floor, it merely has a removal date. Off by default, because
	// a host that has not asked to be broken early should not be.
	NoDeprecated bool
	// Profile, when non-nil, is a command profile the host defines. It works
	// like a profile from a config file and is pinned for the run: an Env
	// entry naming another profile is an error. See config.Profile.Validate.
	Profile *config.Profile

	// Transport, when non-nil, carries every platform request this invocation
	// sends, in place of the process-wide connection pool. It is how a host
	// points a session at a stand-in environment — an httptest server's
	// Client().Transport, or an *http.Transport with its own TLS
	// configuration — without the invocation knowing it is not talking to
	// Dynatrace. Everything above the transport (base URL, bearer token,
	// User-Agent, retries, request-path guard) is unchanged, so the bytes a
	// command prints are the bytes it would print against a real environment.
	//
	// The RoundTripper is shared by every client the invocation builds, and,
	// when the host reuses it, by overlapping invocations: it must be safe for
	// concurrent use, as http.RoundTripper requires.
	Transport http.RoundTripper

	// Headers are extra HTTP headers sent on every request to EnvironmentURL,
	// e.g. a correlation id the host forwards to the platform.
	//
	// Reserved names (see ValidateSessionHeaders) are refused before the run.
	// The headers are hidden from --debug and dropped on redirects to another
	// origin.
	Headers http.Header

	// parseOnly marks the session Parse runs under: it has no environment and
	// no token, and newClientFromConfig refuses it, so a command line analysed
	// without running can never reach the platform or fall back to the host's
	// credentials. The request-shape checks still apply.
	parseOnly bool
}

// SessionDefaultMinStability is the floor a session-backed invocation gets
// when it names none. See Session.MinStability for why it is stricter than the
// CLI default.
const SessionDefaultMinStability = config.StabilityStable

// sessionContextName names the synthesized context. It appears in
// safety-check messages ("Context 'session' does not allow ...").
const sessionContextName = "session"

// newSessionTokenRef generates a per-invocation unpredictable token reference
// name ("session-<16 hex chars>"). A fixed name like "session" would let a
// host-local credential file entry (e.g. oauth:*:session) shadow the inline
// token even after the keyring is disabled.
func newSessionTokenRef() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// crypto/rand failure is exceedingly unlikely; fall back to a fixed
		// suffix that is still distinct from the old constant "session".
		return "session-fallback"
	}
	return "session-" + hex.EncodeToString(buf[:])
}

func (s *Session) validate() error {
	if s.EnvironmentURL == "" && !s.parseOnly {
		return fmt.Errorf("session: EnvironmentURL is required")
	}
	if s.Token == "" && !s.parseOnly {
		return fmt.Errorf("session: Token is required")
	}
	if s.SafetyLevel != "" {
		valid := false
		for _, l := range config.ValidSafetyLevels() {
			if s.SafetyLevel == l {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("session: invalid safety level %q", s.SafetyLevel)
		}
	}
	// Rejected rather than silently defaulted: for a floor, falling back would
	// *widen* the surface the caller asked to restrict.
	//
	// `development` is refused alongside the outright typos, and the message
	// says so rather than leaving it out of the valid list: that tier is gated
	// at registration, one stage earlier than the floor, and a session offers
	// no opt-in for that stage (see sessionScrubbedEnvVars). Accepting it would
	// return an `experimental`-sized surface to a caller who believed it had
	// asked for more.
	if s.MinStability != "" {
		level, err := config.ParseStabilityLevel(string(s.MinStability))
		if err != nil || level == config.StabilityDevelopment {
			return fmt.Errorf("session: invalid minimum stability %q; valid levels are "+
				"experimental, stable (development surface is not reachable from a session)",
				s.MinStability)
		}
	}
	if _, err := stability.ParseExceptions(s.StabilityExceptions); err != nil {
		return fmt.Errorf("session: %w", err)
	}
	if s.Profile != nil {
		if err := s.Profile.Validate(); err != nil {
			return fmt.Errorf("session: %w", err)
		}
	}
	// No header policy here: pkg/engine applies it once, before the run.
	if err := ValidateSessionHeaders(s.Headers, nil); err != nil {
		return fmt.Errorf("session: %w", err)
	}
	return nil
}

// reservedSessionHeaders maps the header names a session may not send to the
// reason they are refused.
var reservedSessionHeaders = map[string]string{
	// Decided by the session.
	"Authorization":       "the session's Token is the credential",
	"Proxy-Authorization": "the session's Token is the credential",
	"Host":                "requests go to the session's EnvironmentURL",

	// Set by dtctl. TestReservedSessionHeadersCoverDtctlsOwn keeps this
	// group in step with the code.
	"Accept":             dtctlSetsIt,
	"Accept-Encoding":    dtctlSetsIt,
	"Content-Type":       dtctlSetsIt,
	"Dt-Client-Context":  dtctlSetsIt,
	"Dt-External-Source": dtctlSetsIt,
	"If-Match":           dtctlSetsIt,
	"Traceparent":        dtctlSetsIt,
	"Tracestate":         dtctlSetsIt,
	"User-Agent":         dtctlSetsIt,

	// Managed by net/http.
	"Content-Length":    netHTTPFramesTheBody,
	"Transfer-Encoding": netHTTPFramesTheBody,
	"Trailer":           netHTTPFramesTheBody,
	"Connection":        hopByHop,
	"Keep-Alive":        hopByHop,
	"Proxy-Connection":  hopByHop,
	"Te":                hopByHop,
	"Upgrade":           hopByHop,
	"Expect":            "net/http acts on it itself",
	"Cookie":            "the client's cookie jar sets it",
	"Referer":           "net/http sets it on redirects",
}

const (
	dtctlSetsIt          = "dtctl sets it itself"
	netHTTPFramesTheBody = "net/http frames the request body itself"
	hopByHop             = "it is a hop-by-hop header, which net/http manages for the connection"
)

// ValidateSessionHeaders returns an error if headers contain an invalid name
// or value, a reserved name, two names that normalize to the same one, or a
// name policy refuses (as a *HeaderRefusedError). Names are normalized by
// ignoring case and treating "_" as "-". A nil policy refuses nothing.
func ValidateSessionHeaders(headers http.Header, policy func(name string) string) error {
	seen := map[string]string{} // normalized name -> name as given
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		if !httpguts.ValidHeaderFieldName(name) {
			return fmt.Errorf("invalid header name %q", name)
		}
		canonical := http.CanonicalHeaderKey(name)
		normalized := normalizeHeaderName(name)
		if first, dup := seen[normalized]; dup {
			return fmt.Errorf("duplicate header %q: same name as %q", name, first)
		}
		seen[normalized] = name
		if reason, reserved := reservedSessionHeaders[normalized]; reserved {
			return fmt.Errorf("refusing header %s: %s", canonical, reason)
		}
		for _, value := range headers[name] {
			if !httpguts.ValidHeaderFieldValue(value) {
				return fmt.Errorf("invalid value for header %s", canonical)
			}
		}
		if policy != nil {
			if reason := policy(normalized); reason != "" {
				return &HeaderRefusedError{Header: canonical, Reason: reason, Session: true}
			}
		}
	}
	return nil
}

// sendsHeader reports whether the session's Headers carry name, compared by
// normalized name.
func (s *Session) sendsHeader(name string) bool {
	want := normalizeHeaderName(name)
	for key := range s.Headers {
		if normalizeHeaderName(key) == want {
			return true
		}
	}
	return false
}

// withSessionHeaders makes c send headers on requests to environmentURL's
// origin. They are added in the transport, after resty's hooks, so --debug
// never prints them and redirects to other origins don't get them.
func withSessionHeaders(c *client.Client, environmentURL string, headers http.Header) {
	next := c.HTTP().GetClient().Transport
	if next == nil {
		next = http.DefaultTransport
	}
	t := &sessionHeaderTransport{next: next, headers: headers}
	// An unparsable URL matches no request.
	if u, err := url.Parse(environmentURL); err == nil && u.Host != "" {
		t.origin = u
	}
	c.HTTP().SetTransport(t)
}

// sessionHeaderTransport adds session headers to same-origin requests.
type sessionHeaderTransport struct {
	next    http.RoundTripper
	origin  *url.URL
	headers http.Header
}

// RoundTrip adds the headers to a clone: a RoundTripper must not modify req.
func (t *sessionHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.origin == nil || !sameOrigin(req.URL, t.origin) {
		return t.next.RoundTrip(req)
	}
	out := req.Clone(req.Context())
	for name, values := range t.headers {
		key := http.CanonicalHeaderKey(name)
		// Never override a header the request already has.
		if _, set := out.Header[key]; !set {
			out.Header[key] = slices.Clone(values)
		}
	}
	return t.next.RoundTrip(out)
}

// sameOrigin reports whether a and b have the same scheme, host and port.
func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	}
	return ""
}

// syntheticConfig materializes the session as a single-context in-memory
// config, so everything downstream of LoadConfig (client construction, token
// resolution, safety checks) works unchanged. The token is inline in the
// Tokens list — resolution never touches a keyring or credential store.
func (s *Session) syntheticConfig() *config.Config {
	level := s.SafetyLevel
	if level == "" {
		level = config.DefaultSafetyLevel
	}
	floor := s.MinStability
	if floor == "" {
		floor = SessionDefaultMinStability
	}
	tokenRef := newSessionTokenRef()
	cfg := &config.Config{
		APIVersion:     config.CurrentAPIVersion,
		Kind:           "Config",
		CurrentContext: sessionContextName,
		Contexts: []config.NamedContext{{
			Name: sessionContextName,
			Context: config.Context{
				Environment: s.EnvironmentURL,
				TokenRef:    tokenRef,
				SafetyLevel: level,
				// The floor is materialized on the context rather than left to
				// the resolver's default, so a session-backed run states its
				// contract explicitly — `dtctl commands` then reports it, and
				// an embedded agent can tell "does not exist" from "below the
				// floor this deployment accepts".
				MinStability:        floor,
				StabilityExceptions: s.StabilityExceptions,
				NoDeprecated:        s.NoDeprecated,
			},
		}},
		Tokens: []config.NamedToken{{
			Name:  tokenRef,
			Token: s.Token,
		}},
	}
	if s.Profile != nil {
		// A copy, so the config does not share the caller's slice.
		cfg.Profiles = map[string]config.Profile{
			s.Profile.Name: {Description: s.Profile.Description, Commands: slices.Clone(s.Profile.Commands)},
		}
		cfg.Contexts[0].Context.Profile = s.Profile.Name
	}
	// The inline token must win unconditionally; no host credential store should
	// be consulted for a synthetic session config.
	cfg.SealInlineCredentials()
	return cfg
}

// runSession holds the active invocation's session override. Guarded by runMu
// like the rest of the per-invocation state; nil means normal CLI behavior
// (config file + context resolution).
var runSession *Session

// sessionScrubbedEnvVars are unset for the duration of a session-backed
// invocation, so host-level credentials and preferences cannot leak into a
// tenant's request. DTCTL_TOKEN/DT_API_TOKEN/DTCTL_ACCOUNT_TOKEN mirror
// credentialEnvVars (plugin_dispatch.go); DTCTL_CONFIG/DTCTL_CONTEXT would
// repoint config discovery, which a session fully replaces; DTCTL_PROFILE and
// DTCTL_OUTPUT would let the host's preferences shape the request's command
// surface and output format (per-request values are set explicitly via
// RunOptions.Env, which applies after this scrub).
//
// The rest are here because a request's *output bytes* must not depend on the
// host's environment: FORCE_COLOR would inject ANSI escapes into every
// response, NO_COLOR is scrubbed alongside it so colour resolves from the
// invocation alone, and DTCTL_SPILL/DTCTL_SPILL_DIR would re-enable spilling
// (or redirect it) behind the HostDiskSpill capability's back.
// DTCTL_TOKEN_STORAGE selects the credential backend (keyring vs. file); a
// request must never reach any host credential store, so this is scrubbed too.
//
// DTCTL_MIN_STABILITY and DTCTL_DEVELOPMENT (and the retired
// DTCTL_EXPERIMENTAL_* opt-ins, which still switch on signposting) are
// scrubbed for the same reason as DTCTL_PROFILE: they shape which commands
// exist for the invocation, and that is the request's decision, not the host
// process's. Without the scrub a
// variable the host set for its own CLI use would silently widen or narrow
// every tenant's surface, and DTCTL_DEVELOPMENT could register unfinished
// commands into a request that never asked for them. The floor and its
// exceptions are per-request fields on Session instead; there is deliberately
// no request field for development features — a service does not expose
// surface that carries no contract at all.
var sessionScrubbedEnvVars = []string{
	"DTCTL_TOKEN", "DT_API_TOKEN", "DTCTL_ACCOUNT_TOKEN",
	"DTCTL_CONFIG", "DTCTL_CONTEXT", "DTCTL_PROFILE", "DTCTL_OUTPUT",
	"FORCE_COLOR", "NO_COLOR", "DTCTL_SPILL", "DTCTL_SPILL_DIR",
	"DTCTL_TOKEN_STORAGE",
	config.MinStabilityEnvVar, config.DevelopmentEnvVar,
	// Scrubbed for the same reason as the floor: whether a request sees
	// deprecated surface is the request's decision. Left unscrubbed, a host
	// that had set it for its own CLI use would break every tenant's request
	// the moment one of them used a dated command.
	config.NoDeprecatedEnvVar,
	"DTCTL_EXPERIMENTAL_ACCOUNT", "DTCTL_EXPERIMENTAL_SERVE",
}

// applyRunEnvironment installs the invocation's session and environment
// variables and returns a cleanup restoring the previous process state. For a
// serialized invocation the env mutations are process-wide, which is safe
// because it holds runMu exclusively — but a host application reading the
// same variables concurrently from other goroutines will observe them; hosts
// that care should not share the process with unrelated env consumers. A
// concurrent invocation mutates nothing process-wide (below).
//
// Order matters: session scrubbing first, then opts.Env, so an embedding
// caller can explicitly re-grant a variable the scrub removed.
func applyRunEnvironment(ctx context.Context, opts RunOptions) (cleanup func(), err error) {
	if opts.Session != nil {
		if err := opts.Session.validate(); err != nil {
			// A Session the caller filled in wrongly: validation_error, by
			// type rather than by the words of the message.
			return nil, &invalidInputError{err: err}
		}
		if p := opts.Session.Profile; p != nil {
			if v := opts.Env[config.ProfileEnvVar]; v != "" && v != p.Name {
				return nil, fmt.Errorf("session: Env sets %s=%q, but the session defines profile %q",
					config.ProfileEnvVar, v, p.Name)
			}
		}
	}

	// A concurrent invocation records its
	// environment on itself instead of calling os.Setenv, because the process
	// environment is shared and a scrub applied for one tenant would blank the
	// variable for every other in-flight request. The overlay is read back by
	// cmd.getenv/lookupEnv, and by sdk/session through the Config each
	// invocation gets (withInvocationEnv); a DTCTL_* read through os.Getenv
	// anywhere else sees the host's value instead
	// (TestConcurrentRequestDecidesItsOwnSurface).
	inv := current(ctx)
	concurrent := inv != nil && inv.concurrent
	if concurrent && inv.env == nil {
		inv.env = make(map[string]envValue, len(sessionScrubbedEnvVars)+len(opts.Env)+1)
	}

	var saved []envSnapshot
	set := func(key, value string) {
		if concurrent {
			inv.env[key] = envValue{value: value, present: true}
			return
		}
		saved = append(saved, snapshotEnv(key))
		_ = os.Setenv(key, value)
	}
	unset := func(key string) {
		if concurrent {
			inv.env[key] = envValue{}
			return
		}
		saved = append(saved, snapshotEnv(key))
		_ = os.Unsetenv(key)
	}

	if opts.Session != nil {
		for _, key := range sessionScrubbedEnvVars {
			unset(key)
		}
		// The synthetic config carries the token inline; keep resolution away
		// from the host OS keyring entirely (deterministic, and a service must
		// never read or populate host credential stores on a tenant's behalf).
		set(config.EnvDisableKeyring, "1")
	}
	for key, value := range opts.Env {
		set(key, value)
	}
	// Pinned here, so it holds for every caller of Run and Parse. An Env
	// entry naming another profile was refused above.
	if opts.Session != nil && opts.Session.Profile != nil {
		set(config.ProfileEnvVar, opts.Session.Profile.Name)
	}

	if concurrent {
		// The session already lives on the invocation (set in Run); the
		// filesystem joins it, and vfsEnv hands each consumer this invocation's
		// own rather than whatever the process has installed globally.
		inv.fs = opts.FS
		return func() {}, nil
	}

	runSession = opts.Session
	prevFS := vfs.SetActive(opts.FS)
	return func() {
		vfs.SetActive(prevFS)
		runSession = nil
		// Restore in reverse so an opts.Env entry that overrode a scrub
		// unwinds through the scrub back to the original host value.
		for i := len(saved) - 1; i >= 0; i-- {
			saved[i].restore()
		}
	}, nil
}

type envSnapshot struct {
	key     string
	value   string
	present bool
}

func snapshotEnv(key string) envSnapshot {
	value, present := os.LookupEnv(key)
	return envSnapshot{key: key, value: value, present: present}
}

func (e envSnapshot) restore() {
	if e.present {
		_ = os.Setenv(e.key, e.value)
	} else {
		_ = os.Unsetenv(e.key)
	}
}
