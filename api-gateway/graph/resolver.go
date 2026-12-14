// Package graph is the GraphQL schema of the gateway (schema.graphql) and its resolvers, which call the microservices
// over gRPC.
package graph

//go:generate go tool gqlgen generate --config ../gqlgen.yml

import (
	"log/slog"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/auth"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/clients"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/mailer"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/pubsub"
)

// Resolver holds what the resolvers use.
type Resolver struct {
	Clients *clients.Clients
	Auth    *auth.Auth
	Mailer  *mailer.Mailer
	PubSub  *pubsub.PubSub
	Logger  *slog.Logger
}

// Comment returns CommentResolver implementation.
func (r *Resolver) Comment() CommentResolver { return &commentResolver{r} }

// Mutation returns MutationResolver implementation.
func (r *Resolver) Mutation() MutationResolver { return &mutationResolver{r} }

// Post returns PostResolver implementation.
func (r *Resolver) Post() PostResolver { return &postResolver{r} }

// Query returns QueryResolver implementation.
func (r *Resolver) Query() QueryResolver { return &queryResolver{r} }

// Subscription returns SubscriptionResolver implementation.
func (r *Resolver) Subscription() SubscriptionResolver { return &subscriptionResolver{r} }

// User returns UserResolver implementation.
func (r *Resolver) User() UserResolver { return &userResolver{r} }

type commentResolver struct{ *Resolver }
type mutationResolver struct{ *Resolver }
type postResolver struct{ *Resolver }
type queryResolver struct{ *Resolver }
type subscriptionResolver struct{ *Resolver }
type userResolver struct{ *Resolver }
