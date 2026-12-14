package pubsub

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

type event struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func tracing(t *testing.T) (*tracetest.SpanRecorder, trace.Tracer) {
	t.Helper()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	previous, previousPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		otel.SetTextMapPropagator(previousPropagator)
	})

	return recorder, provider.Tracer("test")
}

func TestEncodeCarriesTheTraceContext(t *testing.T) {
	_, tracer := tracing(t)

	ctx, span := tracer.Start(context.Background(), "mutation")
	defer span.End()

	data, err := encode(ctx, event{ID: "1", Title: "Hello"})
	if err != nil {
		t.Fatal(err)
	}

	// Replicas that do not know the trace context still decode the event
	var plain event
	if err := json.Unmarshal(data, &plain); err != nil || plain.ID != "1" || plain.Title != "Hello" {
		t.Fatalf("event: %s (%v)", data, err)
	}

	var decoded event

	publisher, err := decode(context.Background(), data, &decoded)
	if err != nil || decoded != plain {
		t.Fatalf("decoded: %+v (%v)", decoded, err)
	}

	got := trace.SpanContextFromContext(publisher)
	if got.TraceID() != span.SpanContext().TraceID() || got.SpanID() != span.SpanContext().SpanID() || !got.IsRemote() {
		t.Fatalf("trace context: %v, want %v", got, span.SpanContext())
	}
}

func TestEncodeWithoutTrace(t *testing.T) {
	tracing(t)

	data, err := encode(context.Background(), event{ID: "1"})
	if err != nil || string(data) != `{"id":"1","title":""}` {
		t.Fatalf("an event without trace is plain JSON: %s (%v)", data, err)
	}

	var decoded event

	publisher, err := decode(context.Background(), data, &decoded)
	if err != nil || decoded.ID != "1" || trace.SpanContextFromContext(publisher).IsValid() {
		t.Fatalf("decoded: %+v, %v (%v)", decoded, trace.SpanContextFromContext(publisher), err)
	}
}

func TestEncodeEmptyObject(t *testing.T) {
	_, tracer := tracing(t)

	ctx, span := tracer.Start(context.Background(), "mutation")
	defer span.End()

	data, err := encode(ctx, struct{}{})
	if err != nil || !json.Valid(data) {
		t.Fatalf("not JSON: %s (%v)", data, err)
	}
}

func TestReceive(t *testing.T) {
	recorder, tracer := tracing(t)

	publishCtx, publisher := tracer.Start(context.Background(), "mutation")
	data, _ := encode(publishCtx, event{ID: "1"})
	publisher.End()

	subscriptionCtx, subscription := tracer.Start(context.Background(), "subscription")
	defer subscription.End()

	logger := slog.New(slog.DiscardHandler)

	got, span := receive[event](subscriptionCtx, logger, PostAdded, data, nil)
	if got == nil || got.ID != "1" {
		t.Fatalf("not delivered: %v", got)
	}

	// The span lasts until the event is delivered: the caller ends it
	if len(recorder.Ended()) != 1 {
		t.Fatal("the span ended before the event was delivered")
	}

	span.End()

	if got, span := receive(subscriptionCtx, logger, PostAdded, data, func(e *event) bool { return e.ID == "2" }); got != nil {
		t.Fatal("delivered an event the filter drops")
	} else {
		span.End()
	}

	if got, span := receive[event](subscriptionCtx, logger, PostAdded, []byte(`not json`), nil); got != nil {
		t.Fatal("delivered an event that is not JSON")
	} else {
		span.End()
	}

	spans := recorder.Ended()
	consumer := spans[1]

	if consumer.Name() != "process "+PostAdded || consumer.SpanKind() != trace.SpanKindConsumer {
		t.Fatalf("span: %s %v", consumer.Name(), consumer.SpanKind())
	}

	// A delivery is in the publisher's trace, linked to the subscriber's
	if consumer.Parent().SpanID() != publisher.SpanContext().SpanID() {
		t.Errorf("parent: %v, want the publisher %v", consumer.Parent(), publisher.SpanContext())
	}

	if links := consumer.Links(); len(links) != 1 || links[0].SpanContext.SpanID() != subscription.SpanContext().SpanID() {
		t.Errorf("links: %v", links)
	}

	// An event without a trace context starts a trace of its own, not one under the subscription
	if undecoded := spans[len(spans)-1]; undecoded.Parent().IsValid() {
		t.Errorf("parent of an event without trace: %v", undecoded.Parent())
	}
}

// An event without a trace context is never put under the subscriber's trace, even one it only continues.
func TestReceiveWithoutTraceUnderARemoteSubscription(t *testing.T) {
	recorder, _ := tracing(t)

	remote := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled, Remote: true,
	})
	ctx := trace.ContextWithRemoteSpanContext(context.Background(), remote)

	got, span := receive[event](ctx, slog.New(slog.DiscardHandler), PostAdded, []byte(`{"id":"1"}`), nil)
	if got == nil {
		t.Fatal("not delivered")
	}

	span.End()

	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Parent().IsValid() || spans[0].SpanContext().TraceID() == remote.TraceID() {
		t.Fatalf("the span is under the subscriber's trace: %v", spans[0].Parent())
	}
}
