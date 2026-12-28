package httpclient

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"

	"github.com/Dynatrace/dtctl/sdk/agentmode"
	"github.com/Dynatrace/dtctl/sdk/auth"
)

// Client is an HTTP client for Dynatrace APIs.
type Client struct {
	http            *resty.Client
	baseURL         string
	token           string
	logger          Logger
	retryConfigured bool
}

// Option configures a Client.
type Option func(*Client)

// WithToken sets the authentication token. The auth scheme (Bearer vs Api-Token)
// is determined automatically from the token prefix.
func WithToken(token string) Option {
	return func(c *Client) {
		c.token = token
	}
}

// WithRetry sets how often, and with what backoff, a failed request is
// retried. maxRetries is the number of attempts after the first; 0 disables
// retries entirely. waitTime and maxWaitTime bound the jittered exponential
// backoff between attempts.
//
// WithRetry changes only the budget, not which requests qualify: a request is
// retried only when [IsRetryable] says it is safe to send again, so a POST or
// PATCH that fails with a 5xx or a dropped connection is never resent, however
// high maxRetries is. To retry one specific non-idempotent request anyway, add
// a request-level condition with resty's Request.AddRetryCondition; it is
// consulted before the client's.
func WithRetry(maxRetries int, waitTime, maxWaitTime time.Duration) Option {
	return func(c *Client) {
		c.retryConfigured = true
		c.http.SetRetryCount(maxRetries)
		c.http.SetRetryWaitTime(waitTime)
		c.http.SetRetryMaxWaitTime(maxWaitTime)
	}
}

// WithTimeout sets the request timeout.
func WithTimeout(d time.Duration) Option {
	return func(c *Client) {
		c.http.SetTimeout(d)
	}
}

// WithUserAgent sets the User-Agent header prefix. AI agent detection
// suffix is appended automatically.
func WithUserAgent(ua string) Option {
	return func(c *Client) {
		fullUA := ua
		if aiSuffix := agentmode.UserAgentSuffix(); aiSuffix != "" {
			fullUA += aiSuffix
		}
		c.http.SetHeader("User-Agent", fullUA)
	}
}

// WithLogger sets the logger for debug output. A nil logger is ignored.
func WithLogger(l Logger) Option {
	return func(c *Client) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithHTTPProxy sets an HTTP proxy URL.
func WithHTTPProxy(proxyURL string) Option {
	return func(c *Client) {
		c.http.SetProxy(proxyURL)
	}
}

// WithTransport sets a custom http.RoundTripper, useful for injecting
// OpenTelemetry or other middleware.
func WithTransport(rt http.RoundTripper) Option {
	return func(c *Client) {
		c.http.SetTransport(rt)
	}
}

// noopRestyLogger discards all resty-internal log output.
type noopRestyLogger struct{}

func (noopRestyLogger) Errorf(string, ...interface{}) {}
func (noopRestyLogger) Warnf(string, ...interface{})  {}
func (noopRestyLogger) Debugf(string, ...interface{}) {}

// New creates a new Dynatrace HTTP client.
//
// The baseURL is required (e.g. "https://abc.apps.dynatrace.com").
// At minimum, provide WithToken to authenticate requests.
//
// Retries are on by default: up to 3 retries, with jittered exponential
// backoff from 1s up to 10s between attempts. Use [WithRetry] to change that,
// or WithRetry(0, 0, 0) for a single attempt.
//
// Only requests that are safe to send again are retried (see [IsRetryable]):
// idempotent methods (GET, HEAD, OPTIONS, TRACE, PUT, DELETE) on a 5xx or a
// transport error, and any method on a 429, on a 503 with Retry-After, or
// when the connection could not be established. A POST or PATCH that fails
// with any other 5xx or transport error is returned to the caller after one
// attempt, because the server may already have acted on it.
func New(baseURL string, opts ...Option) (*Client, error) {
	if baseURL == "" {
		return nil, fmt.Errorf("base URL is required")
	}

	c := &Client{
		http:    GuardRequestPaths(resty.New()),
		baseURL: baseURL,
		logger:  noopLogger{},
	}

	// Apply options
	for _, opt := range opts {
		opt(c)
	}

	// Configure resty
	c.http.
		SetLogger(&noopRestyLogger{}).
		SetBaseURL(baseURL).
		SetHeader("Accept-Encoding", "gzip")

	// Set auth if token provided
	if c.token != "" {
		c.http.SetAuthScheme(auth.AuthScheme(c.token))
		c.http.SetAuthToken(c.token)
	}

	// Set defaults if not overridden by WithRetry
	if !c.retryConfigured {
		c.http.SetRetryCount(3)
		c.http.SetRetryWaitTime(1 * time.Second)
		c.http.SetRetryMaxWaitTime(10 * time.Second)
	}
	// Multipart bodies are one-shot readers, so rewind them before a retry
	c.http.SetRetryResetReaders(true)
	c.http.AddRetryCondition(func(r *resty.Response, err error) bool {
		retry := IsRetryable(r, err)
		if retry {
			if err != nil {
				c.logger.Debugf("retrying request due to error: %v", err)
			} else {
				c.logger.Debugf("retrying request due to status %d", r.StatusCode())
			}
		}
		return retry
	})

	if c.http.GetClient().Timeout == 0 {
		c.http.SetTimeout(6 * time.Minute)
	}

	c.logger.Debugf("initialized HTTP client for %s", baseURL)

	return c, nil
}

// HTTP returns the underlying resty client for advanced use cases.
// Prefer the typed methods (Do, GetJSON, etc.) when possible.
func (c *Client) HTTP() *resty.Client {
	return c.http
}

// SetToken updates the authentication token.
func (c *Client) SetToken(token string) {
	c.token = token
	c.http.SetAuthScheme(auth.AuthScheme(token))
	c.http.SetAuthToken(token)
}

// BaseURL returns the configured base URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

var sensitiveHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"api-token":           true,
	"x-api-key":           true,
	"cookie":              true,
	"set-cookie":          true,
}

