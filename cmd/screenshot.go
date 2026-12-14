package cmd

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/resources/document"
	"github.com/Dynatrace/dtctl/pkg/stability"
)

// screenshotSince is the release that introduced --screenshot.
const screenshotSince = "0.50.0"

// screenshotOptions configures a headless-browser capture.
type screenshotOptions struct {
	URL    string
	Output string // user-named path; extension picks png or jpg
	Width  int
	Height int
	Wait   time.Duration // time the page gets to load its data before capture
	Token  string        // dtctl's bearer token, injected for the environment's origins
}

// screenshotFormat returns "png" or "jpeg" for the output path's extension.
func screenshotFormat(path string) (string, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "png", nil
	case ".jpg", ".jpeg":
		return "jpeg", nil
	case ".pdf":
		return "pdf", nil
	}
	return "", fmt.Errorf("--screenshot: unsupported file extension %q (use .png, .jpg, .jpeg or .pdf)", filepath.Ext(path))
}

// findChrome locates a Chrome/Chromium binary. DTCTL_CHROME overrides the search.
func findChrome(ctx context.Context) (string, error) {
	if p := getenv(ctx, "DTCTL_CHROME"); p != "" {
		return p, nil
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		candidates = []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		}
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome", "microsoft-edge"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no Chrome/Chromium found; install one or set DTCTL_CHROME to its path")
}

// captureScreenshot renders opts.URL in headless Chrome and writes the image to
// opts.Output through the vfs seam. The browser is authenticated with dtctl's
// own token (see screenshotTokenHost), so no separate browser sign-in is needed.
//
// This is the HeadlessBrowser gateway: it is the only place the screenshot
// feature spawns a subprocess or touches the host disk (Chrome's throwaway
// profile directory, removed when the capture ends), so an embedded invocation
// that grants no capability can never reach either. An embedded invocation
// granted one (engine.WithHeadlessBrowser) attaches to the host's browser
// through BrowserURL and still spawns nothing.
func captureScreenshot(ctx context.Context, opts screenshotOptions) error {
	if !currentCaps(ctx).HeadlessBrowser {
		return &CapabilityError{Feature: "headless browser screenshots (--screenshot)"}
	}
	format, err := screenshotFormat(opts.Output)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, opts.Wait+60*time.Second)
	defer cancel()
	bctx, cancelB, err := newScreenshotBrowser(runCtx, currentCaps(ctx).BrowserURL, opts)
	if err != nil {
		return err
	}
	defer cancelB()

	// Every request the page makes is paused here. One for the environment's
	// own origins carries the bearer token, added in memory: it never touches
	// disk or the command line. Any other is failed, so a dashboard cannot
	// make the browser fetch from a host the caller did not name, such as a
	// service on the network the browser runs in.
	origin, err := url.Parse(opts.URL)
	if err != nil {
		return err
	}
	var blockedMu sync.Mutex
	blocked := map[string]bool{}
	_, err = chromedp.Run(bctx, chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		err := chromedp.Listen(ctx, func(ev any) {
			e, ok := ev.(*fetch.EventRequestPaused)
			if !ok {
				return
			}
			// Listeners must not run commands themselves.
			go func() {
				u, err := url.Parse(e.Request.URL)
				if err != nil || !screenshotTokenHost(u.Host, origin.Host) {
					if err == nil {
						blockedMu.Lock()
						blocked[u.Host] = true
						blockedMu.Unlock()
					}
					_, _ = cdp.Call(ctx, t, fetch.FailRequest, fetch.FailRequestParams{
						RequestID: e.RequestID, ErrorReason: network.ErrorReasonBlockedByClient,
					})
					return
				}
				params := fetch.ContinueRequestParams{RequestID: e.RequestID}
				if opts.Token != "" {
					params.Headers = []*fetch.HeaderEntry{{Name: "Authorization", Value: "Bearer " + opts.Token}}
					for k, v := range e.Request.Headers {
						if !strings.EqualFold(k, "Authorization") {
							params.Headers = append(params.Headers, &fetch.HeaderEntry{Name: k, Value: fmt.Sprint(v)})
						}
					}
				}
				_, _ = cdp.Call(ctx, t, fetch.ContinueRequest, params)
			}()
		})
		if err != nil {
			return err
		}
		_, err = cdp.Call(ctx, t, fetch.Enable, fetch.EnableParams{})
		return err
	}))
	if err != nil {
		return fmt.Errorf("headless browser failed: %w", err)
	}

	err = chromedp.Do(bctx,
		chromedp.EmulateViewport(int64(opts.Width), int64(opts.Height)),
		chromedp.Navigate(opts.URL),
		chromedp.Sleep(opts.Wait),
	)
	if err != nil {
		return fmt.Errorf("headless browser failed: %w", err)
	}
	var data []byte
	if format == "pdf" {
		data, err = chromedp.Run(bctx, printPDF(opts.Width, opts.Height))
	} else {
		data, err = chromedp.Run(bctx, chromedp.CaptureScreenshot())
	}
	if err != nil {
		return fmt.Errorf("headless browser failed: %w", err)
	}

	if format == "jpeg" {
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("decoding screenshot: %w", err)
		}
		data, err = encodeJPEG(img)
		if err != nil {
			return err
		}
	}
	if err := vfsEnv(ctx).WriteFile(opts.Output, data, 0o644); err != nil {
		return err
	}
	blockedMu.Lock()
	defer blockedMu.Unlock()
	if len(blocked) > 0 {
		hosts := make([]string, 0, len(blocked))
		for h := range blocked {
			hosts = append(hosts, h)
		}
		sort.Strings(hosts)
		fmt.Fprintf(currentStderr(ctx), "Blocked requests to hosts outside the environment: %s\n", strings.Join(hosts, ", "))
	}
	return nil
}

