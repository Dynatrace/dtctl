package cmd

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestScreenshotFormat(t *testing.T) {
	for in, want := range map[string]string{"a.png": "png", "a.PNG": "png", "a.jpg": "jpeg", "a.jpeg": "jpeg", "a.pdf": "pdf", "a.PDF": "pdf"} {
		got, err := screenshotFormat(in)
		if err != nil || got != want {
			t.Errorf("screenshotFormat(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := screenshotFormat("a.gif"); err == nil {
		t.Error("expected error for .gif")
	}
}

func TestCaptureScreenshotRequiresCapability(t *testing.T) {
	prev := SetCapabilities(Capabilities{})
	defer SetCapabilities(prev)
	err := captureScreenshot(context.Background(), screenshotOptions{URL: "https://x.invalid", Output: "a.png"})
	var ce *CapabilityError
	if !errors.As(err, &ce) {
		t.Fatalf("want CapabilityError, got %v", err)
	}
}

func TestScreenshotTokenHost(t *testing.T) {
	env := "abc12345.apps.example.invalid"
	for host, want := range map[string]bool{
		"abc12345.apps.example.invalid":              true,  // the environment
		"h4sh--abc12345.eu1.apps.example.invalid":    true,  // its app sandbox
		"h4sh--other999.eu1.apps.example.invalid":    false, // another tenant's sandbox
		"abc12345.apps.example.invalid.evil.invalid": false,
		"h4sh--abc12345.apps.evil.invalid":           false,
		"cdn.thirdparty.invalid":                     false,
		"x--y--abc12345.eu1.apps.example.invalid":    false,
		"abc12345.apps.example.invalid:443":          false,
	} {
		if got := screenshotTokenHost(host, env); got != want {
			t.Errorf("screenshotTokenHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// startDebugChrome runs a local Chrome the way a service's sidecar would: with
// remote debugging and site isolation off. It returns the DevTools address.
func startDebugChrome(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a browser")
	}
	chrome, err := findChrome(context.Background())
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	c := exec.Command(chrome, "--headless=new", "--no-first-run", "--disable-gpu",
		"--user-data-dir="+dir, "--remote-debugging-port=0",
		"--disable-site-isolation-trials", "--disable-features=IsolateOrigins,site-per-process",
		"about:blank")
	if err := c.Start(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _, _ = c.Process.Wait() })

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
		if lines := strings.Split(string(b), "\n"); err == nil && len(lines) >= 2 && lines[1] != "" {
			return "ws://127.0.0.1:" + lines[0] + lines[1]
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("chrome did not report its DevTools port")
	return ""
}

func TestCaptureScreenshotAttachesToBrowserURL(t *testing.T) {
	browserURL := startDebugChrome(t)

	var thirdPartyAuth atomic.Value
	thirdParty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		thirdPartyAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>`))
	}))
	defer thirdParty.Close()

	var envAuth atomic.Value
	env := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		envAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body style="background:#123456"><h1>dashboard</h1><img src="` + thirdParty.URL + `/x.svg"></body></html>`))
	}))
	defer env.Close()

	prev := SetCapabilities(Capabilities{HeadlessBrowser: true, BrowserURL: browserURL})
	defer SetCapabilities(prev)

	out := filepath.Join(t.TempDir(), "shot.png")
	// Twice: a capture closes its own browser context, not the browser it
	// attached to, so the next request can still use it.
	for i := 0; i < 2; i++ {
		err := captureScreenshot(context.Background(), screenshotOptions{
			URL: env.URL + "/ui/apps/dynatrace.dashboards/dashboard/x", Output: out,
			Width: 640, Height: 480, Wait: time.Second, Token: "synthetic-token",
		})
		if err != nil {
			t.Fatalf("capture %d: %v", i+1, err)
		}
	}

	img, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(img))
	if err != nil || cfg.Width != 640 || cfg.Height != 480 {
		t.Fatalf("want a 640x480 PNG, got %v %+v", err, cfg)
	}
	if got, _ := envAuth.Load().(string); got != "Bearer synthetic-token" {
		t.Errorf("environment saw Authorization %q, want the token", got)
	}
	if got, ok := thirdPartyAuth.Load().(string); ok {
		t.Errorf("third-party host was reached (Authorization %q); requests outside the environment must be blocked", got)
	}
}
