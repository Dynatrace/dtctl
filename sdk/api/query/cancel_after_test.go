package query

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
	"github.com/Dynatrace/dtctl/sdk/session"
)

// TestCancelAfterDoesNotWaitForATokenRefresh: the cancel sent once a caller
// has gone ends within its bound even when it gets a 401 on a client whose
// token refresh stalls. The refresh runs inside resty's retry decision, which
// the cancel's context does not bound, so the cancel asks for none.
func TestCancelAfterDoesNotWaitForATokenRefresh(t *testing.T) {
	var cancels atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == basePath+":cancel" {
			cancels.Add(1)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)

	stalled := make(chan struct{})
	t.Cleanup(func() { close(stalled) })
	var refreshes atomic.Int32
	c, err := session.NewClient(srv.URL, "expired")
	if err != nil {
		t.Fatal(err)
	}
	c.EnableTokenRefresh(func(string) (string, error) {
		refreshes.Add(1)
		<-stalled // a refresh lock held elsewhere, or a token endpoint that does not answer
		return "fresh", nil
	})
	h := NewHandler(httpclient.Wrap(c.HTTP()))

	gone, leave := context.WithCancel(context.Background())
	leave()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.cancelAfter(gone, "tok-1")
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the cancel waited on a stalled token refresh")
	}
	if got := cancels.Load(); got != 1 {
		t.Errorf("cancels sent = %d, want 1", got)
	}
	if got := refreshes.Load(); got != 0 {
		t.Errorf("token refreshes = %d, want 0", got)
	}
}
