package graph

import (
	"context"
	"log/slog"

	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/graph/model"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/clients"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/pubsub"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/querybuild"
	"github.com/benjsicam/react-golang-graphql-microservices/gen/proto/commonspb"
	"github.com/benjsicam/react-golang-graphql-microservices/gen/proto/postpb"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/logging"
)

// updatePost is UpdatePost for a signed-in user. Its comments are hidden before the post becomes a draft, and shown
// again after it is published.
func (r *Resolver) updatePost(ctx context.Context, user *model.User, data model.UpdatePostInput, id string) (*model.PostPayload, error) {
	if err := checkAll(checkLength("title", data.Title, MaxTitleLength, 1), checkLength("body", data.Body, MaxBodyLength, 0)); err != nil {
		return nil, err
	}

	// The comments of a post that becomes a draft are hidden before it changes, and only when the caller is its
	// author: if that fails, the post stays published, with its comments
	hidden := false

	if data.Published != nil && !*data.Published {
		current, err := r.Clients.Posts.FindUnique(ctx, &commonspb.Id{Id: id})
		if err != nil {
			return nil, err
		}

		if current.GetAuthor() == user.ID {
			if err := r.setCommentsVisibility(ctx, id, true, user.ID); err != nil {
				return nil, err
			}

			hidden = current.GetPublished()
		}
	}

	// A draft that this update publishes is announced then, as createPost announces a post created published
	wasDraft := false

	if data.Published != nil && *data.Published {
		count, err := r.Clients.Posts.Count(ctx, &commonspb.Query{Where: querybuild.Encode(map[string]any{"id": id, "published": false})})
		if err != nil {
			return nil, err
		}

		wasDraft = count.GetCount() > 0
	}

	updated, err := r.Clients.Posts.Update(clients.AsUser(ctx, user.ID), &postpb.UpdatePostInput{Id: id, Data: &postpb.Post{Title: data.Title, Body: data.Body, Published: data.Published}})
	if err != nil {
		// The post did not change: its comments, hidden for it, are shown again, even when the client has gone (logged if
		// that fails too)
		if hidden {
			if showErr := r.setCommentsVisibility(context.WithoutCancel(ctx), id, false, user.ID); showErr != nil {
				r.Logger.ErrorContext(ctx, "Failed to show again the comments of a post that stayed published", logging.Err(showErr), slog.String("postId", id))
			}
		}

		return nil, err
	}

	post := model.PostFrom(updated)

	// Announced first: a retry after a failure below finds the post published already, and would not announce it. The
	// post is saved by then, so a failure to announce it is logged
	if wasDraft && post.Published {
		if err := r.PubSub.Publish(ctx, pubsub.PostAdded, post); err != nil {
			r.Logger.ErrorContext(ctx, "Failed to announce a published post", logging.Err(err), slog.String("postId", id))
		}
	}

	// Shown again once it is published. A failure is answered as one, so that the client retries: the update is
	// idempotent
	if data.Published != nil && *data.Published && post.Published {
		if err := r.setCommentsVisibility(ctx, id, false, post.Author); err != nil {
			return nil, err
		}
	}

	return &model.PostPayload{Post: post}, nil
}
