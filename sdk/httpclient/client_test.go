package httpclient

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNew_RequiresBaseURL(t *testing.T) {
	_, err := New("")
	if err == nil {
		t.Error("expected error for empty base URL")
	}
}

func TestNew_WithToken(t *testing.T) {
	c, err := New("https://example.com", WithToken("dt0c01.test"))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != "https://example.com" {
		t.Errorf("base URL = %q", c.BaseURL())
	}
}

func TestClient_SetToken(t *testing.T) {
	c, err := New("https://example.com", WithToken("initial"))
	if err != nil {
		t.Fatal(err)
	}
	c.SetToken("dt0c01.new-token")
	// Verify the client still works
	if c.BaseURL() != "https://example.com" {
		t.Error("base URL changed unexpectedly")
	}
}

func TestClient_HTTP(t *testing.T) {
	c, err := New("https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTP() == nil {
		t.Error("HTTP() returned nil")
	}
}

func TestClient_Retry(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c, err := New(srv.URL, WithToken("test-token"), WithRetry(3, 0, 0))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := c.HTTP().R().Get("/test")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode() != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode())
	}
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
}

func TestClient_RetryResendsMultipartBody(t *testing.T) {
	const content = `{"tiles":{"0":{"type":"markdown"}}}`

	attempts := 0
	received := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			// 429, not a 5xx: PATCH is not idempotent, so a 429 is the
			// failure that still gets it resent (see IsRetryable).
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		file, _, err := r.FormFile("content")
		if err != nil {
			t.Errorf("FormFile: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer file.Close()
		body, err := io.ReadAll(file)
		if err != nil {
			t.Errorf("ReadAll: %v", err)
		}
		received = string(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, err := New(srv.URL, WithToken("test-token"), WithRetry(3, 0, 0))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := c.HTTP().R().
		SetMultipartField("content", "content.json", "application/json", bytes.NewReader([]byte(content))).
		Patch("/test")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode() != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode())
	}
	if attempts != 2 {
		t.Errorf("attempts = %d, want 2", attempts)
	}
	if received != content {
		t.Errorf("content = %q, want %q", received, content)
	}
}

// TestClient_BeforeRequestErrorIsNotRetried pins that an error from a
// before-request middleware is returned rather than retried. resty consults the
// retry conditions even for an error it has already marked non-retryable, and
// then dereferences the nil response while preparing the retry — so answering
// "retry" here is a segfault, not a wasted attempt.
func TestClient_BeforeRequestErrorIsNotRetried(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, err := New(srv.URL, WithToken("dt0c01.test"))
	if err != nil {
		t.Fatal(err)
	}

	// A channel cannot be marshalled, so resty's parseRequestBody fails before a
	// transport is involved and the response stays nil.
	if _, err := c.HTTP().R().
		SetHeader("Content-Type", "application/json").
		SetBody(map[string]any{"ch": make(chan int)}).
		Post("/platform/x/v1/y"); err == nil {
		t.Fatal("expected an error from the request body middleware")
	}
}

// A Feature Management SDK key travels in bodies (list and create responses)
// and URLs (delete), where header redaction never sees it. Verbose logs keep
// its public identifier and drop the secret.
func TestVerboseLoggingRedactsSDKKeySecrets(t *testing.T) {
	const (
		public = "dt01.server_us_Abcdefghij"
		key    = public + ".0123456789abcdef0123456789abcdef_0123456789"
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"server":[{"sdkKey":"` + key + `","type":"server"}]}`))
	}))
	defer srv.Close()

	c, err := New(srv.URL, WithToken("dt0c01.test"))
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	c.EnableVerboseLogging(2, &log)
	if _, err := c.HTTP().R().SetBody(map[string]string{"sdkKey": key}).Post("/keys/" + key); err != nil {
		t.Fatal(err)
	}

	got := log.String()
	if strings.Contains(got, "0123456789abcdef0123456789abcdef") {
		t.Fatalf("verbose log contains the SDK key secret:\n%s", got)
	}
	if n := strings.Count(got, public+".[REDACTED]"); n != 3 {
		t.Errorf("want the public identifier kept in the URL, request body and response body (3), got %d:\n%s", n, got)
	}
}

func TestIsSensitiveHeader(t *testing.T) {
	for _, name := range []string{
		"Authorization", "authorization", "Proxy-Authorization", "Api-Token", "api-token",
		"X-API-Key", "Cookie", "Set-Cookie",
	} {
		if !IsSensitiveHeader(name) {
			t.Errorf("IsSensitiveHeader(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"Content-Type", "User-Agent", "Accept"} {
		if IsSensitiveHeader(name) {
			t.Errorf("IsSensitiveHeader(%q) = true, want false", name)
		}
	}
}

func TestVerboseLoggingRedactsSensitiveHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session=resp-secret")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c, err := New(srv.URL, WithToken("dt0c01.auth-secret"))
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	c.EnableVerboseLogging(2, &log)
	if _, err := c.HTTP().R().
		SetHeader("Proxy-Authorization", "Basic proxy-secret").
		SetHeader("Api-Token", "api-token-secret").
		SetHeader("X-Api-Key", "x-api-key-secret").
		SetHeader("Cookie", "session=cookie-secret").
		Get("/x"); err != nil {
		t.Fatal(err)
	}

	got := log.String()
	for _, secret := range []string{"auth-secret", "proxy-secret", "api-token-secret", "x-api-key-secret", "cookie-secret", "resp-secret"} {
		if strings.Contains(got, secret) {
			t.Errorf("verbose log contains %q:\n%s", secret, got)
		}
	}
	for _, name := range []string{"Authorization", "Proxy-Authorization", "Api-Token", "X-Api-Key", "Cookie", "Set-Cookie"} {
		if !strings.Contains(got, name+": [REDACTED]") {
			t.Errorf("want %s redacted in verbose log:\n%s", name, got)
		}
	}
}
