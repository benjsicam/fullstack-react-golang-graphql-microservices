// Package reqctx carries what the resolvers need of the HTTP request they serve: its cookies, the client's address,
// and the response, on which they set cookies and, for a rate limit, the status.
package reqctx

import (
	"context"
	"net/http"
	"sync"
)

type contextKey struct{}

// Request is the HTTP request (or the WebSocket handshake) an operation came with.
type Request struct {
	// The client's address, as TRUST_PROXY says to take it
	ClientIP string
	Cookies  []*http.Cookie
	// Nil over WebSocket, which has no response to set cookies on
	Response *Response
}

// Response is the HTTP response of an operation: its cookies and status can be set until it is written.
type Response struct {
	http.ResponseWriter
	mu     sync.Mutex
	status int
	wrote  bool
}

// NewResponse wraps a response writer.
func NewResponse(w http.ResponseWriter) *Response {
	return &Response{ResponseWriter: w}
}

// SetStatus sets the status the response is written with, if it is not written yet.
func (r *Response) SetStatus(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.wrote {
		r.status = status
	}
}

// SetCookie adds a Set-Cookie header, if the response is not written yet.
func (r *Response) SetCookie(cookie *http.Cookie) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.wrote {
		http.SetCookie(r.ResponseWriter, cookie)
	}
}

// WriteHeader writes the status set with SetStatus instead of 200.
func (r *Response) WriteHeader(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.writeHeader(status)
}

func (r *Response) writeHeader(status int) {
	if r.wrote {
		return
	}

	r.wrote = true

	if r.status != 0 && status == http.StatusOK {
		status = r.status
	}

	r.ResponseWriter.WriteHeader(status)
}

func (r *Response) Write(data []byte) (int, error) {
	r.mu.Lock()
	r.writeHeader(http.StatusOK)
	r.mu.Unlock()

	return r.ResponseWriter.Write(data)
}

// Flush flushes the response, for streaming transports.
func (r *Response) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *Response) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// With returns a context that carries the request.
func With(ctx context.Context, request *Request) context.Context {
	return context.WithValue(ctx, contextKey{}, request)
}

// Get is the request an operation came with. Never nil.
func Get(ctx context.Context) *Request {
	if request, ok := ctx.Value(contextKey{}).(*Request); ok {
		return request
	}

	return &Request{}
}

// Cookie is the value of a cookie of the request, or "".
func (r *Request) Cookie(name string) string {
	for _, cookie := range r.Cookies {
		if cookie.Name == name {
			return cookie.Value
		}
	}

	return ""
}
