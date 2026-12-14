package server

import (
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel/propagation"
)

// ServiceName is the gateway's name in its traces (the server spans' instrumentation names it).
const ServiceName = "api-gateway"

// Tracing starts the server span of each request, the root of the request's trace: the GraphQL operation, the calls
// to the microservices and the Redis commands are its children.
//
// The gateway is the edge of the system, so by default it starts a new trace for every request rather than continue
// one that the client names in a traceparent header: a client must not pick the trace ids, or force sampling. With
// trustIncoming (TRUST_TRACE_CONTEXT=true, behind a proxy that traces and replaces the client's headers) it continues
// the incoming trace and keeps its baggage.
//
// The probes are not traced, and neither are WebSocket connections, which last as long as the client keeps them: each
// operation over a WebSocket is a trace of its own (see GraphQL).
func Tracing(trustIncoming bool) gin.HandlerFunc {
	options := []otelgin.Option{
		otelgin.WithFilter(func(r *http.Request) bool {
			return !slices.Contains(unloggedPaths, r.URL.Path) && !isWebSocket(r)
		}),
	}

	if !trustIncoming {
		options = append(options, otelgin.WithPropagators(propagation.NewCompositeTextMapPropagator()))
	}

	return otelgin.Middleware(ServiceName, options...)
}
