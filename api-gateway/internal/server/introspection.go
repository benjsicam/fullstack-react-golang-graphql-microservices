package server

import (
	"context"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// NoIntrospection refuses, in production, an operation that asks for the schema (__schema or __type), as a
// validation error, so that the schema is not discoverable. __typename stays allowed: clients use it.
type NoIntrospection struct{}

var (
	_ graphql.HandlerExtension        = NoIntrospection{}
	_ graphql.OperationContextMutator = NoIntrospection{}
)

// ExtensionName names the extension.
func (NoIntrospection) ExtensionName() string { return "NoIntrospection" }

// Validate accepts any schema.
func (NoIntrospection) Validate(graphql.ExecutableSchema) error { return nil }

// MutateOperationContext refuses an operation with an introspection field at its root.
func (NoIntrospection) MutateOperationContext(_ context.Context, op *graphql.OperationContext) *gqlerror.Error {
	if op.Operation == nil {
		return nil
	}

	if field := introspectionField(op.Doc, op.Operation.SelectionSet, map[string]bool{}); field != "" {
		err := gqlerror.Errorf("GraphQL introspection has been disabled, but the requested query contained the field %q.", field)
		err.Extensions = map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"}

		return err
	}

	return nil
}

func introspectionField(doc *ast.QueryDocument, set ast.SelectionSet, visited map[string]bool) string {
	for _, selection := range set {
		switch s := selection.(type) {
		case *ast.Field:
			if s.Name == "__schema" || s.Name == "__type" {
				return s.Name
			}
		case *ast.InlineFragment:
			if field := introspectionField(doc, s.SelectionSet, visited); field != "" {
				return field
			}
		case *ast.FragmentSpread:
			if visited[s.Name] || doc == nil {
				continue
			}

			visited[s.Name] = true

			if fragment := doc.Fragments.ForName(s.Name); fragment != nil {
				if field := introspectionField(doc, fragment.SelectionSet, visited); field != "" {
					return field
				}
			}
		}
	}

	return ""
}
