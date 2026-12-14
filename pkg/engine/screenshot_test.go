package engine_test

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/engine"
)

// dashboardEnv serves one dashboard: its document over the API and a page at
// its UI URL, so a screenshot has something to render.
func dashboardEnv(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/document/v1/documents/", func(w http.ResponseWriter, r *http.Request) {
		const boundary = "b"
		w.Header().Set("Content-Type", "multipart/form-data; boundary="+boundary)
		fmt.Fprintf(w,
			"--%s\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n"+
				`{"id":"dash-1","name":"Synthetic","type":"dashboard","version":1}`+"\r\n"+
				"--%s\r\nContent-Disposition: form-data; name=\"content\"; filename=\"content.json\"\r\nContent-Type: application/json\r\n\r\n"+
				`{"version":1,"tiles":{}}`+"\r\n--%s--\r\n",
			boundary, boundary, boundary)
	})
	mux.HandleFunc("/ui/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><body style="background:#123456"><h1>dashboard</h1></body></html>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// debugChrome starts a local Chrome as a host's sidecar would, and returns its
// DevTools address. It skips when there is none.
func debugChrome(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("starts a browser")
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"}
	default:
		for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
			if p, err := exec.LookPath(n); err == nil {
				candidates = append(candidates, p)
			}
		}
	}
	chrome := ""
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			chrome = c
			break
		}
	}
	if chrome == "" {
		t.Skip("no Chrome/Chromium")
	}
	dir := t.TempDir()
	c := exec.Command(chrome, "--headless=new", "--no-first-run", "--disable-gpu",
		"--user-data-dir="+dir, "--remote-debugging-port=0",
		"--disable-site-isolation-trials", "--disable-features=IsolateOrigins,site-per-process",
		"about:blank")
	require.NoError(t, c.Start())
	t.Cleanup(func() { _ = c.Process.Kill(); _, _ = c.Process.Wait() })
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
		if lines := strings.Split(string(b), "\n"); err == nil && len(lines) >= 2 && lines[1] != "" {
			return "ws://127.0.0.1:" + lines[0] + lines[1]
		}
	}
	t.Fatal("chrome did not report its DevTools port")
	return ""
}

const screenshotCommand = "get dashboard dash-1 --screenshot dash.png --screenshot-wait 1s --screenshot-width 640 --screenshot-height 480 --plain"

// TestScreenshot_RefusedWithoutBrowser: an Engine built without
// WithHeadlessBrowser keeps granting nothing.
func TestScreenshot_RefusedWithoutBrowser(t *testing.T) {
	env := dashboardEnv(t)
	res, err := engine.New(engine.DefaultLimits()).Execute(context.Background(), engine.Request{
		Command: screenshotCommand, EnvironmentURL: env.URL, Token: "tenant-token",
		// --screenshot is experimental; the engine floor is stable by default.
		MinStability: "experimental",
	})
	require.NoError(t, err)
	require.NotZero(t, res.ExitCode)
	require.Contains(t, string(res.Stdout)+string(res.Stderr), "not available in this environment")
	require.NotContains(t, res.Files, "dash.png")
}

// TestScreenshot_ReachesResultFiles: with a browser attached, the image is
// written to the request's virtual filesystem and returned in Result.Files.
func TestScreenshot_ReachesResultFiles(t *testing.T) {
	browserURL := debugChrome(t)
	env := dashboardEnv(t)

	res, err := engine.New(engine.DefaultLimits(), engine.WithHeadlessBrowser(browserURL)).Execute(context.Background(), engine.Request{
		Command: screenshotCommand, EnvironmentURL: env.URL, Token: "tenant-token",
		// --screenshot is experimental; the engine floor is stable by default.
		MinStability: "experimental",
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)

	cfg, err := png.DecodeConfig(bytes.NewReader(res.Files["dash.png"]))
	require.NoError(t, err)
	require.Equal(t, 640, cfg.Width)
	require.Equal(t, 480, cfg.Height)
}
