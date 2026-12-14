package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/requestid"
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

// recorder remembers the status of a response, for the request log. It lets a WebSocket upgrade hijack the
// connection.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}

	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}

	return r.ResponseWriter.Write(data)
}

func (r *recorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("the response cannot be hijacked")
	}

	r.status = http.StatusSwitchingProtocols

	return hijacker.Hijack()
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Common sets up every request: its id (the X-Request-Id a proxy or the client sent, if usable, or a new one), which
// its response tells, the security headers, and one log line once it is answered (info, warn for 4xx, error for 5xx),
// with the client's address as TRUST_PROXY says to take it.
func Common(next http.Handler, logger *slog.Logger, clientIP ClientIP) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := requestid.From(r.Header.Get(requestid.Key))
		ip := clientIP(r)

		for key, value := range securityHeaders {
			w.Header().Set(key, value)
		}

		w.Header().Set(requestid.Key, id)

		rec := &recorder{ResponseWriter: w}
		ctx := withClientIP(requestid.With(r.Context(), id), ip)

		next.ServeHTTP(rec, r.WithContext(ctx))

		if slices.Contains(unloggedPaths, r.URL.Path) {
			return
		}

		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}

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
	})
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
func CORS(next http.Handler, allowed []string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Whether a response may be shared depends on the Origin header
		w.Header().Add("Vary", "Origin")

		origin := r.Header.Get("Origin")
		ok := origin != "" && slices.Contains(allowed, origin)

		if ok {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}

		if r.Method == http.MethodOptions {
			if ok {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
				w.Header().Set("Access-Control-Allow-Headers", "content-type, "+CSRFHeader)
				w.Header().Set("Access-Control-Max-Age", "600")
			}

			w.WriteHeader(http.StatusNoContent)

			return
		}

		next.ServeHTTP(w, r)
	})
}

// Content types a cross-site page can send without a CORS preflight.
var simpleContentTypes = []string{"application/x-www-form-urlencoded", "multipart/form-data", "text/plain"}

// CSRF refuses a request a cross-site page could send without a CORS preflight (a GET, or a POST that is not JSON)
// unless it carries the CSRF header, which such a page cannot add. JSON requests and WebSocket handshakes (whose
// origin is checked) pass.
func CSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(CSRFHeader) == "" && !isWebSocket(r) && isNonPreflighted(r) {
			writeErrors(w, http.StatusForbidden, "Required CSRF header(s) not present")

			return
		}

		next.ServeHTTP(w, r)
	})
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
func LimitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)

			return
		}

		if r.ContentLength > BodyLimit {
			writeErrors(w, http.StatusRequestEntityTooLarge, "Request body is too large.")

			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, BodyLimit+1))
		if err != nil {
			writeErrors(w, http.StatusBadRequest, "The request body could not be read.")

			return
		}

		if len(body) > BodyLimit {
			writeErrors(w, http.StatusRequestEntityTooLarge, "Request body is too large.")

			return
		}

		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

// writeErrors answers with a GraphQL response of one error.
func writeErrors(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"message": message}}})
}

// writeJSON answers with a JSON body.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
