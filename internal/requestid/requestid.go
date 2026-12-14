// Package requestid carries the correlation id of a request between services and through a request's call chain.
package requestid

import (
	"context"
	"regexp"

	"github.com/google/uuid"
)

// Key is the gRPC metadata key, and HTTP header, that carries a request's id between services.
const Key = "x-request-id"

// SpanAttribute is the attribute of the span of a request that records its id, to find a trace from a request id
// (the X-Request-Id a client was answered with).
const SpanAttribute = "request.id"

// Printable, without spaces, and short: the id comes from another process (in the end, from a client), and goes into
// every log line of the request.
var valid = regexp.MustCompile(`^[\w.:-]{1,128}$`)

type contextKey struct{}

// From is the request id that came with a call, if it is usable, or a new one.
func From(value string) string {
	if valid.MatchString(value) {
		return value
	}

	return uuid.NewString()
}

// New is a new request id.
func New() string {
	return uuid.NewString()
}

// With returns a context that carries the request id.
func With(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// Get is the id of the request being handled, or "".
func Get(ctx context.Context) string {
	if ctx == nil {
		return ""
	}

	id, _ := ctx.Value(contextKey{}).(string)

	return id
}
