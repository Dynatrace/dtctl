package cmd

import (
	"context"
	"errors"
	"testing"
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
