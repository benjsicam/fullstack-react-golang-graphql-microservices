package server

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/gin-gonic/gin"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

func TestTrustProxy(t *testing.T) {
	request := func(peer, forwarded string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = net.JoinHostPort(peer, "1234")

		if forwarded != "" {
			r.Header.Set("X-Forwarded-For", forwarded)
		}

		return r
	}

	tests := []struct {
		trust, peer, forwarded, want string
	}{
		{"", "10.0.0.1", "1.1.1.1", "10.0.0.1"},
		{"false", "10.0.0.1", "1.1.1.1", "10.0.0.1"},
		{"true", "10.0.0.1", "1.1.1.1, 2.2.2.2", "1.1.1.1"},
		{"1", "10.0.0.1", "1.1.1.1, 2.2.2.2", "2.2.2.2"},
		{"2", "10.0.0.1", "1.1.1.1, 2.2.2.2", "1.1.1.1"},
		{"5", "10.0.0.1", "1.1.1.1", "1.1.1.1"},
		{"127.0.0.1", "127.0.0.1", "3.3.3.3", "3.3.3.3"},
		{"127.0.0.1", "10.0.0.1", "3.3.3.3", "10.0.0.1"},
		{"10.0.0.0/8, 192.168.1.1", "10.1.2.3", "4.4.4.4, 192.168.1.1", "4.4.4.4"},
		{"loopback, uniquelocal", "::1", "5.5.5.5, 172.16.0.9", "5.5.5.5"},
	}

	for _, test := range tests {
		if got := TrustProxy(test.trust)(request(test.peer, test.forwarded)); got != test.want {
			t.Errorf("TRUST_PROXY=%q peer %s XFF %q: %s, want %s", test.trust, test.peer, test.forwarded, got, test.want)
		}
	}
}

func TestIsAllowedOrigin(t *testing.T) {
	allowed := []string{"https://app.example.com"}

	for origin, want := range map[string]bool{
		"":                         true,
		"https://app.example.com":  true,
		"http://gateway:3000":      true,
		"https://evil.example":     false,
		"null":                     false,
		"https://app.example.com/": false,
	} {
		if got := IsAllowedOrigin(origin, "gateway:3000", allowed); got != want {
			t.Errorf("%q: %v, want %v", origin, got, want)
		}
	}
}

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

func serve(handler http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)

	return w
}

// router routes any method on / through the middleware to a handler that reads the body and answers 200.
func router(middleware ...gin.HandlerFunc) *gin.Engine {
	engine := gin.New()
	engine.Any("/", append(middleware, ok)...)

	return engine
}

func ok(c *gin.Context) {
	_, _ = io.Copy(io.Discard, c.Request.Body)
	c.Status(http.StatusOK)
}

func TestCSRF(t *testing.T) {
	handler := router(CSRF())

	refused := []*http.Request{
		httptest.NewRequest(http.MethodGet, "/?query={postCount}", nil),
		httptest.NewRequest(http.MethodPost, "/", strings.NewReader("query=x")),
	}
	refused[1].Header.Set("Content-Type", "application/x-www-form-urlencoded")

	textPlain := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	textPlain.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	multipart := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(""))
	multipart.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	refused = append(refused, textPlain, multipart)

	for _, r := range refused {
		w := serve(handler, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Required CSRF header(s) not present") {
			t.Errorf("%s %s: %d %s", r.Method, r.Header.Get("Content-Type"), w.Code, w.Body)
		}
	}

	json := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	json.Header.Set("Content-Type", "application/json")

	withHeader := httptest.NewRequest(http.MethodGet, "/?query={postCount}", nil)
	withHeader.Header.Set(CSRFHeader, "1")

	upgrade := httptest.NewRequest(http.MethodGet, "/", nil)
	upgrade.Header.Set("Upgrade", "websocket")

	for _, r := range []*http.Request{json, withHeader, upgrade} {
		if w := serve(handler, r); w.Code != http.StatusOK {
			t.Errorf("%s %v: %d", r.Method, r.Header, w.Code)
		}
	}
}

