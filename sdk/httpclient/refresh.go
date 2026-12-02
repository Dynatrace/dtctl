package httpclient

import "context"

// noTokenRefreshKey marks a context whose requests do not refresh the token.
type noTokenRefreshKey struct{}

// WithoutTokenRefresh returns a context whose requests are not retried with a
// refreshed token when they get a 401: they fail with the 401 instead. A
// client's refresh runs inside resty's retry decision, which no request
// context bounds, and it can wait on a refresh lock and a token request. A
// request that must end within its context's deadline asks for none.
func WithoutTokenRefresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, noTokenRefreshKey{}, true)
}

// TokenRefreshAllowed reports whether a request with ctx may be retried with a
// refreshed token after a 401 (see WithoutTokenRefresh).
func TokenRefreshAllowed(ctx context.Context) bool {
	off, _ := ctx.Value(noTokenRefreshKey{}).(bool)
	return !off
}
