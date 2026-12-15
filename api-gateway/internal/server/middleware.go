package server

import (
	"bytes"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/benjsicam/react-golang-graphql-microservices/internal/requestid"
)

// CSRFHeader is the header that lets a request that is not JSON (a GET, or a form or multipart POST) through CSRF
// prevention. Browsers only add a custom header to a cross-site request after a CORS preflight, which only allowed
// origins pass.
const CSRFHeader = "x-graphql-yoga-csrf"

// BodyLimit is the largest request body, and WebSocket message, the API accepts.
const BodyLimit = 1024 * 1024

// The paths of the probes, which do not log their requests.
const (
	LivenessPath  = "/healthz"
	ReadinessPath = "/readyz"
)

var unloggedPaths = []string{LivenessPath, ReadinessPath}

// What a span records in place of a value that must not leave the gateway.
const redacted = "REDACTED"

// Security headers, as helmet sets them by default. The only page, GraphiQL, loads its scripts from a CDN and inline,
// so no Content-Security-Policy.
var securityHeaders = map[string]string{
	"Cross-Origin-Opener-Policy":        "same-origin",
	"Cross-Origin-Resource-Policy":      "same-origin",
	"Origin-Agent-Cluster":              "?1",
	"Referrer-Policy":                   "no-referrer",
	"Strict-Transport-Security":         "max-age=31536000; includeSubDomains",
	"X-Content-Type-Options":            "nosniff",
	"X-Dns-Prefetch-Control":            "off",
	"X-Download-Options":                "noopen",
	"X-Frame-Options":                   "SAMEORIGIN",
	"X-Permitted-Cross-Domain-Policies": "none",
	"X-Xss-Protection":                  "0",
}

// Common sets up every request: its id (the X-Request-Id a proxy or the client sent, if usable, or a new one), which
// its response tells, the security headers, and one log line once it is answered (info, warn for 4xx, error for 5xx),
// with the client's address as TRUST_PROXY says to take it.
func Common(logger *slog.Logger, clientIP ClientIP) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		r := c.Request
		id := requestid.From(r.Header.Get(requestid.Key))
		ip := clientIP(r)

		for key, value := range securityHeaders {
			c.Header(key, value)
		}

		c.Header(requestid.Key, id)

		ctx := withClientIP(requestid.With(r.Context(), id), ip)
		c.Request = r.WithContext(ctx)

		// The request's span (see Tracing) takes the client's address as TRUST_PROXY says, not from any
		// X-Forwarded-For, and never the query string: a GET's variables can hold personal data
		span := trace.SpanFromContext(ctx)
		span.SetAttributes(semconv.ClientAddress(ip), attribute.String(requestid.SpanAttribute, id))

		if r.URL.RawQuery != "" {
			span.SetAttributes(semconv.URLQuery(redacted))
		}

		c.Next()

		if slices.Contains(unloggedPaths, r.URL.Path) {
			return
		}

		// A WebSocket handshake is 101 Switching Protocols, which gin records before the connection is hijacked
		status := c.Writer.Status()

		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		} else if status >= 400 {
			level = slog.LevelWarn
		}

		logger.LogAttrs(ctx, level, "request completed",
			slog.Group("req",
				slog.String("method", r.Method),
				slog.String("url", r.URL.Path),
				slog.String("remoteAddress", ip),
				slog.String("userAgent", r.UserAgent()),
			),
			slog.Group("res", slog.Int("statusCode", status)),
			slog.Int64("durationMs", time.Since(start).Milliseconds()),
		)
	}
}

// IsAllowedOrigin tells whether a request from a browser page at origin may use the API: the page is the gateway's
// own (GraphiQL), or on an allowed origin. Requests without an Origin header do not come from a cross-site page.
func IsAllowedOrigin(origin, host string, allowed []string) bool {
	if origin == "" || slices.Contains(allowed, origin) {
		return true
	}

	parsed, err := url.Parse(origin)

	return err == nil && parsed.Host != "" && parsed.Host == host
}

// CORS answers cross-origin requests to the GraphQL endpoint: with credentials for an allowed origin, and with nothing
// for any other, so that the browser refuses to share the response.
func CORS(allowed []string) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.Writer.Header()

		// Whether a response may be shared depends on the Origin header
		header.Add("Vary", "Origin")

		origin := c.GetHeader("Origin")
		ok := origin != "" && slices.Contains(allowed, origin)

		if ok {
			header.Set("Access-Control-Allow-Origin", origin)
			header.Set("Access-Control-Allow-Credentials", "true")
		}

		if c.Request.Method == http.MethodOptions {
			if ok {
				header.Set("Access-Control-Allow-Methods", "GET, POST")
				header.Set("Access-Control-Allow-Headers", "content-type, "+CSRFHeader)
				header.Set("Access-Control-Max-Age", "600")
			}

			c.AbortWithStatus(http.StatusNoContent)

			return
		}

		c.Next()
	}
}

// Content types a cross-site page can send without a CORS preflight.
var simpleContentTypes = []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"}

// CSRF refuses a request a cross-site page could send without a CORS preflight (a GET, or a POST that is not JSON)
// unless it carries the CSRF header, which such a page cannot add. JSON requests and WebSocket handshakes (whose
// origin is checked) pass.
func CSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader(CSRFHeader) == "" && !isWebSocket(c.Request) && isNonPreflighted(c.Request) {
			abortWithError(c, http.StatusForbidden, "Required CSRF header(s) not present")

			return
		}

		c.Next()
	}
}

func isNonPreflighted(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return true
	case http.MethodPost:
		contentType := r.Header.Get("Content-Type")
		if contentType == "" {
			return true
		}

		mediaType, _, err := mime.ParseMediaType(contentType)

		return err != nil || slices.Contains(simpleContentTypes, strings.ToLower(mediaType))
	default:
		return false
	}
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// LimitBody refuses a body over BodyLimit with 413, before GraphQL reads it.
func LimitBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		if r.Body == nil || r.Body == http.NoBody {
			c.Next()

			return
		}

		if r.ContentLength > BodyLimit {
			abortWithError(c, http.StatusRequestEntityTooLarge, "Request body is too large.")

			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, BodyLimit+1))
		if err != nil {
			abortWithError(c, http.StatusBadRequest, "The request body could not be read.")

			return
		}

		if len(body) > BodyLimit {
			abortWithError(c, http.StatusRequestEntityTooLarge, "Request body is too large.")

			return
		}

		r.Body = io.NopCloser(bytes.NewReader(body))
		c.Next()
	}
}

// abortWithError answers with a GraphQL response of one error, and runs no further handler.
func abortWithError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"errors": []gin.H{{"message": message}}})
}
