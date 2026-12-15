package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/benjsicam/react-golang-graphql-microservices/internal/requestid"
)

func line(t *testing.T, ctx context.Context) map[string]any {
	t.Helper()

	var out bytes.Buffer

	NewWith("test-svc", &out, "info", false).InfoContext(ctx, "hello", "password", "secret")

	var fields map[string]any
	if err := json.Unmarshal(out.Bytes(), &fields); err != nil {
		t.Fatalf("not JSON: %s", out.String())
	}

	return fields
}

func TestTraceContext(t *testing.T) {
	span := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36},
		SpanID:     trace.SpanID{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7},
		TraceFlags: trace.FlagsSampled,
	})

	fields := line(t, requestid.With(trace.ContextWithSpanContext(context.Background(), span), "req-1"))

	want := map[string]any{
		"trace_id":    "4bf92f3577b34da6a3ce929d0e0e4736",
		"span_id":     "00f067aa0ba902b7",
		"trace_flags": "01",
		"requestId":   "req-1",
		"service":     "test-svc",
		"level":       "info",
		"password":    "[Redacted]",
	}

	for key, value := range want {
		if fields[key] != value {
			t.Errorf("%s: %v, want %v", key, fields[key], value)
		}
	}
}

func TestWithoutTrace(t *testing.T) {
	fields := line(t, context.Background())

	for _, key := range []string{"trace_id", "span_id", "trace_flags", "requestId"} {
		if _, ok := fields[key]; ok {
			t.Errorf("%s logged without a trace: %v", key, fields)
		}
	}
}
