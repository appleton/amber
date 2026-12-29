package methods

import (
	"context"
)

// PrimaryClientOrigin identifies the primary (stdio/TCP) client connection.
// Remote WebSocket connections carry "remote:<deviceID>/<connUUID>" origins.
// Mirrors remoteaccess.PrimaryOrigin; defined here so packages that must not
// import remoteaccess (acpproxy) can reason about request origins.
const PrimaryClientOrigin = "primary"

type clientOriginKey struct{}

// WithClientOrigin records which client connection a request arrived on.
func WithClientOrigin(ctx context.Context, originID string) context.Context {
	return context.WithValue(ctx, clientOriginKey{}, originID)
}

// ClientOriginFromContext returns the request's originating client connection
// ID, defaulting to the primary connection for contexts without one.
func ClientOriginFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(clientOriginKey{}).(string); ok && v != "" {
		return v
	}
	return PrimaryClientOrigin
}
