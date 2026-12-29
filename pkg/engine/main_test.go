package engine_test

import (
	"os"
	"testing"

	"github.com/Dynatrace/dtctl/internal/client"
)

// TestMain shortens the HTTP client's retry backoff. Tests here run commands
// against unroutable hosts or untrusted TLS stand-ins, and each such request
// would otherwise wait out the 1s→10s backoff (5-17s per request).
func TestMain(m *testing.M) {
	client.ShortenRetryBackoffForTesting()
	os.Exit(m.Run())
}
