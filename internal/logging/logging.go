// Package logging writes structured logs: one JSON object per line on stdout, for Docker or the cluster's log
// collector, with the level as a word, an ISO timestamp, the service's name, the host, the request id and, when the
// request is traced, its trace and span ids (trace_id, span_id and trace_flags, as OpenTelemetry names them in logs
// that are not OTLP), which link each line to its trace.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/trace"

	"github.com/benjsicam/react-golang-graphql-microservices/internal/env"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/requestid"
)

// Levels beyond slog's own, named as LOG_LEVEL names them.
const (
	LevelTrace = slog.Level(-8)
	LevelFatal = slog.Level(12)
)

const redacted = "[Redacted]"

// Keys whose values must never reach the logs, wherever they appear: passwords and their hashes, tokens, and the
// credentials of HTTP requests.
var sensitiveKeys = map[string]bool{
	"password": true, "currentpassword": true, "newpassword": true, "confirmpassword": true,
	"accesstoken": true, "refreshtoken": true, "token": true,
	"authorization": true, "cookie": true, "set-cookie": true,
}

// Level is LOG_LEVEL (fatal, error, warn, info, debug, trace or silent), or info. silent reports false.
func Level(value string) (slog.Level, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "fatal":
		return LevelFatal, true
	case "error":
		return slog.LevelError, true
	case "warn":
		return slog.LevelWarn, true
	case "debug":
		return slog.LevelDebug, true
	case "trace":
		return LevelTrace, true
	case "silent":
		return 0, false
	default:
		return slog.LevelInfo, true
	}
}

// IsPretty is whether to write human-readable lines for a terminal: LOG_FORMAT=pretty, the default when
// APP_ENV=development. JSON otherwise.
func IsPretty() bool {
	if format := env.String("LOG_FORMAT", ""); format != "" {
		return format == "pretty"
	}

	return env.AppEnv() == env.Development
}

// New is the logger of a service, configured by LOG_LEVEL and LOG_FORMAT.
func New(service string) *slog.Logger {
	return NewWith(service, os.Stdout, env.String("LOG_LEVEL", "info"), IsPretty())
}

// NewWith is a logger writing to w at a level, as JSON or as text.
func NewWith(service string, w io.Writer, level string, pretty bool) *slog.Logger {
	lvl, enabled := Level(level)
	if !enabled {
		w = io.Discard
	}

	options := &slog.HandlerOptions{Level: lvl, ReplaceAttr: replaceAttr}

	var handler slog.Handler
	if pretty {
		handler = slog.NewTextHandler(w, options)
	} else {
		handler = slog.NewJSONHandler(w, options)
	}

	hostname, _ := os.Hostname()

	return slog.New(&contextHandler{handler}).With("service", service, "hostname", hostname, "pid", os.Getpid())
}

// Err is the attribute of an error, under the key "err".
func Err(err error) slog.Attr {
	if err == nil {
		return slog.Attr{Key: "err", Value: slog.AnyValue(nil)}
	}

	return slog.Group("err", "message", err.Error(), "type", typeName(err))
}

// Fatal logs an error the process cannot recover from, runs the functions registered with BeforeFatalExit, and exits
// with 1, so that the orchestrator restarts the service and the reason is in its logs.
func Fatal(logger *slog.Logger, message string, err error) {
	logger.Log(context.Background(), LevelFatal, message, Err(err))

	fatalMu.Lock()
	hooks := slices.Clone(beforeFatalExit)
	fatalMu.Unlock()

	for _, hook := range hooks {
		hook()
	}

	os.Exit(1)
}

var (
	fatalMu         sync.Mutex
	beforeFatalExit []func()
)

// BeforeFatalExit registers a function for Fatal to run before the process exits, which skips deferred calls: to
// flush what is buffered, such as the spans of the failed startup.
func BeforeFatalExit(hook func()) {
	fatalMu.Lock()
	defer fatalMu.Unlock()

	beforeFatalExit = append(beforeFatalExit, hook)
}

func typeName(err error) string {
	return strings.TrimPrefix(fmt.Sprintf("%T", err), "*")
}

func replaceAttr(_ []string, attr slog.Attr) slog.Attr {
	switch {
	case attr.Key == slog.LevelKey:
		level, _ := attr.Value.Any().(slog.Level)

		return slog.String(slog.LevelKey, levelName(level))
	case sensitiveKeys[strings.ToLower(attr.Key)]:
		return slog.String(attr.Key, redacted)
	}

	return attr
}

func levelName(level slog.Level) string {
	switch {
	case level >= LevelFatal:
		return "fatal"
	case level >= slog.LevelError:
		return "error"
	case level >= slog.LevelWarn:
		return "warn"
	case level >= slog.LevelInfo:
		return "info"
	case level >= slog.LevelDebug:
		return "debug"
	default:
		return "trace"
	}
}

// contextHandler adds the id of the request being handled, and the ids of its trace and span, to every line logged
// with its context.
type contextHandler struct {
	slog.Handler
}

func (h *contextHandler) Handle(ctx context.Context, record slog.Record) error {
	if ctx == nil {
		return h.Handler.Handle(ctx, record)
	}

	if id := requestid.Get(ctx); id != "" {
		record.AddAttrs(slog.String("requestId", id))
	}

	if span := trace.SpanContextFromContext(ctx); span.IsValid() {
		record.AddAttrs(
			slog.String("trace_id", span.TraceID().String()),
			slog.String("span_id", span.SpanID().String()),
			slog.String("trace_flags", span.TraceFlags().String()),
		)
	}

	return h.Handler.Handle(ctx, record)
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{h.Handler.WithAttrs(attrs)}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{h.Handler.WithGroup(name)}
}