// newScreenshotBrowser returns a chromedp context for one capture. With
// browserURL it attaches to that running browser and opens a browser context of
// its own, disposed with the returned cancel, so nothing of the capture
// outlives it or reaches another caller's. Otherwise it starts a local
// Chrome/Chromium with a throwaway profile.
func newScreenshotBrowser(ctx context.Context, browserURL string, opts screenshotOptions) (context.Context, context.CancelFunc, error) {
	if browserURL != "" {
		allocCtx, cancelAlloc := remote.NewAllocator(ctx, browserURL)
		parent, cancelParent := chromedp.NewContext(allocCtx)
		// Connect to the browser without opening a tab in its default
		// context, which every caller of that browser shares.
		if err := chromedp.ListenBrowser(parent, func(any) {}); err != nil {
			cancelParent()
			cancelAlloc()
			return nil, nil, fmt.Errorf("connecting to the headless browser: %w", err)
		}
		bctx, cancelB := chromedp.NewContext(parent, chromedp.WithNewBrowserContext())
		return bctx, func() { cancelB(); cancelParent(); cancelAlloc() }, nil
	}

	chrome, err := findChrome(ctx)
	if err != nil {
		return nil, nil, err
	}
	allocOpts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	allocOpts = append(allocOpts,
		chromedp.ExecPath(chrome),
		chromedp.WindowSize(opts.Width, opts.Height),
		// Dynatrace apps run in a cross-site sandbox iframe. With site
		// isolation Chrome puts it in its own process and CDP target, out of
		// reach of the page's request interception, so it would load without
		// the token. This browser is private to the capture and only ever
		// shows the environment, so keeping frames in one process is safe.
		// A browser attached to with BrowserURL must be started this way.
		chromedp.Flag("disable-site-isolation-trials", true),
		chromedp.Flag("disable-features", "IsolateOrigins,site-per-process"),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, allocOpts...)
	bctx, cancelB := chromedp.NewContext(allocCtx)
	return bctx, func() { cancelB(); cancelAlloc() }, nil
}

// printPDF prints the page as a one-page PDF the size of the viewport, with
// screen (not print) styles, so it shows what the PNG would.
func printPDF(width, height int) chromedp.Action[[]byte] {
	return func(ctx context.Context, t *chromedp.Target) ([]byte, error) {
		if _, err := cdp.Call(ctx, t, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Media: "screen"}); err != nil {
			return nil, err
		}
		zero, yes := 0.0, true
		r, err := cdp.Call(ctx, t, page.PrintToPDF, page.PrintToPDFParams{
			PrintBackground: &yes,
			PaperWidth:      float64(width) / 96, // CSS pixels are 1/96 inch
			PaperHeight:     float64(height) / 96,
			MarginTop:       &zero,
			MarginBottom:    &zero,
			MarginLeft:      &zero,
			MarginRight:     &zero,
			PageRanges:      "1",
		})
		if err != nil {
			return nil, err
		}
		return r.Data, nil
	}
}

func encodeJPEG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		return nil, fmt.Errorf("encoding jpeg: %w", err)
	}
	return buf.Bytes(), nil
}

// addScreenshotFlags adds the experimental screenshot flags to get dashboards.
func addScreenshotFlags(c *cobra.Command) {
	c.Flags().String("screenshot", "", "save a screenshot of the dashboard to this file (.png, .jpg or .pdf); needs Chrome/Chromium (experimental)")
	c.Flags().Int("screenshot-width", 1600, "screenshot width in pixels")
	c.Flags().Int("screenshot-height", 1200, "screenshot height in pixels")
	c.Flags().Duration("screenshot-wait", 15*time.Second, "time the dashboard gets to load its data before capture")
	for _, n := range []string{"screenshot", "screenshot-width", "screenshot-height", "screenshot-wait"} {
		stability.MarkFlag(c, n, stability.Experimental, screenshotSince)
	}
}

// screenshotDashboard resolves the dashboard's UI URL and captures it.
func screenshotDashboard(cmd *cobra.Command, baseURL, token, id, out string) error {
	f := cmd.Flags()
	w, _ := f.GetInt("screenshot-width")
	h, _ := f.GetInt("screenshot-height")
	wait, _ := f.GetDuration("screenshot-wait")
	if w <= 0 || h <= 0 {
		return fmt.Errorf("--screenshot-width and --screenshot-height must be positive")
	}
	u := document.UIURL(baseURL, "dashboard", id)
	if err := captureScreenshot(cmdContext(cmd), screenshotOptions{
		URL: u, Output: out, Width: w, Height: h, Wait: wait, Token: token,
	}); err != nil {
		return err
	}
	fmt.Fprintf(currentStderr(cmdContext(cmd)), "Screenshot of %s written to %s\n", u, out)
	return nil
}

// screenshotTokenHost reports whether host belongs to the environment served at
// envHost: the environment itself, or one of its app-sandbox origins, which the
// platform serves as "<app-hash>--<tenant>.<region>.<domain>". The token is
// only ever sent to these, never to third-party hosts the page may load.
func screenshotTokenHost(host, envHost string) bool {
	if host == envHost {
		return true
	}
	hl, el := strings.Split(host, "."), strings.Split(envHost, ".")
	if len(hl) < 3 || len(el) < 3 {
		return false
	}
	// same registrable suffix (last three labels, e.g. apps.example.com)
	for i := 1; i <= 3; i++ {
		if hl[len(hl)-i] != el[len(el)-i] {
			return false
		}
	}
	parts := strings.Split(hl[0], "--")
	return len(parts) == 2 && parts[1] == el[0]
}
