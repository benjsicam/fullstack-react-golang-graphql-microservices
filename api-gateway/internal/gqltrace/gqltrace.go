// Package gqltrace traces the GraphQL operations the gateway runs, as OpenTelemetry spans that follow the GraphQL
// semantic conventions: one span for each operation, named after its type and name ("query PostFeed"), and one for
// each field that has a resolver of its own (the ones that call the microservices), under it. The microservice calls
// a resolver makes are spans of the resolver's span.
//
// A query or mutation is traced around its execution. A subscription is traced when it starts, and the events it then
// delivers are resolved in that span's trace, so that each event's calls to the microservices show up there.
//
// The document of an operation, its variables and its error messages are never recorded: they can hold personal data
// and secrets.
package gqltrace

import (
	"context"
	"fmt"
	"strings"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/benjsicam/react-golang-graphql-microservices/internal/telemetry"
)

// Attributes of the field spans, which the GraphQL semantic conventions do not define.
const (
	FieldNameKey = attribute.Key("graphql.field.name")
	FieldPathKey = attribute.Key("graphql.field.path")
	// The type that holds the field, such as Query or Post
	FieldParentTypeKey = attribute.Key("graphql.field.parent_type")
)

// Extension is the gqlgen extension that traces the operations.
type Extension struct {
	// The tracer provider, the global one when nil
	TracerProvider trace.TracerProvider
}

var (
	_ graphql.HandlerExtension     = Extension{}
	_ graphql.OperationInterceptor = Extension{}
	_ graphql.ResponseInterceptor  = Extension{}
	_ graphql.FieldInterceptor     = Extension{}
)

// ExtensionName names the extension.
func (Extension) ExtensionName() string {
	return "OpenTelemetry"
}

// Validate accepts any schema.
func (Extension) Validate(graphql.ExecutableSchema) error {
	return nil
}

// InterceptOperation traces the start of a subscription: subscribing, the resolver that returns its events, and,
// as children, the resolution of every event. The span ends once the subscription is set up, rather than when the
// client unsubscribes, which can be hours later.
func (e Extension) InterceptOperation(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	operation := graphql.GetOperationContext(ctx)
	if operation.Operation == nil || operation.Operation.Operation != ast.Subscription {
		return next(ctx)
	}

	ctx, span := e.startOperation(ctx, operation)
	defer span.End()

	return next(ctx)
}

// InterceptResponse traces a query or a mutation, from its execution to its response.
func (e Extension) InterceptResponse(ctx context.Context, next graphql.ResponseHandler) *graphql.Response {
	if !graphql.HasOperationContext(ctx) {
		return next(ctx)
	}

	operation := graphql.GetOperationContext(ctx)
	if operation.Operation == nil || operation.Operation.Operation == ast.Subscription {
		// The response of a subscription event waits for the event: its work is in the subscription's trace
		return next(ctx)
	}

	ctx, span := e.startOperation(ctx, operation)
	defer span.End()

	response := next(ctx)

	// Errors are recorded by their path and code, never their message: a validation error can quote the value of a
	// variable
	if response != nil && len(response.Errors) > 0 {
		span.SetAttributes(semconv.ErrorTypeKey.String("graphql"))
		span.SetStatus(codes.Error, fmt.Sprintf("%d GraphQL errors", len(response.Errors)))

		for _, err := range response.Errors {
			code, _ := err.Extensions["code"].(string)

			span.AddEvent("graphql.error", trace.WithAttributes(
				attribute.String("graphql.error.code", code),
				attribute.String("graphql.error.path", err.Path.String()),
			))
		}
	}

	return response
}

// InterceptField traces the fields that have a resolver of their own; the others only read what their parent
// resolved, and would only add noise.
func (e Extension) InterceptField(ctx context.Context, next graphql.Resolver) (any, error) {
	field := graphql.GetFieldContext(ctx)
	if field == nil || !field.IsResolver || strings.HasPrefix(field.Object, "__") {
		return next(ctx)
	}

	path := field.Path().String()

	ctx, span := e.tracer().Start(ctx, field.Object+"."+field.Field.Name,
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(
			FieldNameKey.String(field.Field.Name),
			FieldParentTypeKey.String(field.Object),
			FieldPathKey.String(path),
		),
	)
	defer span.End()

	// The error is recorded by its type only, like the operation's: its message can quote the input. The gateway
	// logs it in full, with the trace id
	result, err := next(ctx)
	if err != nil {
		span.SetAttributes(semconv.ErrorTypeKey.String(strings.TrimPrefix(fmt.Sprintf("%T", err), "*")))
		span.SetStatus(codes.Error, "resolver failed")
	}

	return result, err
}

func (e Extension) tracer() trace.Tracer {
	provider := e.TracerProvider
	if provider == nil {
		return telemetry.Tracer()
	}

	return provider.Tracer(telemetry.ScopeName)
}

// startOperation starts the span of an operation: a child of the HTTP request's span, or the root of a trace (a
// server span) for an operation over a WebSocket, whose connection is not traced.
func (e Extension) startOperation(ctx context.Context, operation *graphql.OperationContext) (context.Context, trace.Span) {
	kind := trace.SpanKindInternal
	if !trace.SpanContextFromContext(ctx).IsValid() {
		kind = trace.SpanKindServer
	}

	operationType := string(operation.Operation.Operation)
	attributes := []attribute.KeyValue{semconv.GraphQLOperationTypeKey.String(operationType)}
	name := operationType

	if operation.Operation.Name != "" {
		attributes = append(attributes, semconv.GraphQLOperationName(operation.Operation.Name))
		name = fmt.Sprintf("%s %s", operationType, operation.Operation.Name)
	}

	return e.tracer().Start(ctx, name, trace.WithSpanKind(kind), trace.WithAttributes(attributes...))
}