// IsSensitiveHeader reports whether a header's value must be redacted in
// debug output. Matching is case-insensitive.
func IsSensitiveHeader(name string) bool {
	return sensitiveHeaders[strings.ToLower(name)]
}

// sdkKeySecret matches a Feature Management SDK key,
// {token}.{platform}_{geo}_{publicRandom}.{secret}_{sha1}. The first two
// dot-separated parts are the key's public, log-safe identifier; the rest is
// the credential.
var sdkKeySecret = regexp.MustCompile(`(dt[0-9]{2}\.(?:web|mobile|server)_[a-z]{2}_[a-zA-Z0-9]{10,})\.[a-f0-9]{32,}_[a-f0-9]{10,}`)

// dynatraceTokenSecret matches a Dynatrace access token or OAuth client
// secret, dt0x00.{public id}.{secret}, wherever it appears.
var dynatraceTokenSecret = regexp.MustCompile(`\b(dt0[a-z][0-9]{2}\.[A-Za-z0-9]{24})\.[A-Za-z0-9]{64}\b`)

var authSchemeValue = regexp.MustCompile(`(?i)\b(Bearer|Api-Token)(\s+)[^\s"\\,]+`)

var jsonStringField = regexp.MustCompile(`"([A-Za-z0-9_.\-]+)"(\s*:\s*)"((?:[^"\\]|\\.)*)"`)

var formSecretField = regexp.MustCompile(`(?i)(^|[?&#;,\s"])(client_secret|refresh_token|access_token|id_token|code_verifier|password|token|api-token)=([^&\s"\\]+)`)

// nonSecretTokenNames end in "token" but carry no credential.
var nonSecretTokenNames = map[string]bool{
	"requesttoken":      true,
	"pagetoken":         true,
	"nextpagetoken":     true,
	"continuationtoken": true,
	"messagetoken":      true,
	"evaluationtoken":   true,
}

// isSecretFieldName reports whether a JSON member name names a credential.
// tokenName and tokenRef do not.
func isSecretFieldName(name string) bool {
	n := strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(name))
	if len(n) > 1 && strings.HasSuffix(n, "s") {
		n = strings.TrimSuffix(n, "s")
	}
	switch {
	case strings.Contains(n, "secret"), strings.Contains(n, "password"), strings.Contains(n, "passphrase"):
		return true
	case strings.HasSuffix(n, "privatekey"), strings.HasSuffix(n, "apikey"):
		return true
	case strings.HasSuffix(n, "token"):
		return !nonSecretTokenNames[n]
	}
	switch n {
	case "credential", "credentials", "authorization", "cookie":
		return true
	}
	return false
}

// RedactSecrets removes credentials that travel in URLs and bodies rather
// than headers from debug output. A Feature Management SDK key keeps its
// public identifier, so a log still says which key was involved. Every
// verbose logger applies it to the URL and both bodies.
func RedactSecrets(s string) string {
	s = sdkKeySecret.ReplaceAllString(s, "$1.[REDACTED]")
	s = dynatraceTokenSecret.ReplaceAllString(s, "$1.[REDACTED]")
	s = authSchemeValue.ReplaceAllString(s, "$1$2[REDACTED]")
	s = formSecretField.ReplaceAllString(s, "$1$2=[REDACTED]")
	s = jsonStringField.ReplaceAllStringFunc(s, func(m string) string {
		sub := jsonStringField.FindStringSubmatch(m)
		if !isSecretFieldName(sub[1]) || sub[3] == "" {
			return m
		}
		return `"` + sub[1] + `"` + sub[2] + `"[REDACTED]"`
	})
	return redactSecretArrays(s)
}