func TestCORS(t *testing.T) {
	handler := router(CORS([]string{"https://app.example.com"}))

	preflight := httptest.NewRequest(http.MethodOptions, "/", nil)
	preflight.Header.Set("Origin", "https://app.example.com")
	preflight.Header.Set("Access-Control-Request-Method", "POST")

	w := serve(handler, preflight)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" ||
		w.Header().Get("Access-Control-Allow-Methods") != "GET, POST" || w.Header().Get("Access-Control-Allow-Headers") != "content-type, "+CSRFHeader {
		t.Fatalf("preflight: %d %v", w.Code, w.Header())
	}

	evil := httptest.NewRequest(http.MethodPost, "/", nil)
	evil.Header.Set("Origin", "https://evil.example")

	w = serve(handler, evil)
	if w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Access-Control-Allow-Credentials") != "" || w.Header().Get("Vary") != "Origin" {
		t.Fatalf("other origin: %v", w.Header())
	}
}

func TestLimitBody(t *testing.T) {
	handler := router(LimitBody())

	if w := serve(handler, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("x", BodyLimit+1)))); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the limit: %d", w.Code)
	}

	chunked := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(strings.Repeat("x", BodyLimit)), strings.NewReader("x")))
	chunked.ContentLength = -1

	if w := serve(handler, chunked); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked over the limit: %d", w.Code)
	}

	if w := serve(handler, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("x", BodyLimit)))); w.Code != http.StatusOK {
		t.Fatalf("at the limit: %d", w.Code)
	}
}

func TestCommon(t *testing.T) {
	handler := router(Common(slog.New(slog.DiscardHandler), TrustProxy("")))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Request-Id", "abc-123")

	w := serve(handler, r)
	if w.Header().Get("X-Request-Id") != "abc-123" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("headers: %v", w.Header())
	}

	r.Header.Set("X-Request-Id", "bad id with spaces")
	if id := serve(handler, r).Header().Get("X-Request-Id"); id == "" || strings.Contains(id, " ") {
		t.Fatalf("unusable id kept: %q", id)
	}
}

func TestNoIntrospection(t *testing.T) {
	for query, refused := range map[string]bool{
		`{ __schema { types { name } } }`:                             true,
		`{ ...F } fragment F on Query { __type(name: "X") { name } }`: true,
		`{ __typename postCount }`:                                    false,
	} {
		doc, err := parser.ParseQuery(&ast.Source{Input: query})
		if err != nil {
			t.Fatal(err)
		}

		got := NoIntrospection{}.MutateOperationContext(context.Background(), &graphql.OperationContext{Doc: doc, Operation: doc.Operations[0]})
		if (got != nil) != refused {
			t.Errorf("%s: %v", query, got)
		}
	}
}

func TestRoutes(t *testing.T) {
	handler := New(Options{Logger: slog.New(slog.DiscardHandler)})

	for _, test := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, LivenessPath, http.StatusOK},
		{http.MethodHead, LivenessPath, http.StatusOK},
		{http.MethodPost, LivenessPath, http.StatusMethodNotAllowed},
		{http.MethodGet, LivenessPath + "/", http.StatusNotFound},
		{http.MethodGet, "/graphiql", http.StatusOK},
		{http.MethodGet, "/nowhere", http.StatusNotFound},
		{http.MethodGet, "/?query={__typename}", http.StatusForbidden},
	} {
		w := serve(handler, httptest.NewRequest(test.method, test.path, nil))
		if w.Code != test.want {
			t.Errorf("%s %s: %d, want %d", test.method, test.path, w.Code, test.want)
		}

		if w.Header().Get("X-Request-Id") == "" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s %s: headers %v", test.method, test.path, w.Header())
		}
	}

	if w := serve(New(Options{Logger: slog.New(slog.DiscardHandler), Production: true}), httptest.NewRequest(http.MethodGet, "/graphiql", nil)); w.Code != http.StatusNotFound {
		t.Errorf("GraphiQL in production: %d", w.Code)
	}
}
