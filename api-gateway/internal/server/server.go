// Package server is the gateway's HTTP server, a gin router: GraphQL on / (with subscriptions over WebSocket, the graphql-ws
// protocol), GraphiQL on /graphiql outside production, and the probes on /healthz and /readyz.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/99designs/gqlgen/graphql/playground"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/clients"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/gqlerr"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/gqltrace"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/limits"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/loaders"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/reqctx"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/requestid"
)

// KeepAlive is how often an idle subscription socket is pinged, so that proxies do not close it.
const KeepAlive = 15 * time.Second

// Options configure the server.
type Options struct {
	Schema     graphql.ExecutableSchema
	Clients    *clients.Clients
	Logger     *slog.Logger
	Production bool
	// Origins other than the gateway's own whose pages may use the API with the user's cookies
	CORSOrigins []string
	ClientIP    ClientIP
	// Whether to continue the trace named by a request's traceparent header (see Tracing)
	TrustTraceContext bool
}

type contextKey int

const (
	clientIPKey contextKey = iota
	webSocketKey
)

func withClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey, ip)
}

// New is the gateway's HTTP handler: a gin router.
func New(options Options) *gin.Engine {
	clientIP := options.ClientIP
	if clientIP == nil {
		clientIP = TrustProxy("")
	}

	router := gin.New()

	// Paths are matched as they are, as the routes are written: no redirects to another path
	router.RedirectTrailingSlash = false
	router.RedirectFixedPath = false
	// A known path asked with another method is 405 Method Not Allowed, with the Allow header
	router.HandleMethodNotAllowed = true
	// The client's address is taken as TRUST_PROXY says (see Common), never from gin's ClientIP
	_ = router.SetTrustedProxies(nil)

	// Tracing first, so that the request's log line has its trace id
	router.Use(Tracing(options.TrustTraceContext), Common(options.Logger, clientIP))

	router.Any("/", CORS(options.CORSOrigins), CSRF(), LimitBody(), GraphQL(options))
	getOrHead(router, LivenessPath, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	getOrHead(router, ReadinessPath, Readiness(options.Clients, options.Logger))

	if !options.Production {
		// GraphiQL's requests are JSON, which needs no CSRF header, but its schema fetch may be a GET
		getOrHead(router, "/graphiql", gin.WrapH(playground.Handler("GraphiQL", "/",
			playground.WithGraphiqlFetcherHeaders(map[string]string{CSRFHeader: "graphiql"}))))
	}

	return router
}

// getOrHead routes GET and HEAD on a path to a handler.
func getOrHead(router *gin.Engine, path string, handler gin.HandlerFunc) {
	router.Match([]string{http.MethodGet, http.MethodHead}, path, handler)
}

// GraphQL is the GraphQL endpoint.
func GraphQL(options Options) gin.HandlerFunc {
	srv := handler.New(options.Schema)
	limit := int64(BodyLimit)

	srv.AddTransport(&transport.Websocket{
		// Origins are checked before the upgrade (see IsAllowedOrigin)
		Implementation:        transport.CoderWebsocketImplementation{AcceptOptions: coderws.AcceptOptions{InsecureSkipVerify: true}},
		KeepAlivePingInterval: KeepAlive,
		PayloadReadLimit:      &limit,
	})
	srv.AddTransport(transport.Options{AllowedMethods: []string{http.MethodGet, http.MethodPost}})
	srv.AddTransport(transport.GET{})
	srv.AddTransport(transport.POST{})

	srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	srv.Use(limits.Extension{})
	srv.Use(gqltrace.Extension{})

	// In production, the schema is not discoverable: no introspection, no "Did you mean" in errors (see gqlerr)
	if options.Production {
		srv.Use(NoIntrospection{})
	} else {
		srv.Use(extension.Introspection{})
	}

	srv.SetErrorPresenter(gqlerr.Presenter(options.Logger, options.Production))
	srv.SetRecoverFunc(gqlerr.Recover)

	// Each operation over a WebSocket has a request id of its own, for its logs and the calls it makes
	srv.AroundOperations(func(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
		if ws, _ := ctx.Value(webSocketKey).(bool); ws {
			ctx = requestid.With(ctx, requestid.New())
		}

		return next(ctx)
	})

	// Loaders batch and cache the calls to the microservices for one response: a query, or one event of a
	// subscription, so that an event does not see what an earlier one loaded
	srv.AroundResponses(func(ctx context.Context, next graphql.ResponseHandler) *graphql.Response {
		return next(loaders.With(ctx, options.Clients))
	})

	// The root fields of a mutation run one after the other, and each sees the changes of those before it
	srv.AroundRootFields(func(ctx context.Context, next graphql.RootResolver) graphql.Marshaler {
		if op := graphql.GetOperationContext(ctx); op.Operation != nil && op.Operation.Operation == ast.Mutation {
			ctx = loaders.With(ctx, options.Clients)
		}

		return next(ctx)
	})

	return func(c *gin.Context) {
		var w http.ResponseWriter = c.Writer

		r := c.Request
		ip, _ := r.Context().Value(clientIPKey).(string)
		request := &reqctx.Request{ClientIP: ip, Cookies: r.Cookies()}
		ctx := r.Context()

		if isWebSocket(r) {
			// Browsers send cookies with a WebSocket handshake but no CORS preflight
			if !IsAllowedOrigin(r.Header.Get("Origin"), r.Host, options.CORSOrigins) {
				abortWithError(c, http.StatusForbidden, "Origin not allowed")

				return
			}

			ctx = context.WithValue(ctx, webSocketKey, true)
		} else {
			response := reqctx.NewResponse(w)
			request.Response = response
			w = response

			if r.Method == http.MethodGet {
				w = &getOnly{Response: response}
			}
		}

		srv.ServeHTTP(w, r.WithContext(reqctx.With(ctx, request)))
	}
}

// getOnly answers a mutation sent with GET with 405 Method Not Allowed, which gqlgen answers with 406.
type getOnly struct {
	*reqctx.Response
}

func (g *getOnly) WriteHeader(status int) {
	if status == http.StatusNotAcceptable {
		g.Header().Set("Allow", http.MethodPost)
		status = http.StatusMethodNotAllowed
	}

	g.Response.WriteHeader(status)
}