// redactSecretArrays redacts the string elements of arrays held by a member
// with a secret name, including arrays nested in them but not objects. It is a
// single pass that tolerates truncated or non-JSON text.
func redactSecretArrays(s string) string {
	var sb strings.Builder
	var stack []bool // one entry per open container: true for a secret array
	last := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			end := i + 1
			for end < len(s) && s[end] != '"' {
				if s[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(s) {
				return finishRedaction(&sb, s, last)
			}
			if len(stack) > 0 && stack[len(stack)-1] && end > i+1 {
				sb.WriteString(s[last : i+1])
				sb.WriteString("[REDACTED]")
				last = end
			} else if j := arrayAfterMember(s, end+1); j > 0 && isSecretFieldName(s[i+1:end]) {
				stack = append(stack, true)
				end = j
			}
			i = end
		case '[':
			stack = append(stack, len(stack) > 0 && stack[len(stack)-1])
		case '{':
			stack = append(stack, false)
		case ']', '}':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return finishRedaction(&sb, s, last)
}

// arrayAfterMember returns the index of the '[' opening the value of the member
// whose name ends just before i, or 0 when the value is not an array.
func arrayAfterMember(s string, i int) int {
	i = skipSpace(s, i)
	if i >= len(s) || s[i] != ':' {
		return 0
	}
	i = skipSpace(s, i+1)
	if i >= len(s) || s[i] != '[' {
		return 0
	}
	return i
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

func finishRedaction(sb *strings.Builder, s string, last int) string {
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

// EnableVerboseLogging enables request/response debug logging.
// Level 1: summary. Level 2+: full headers and body (sensitive headers
// redacted, and SDK key secrets in URLs and bodies; see RedactSecrets).
func (c *Client) EnableVerboseLogging(level int, w io.Writer) {
	if level <= 0 || w == nil {
		return
	}

	c.http.SetPreRequestHook(func(_ *resty.Client, req *http.Request) error {
		var sb strings.Builder
		sb.WriteString("===> REQUEST <===\n")
		sb.WriteString(fmt.Sprintf("%s %s\n", req.Method, RedactSecrets(req.URL.String())))
		if level >= 2 {
			sb.WriteString("HEADERS:\n")
			for k, v := range req.Header {
				if IsSensitiveHeader(k) {
					sb.WriteString(fmt.Sprintf("    %s: [REDACTED]\n", k))
				} else {
					sb.WriteString(fmt.Sprintf("    %s: %s\n", k, strings.Join(v, ", ")))
				}
			}
			if bodyText := readRequestBodyForDebug(req); bodyText != "" {
				sb.WriteString(fmt.Sprintf("BODY:\n%s\n", RedactSecrets(bodyText)))
			}
		}
		fmt.Fprint(w, sb.String())
		return nil
	})

	c.http.OnAfterResponse(func(_ *resty.Client, resp *resty.Response) error {
		var sb strings.Builder
		sb.WriteString("===> RESPONSE <===\n")
		sb.WriteString(fmt.Sprintf("STATUS: %s\n", resp.Status()))
		sb.WriteString(fmt.Sprintf("TIME: %s\n", resp.Time()))
		if level >= 2 {
			sb.WriteString("HEADERS:\n")
			for k, v := range resp.Header() {
				if IsSensitiveHeader(k) {
					sb.WriteString(fmt.Sprintf("    %s: [REDACTED]\n", k))
				} else {
					sb.WriteString(fmt.Sprintf("    %s: %s\n", k, strings.Join(v, ", ")))
				}
			}
			sb.WriteString(fmt.Sprintf("BODY:\n%s\n", RedactSecrets(resp.String())))
		}
		fmt.Fprint(w, sb.String())
		return nil
	})
}

func readRequestBodyForDebug(req *http.Request) string {
	if req == nil {
		return ""
	}

	if req.GetBody != nil {
		clone, err := req.GetBody()
		if err == nil && clone != nil {
			defer clone.Close()
			body, readErr := io.ReadAll(clone)
			if readErr == nil && len(body) > 0 {
				return string(body)
			}
		}
	}

	if req.Body == nil {
		return ""
	}

	body, err := io.ReadAll(req.Body)
	if err != nil {
		return ""
	}
	req.Body = io.NopCloser(bytes.NewBuffer(body))

	if len(body) == 0 {
		return ""
	}

	return string(body)
}
