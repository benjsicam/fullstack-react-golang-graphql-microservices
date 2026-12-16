package graph

import (
	"context"
	"log/slog"

	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/graph/model"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/clients"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/loaders"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/pubsub"
	"github.com/benjsicam/react-golang-graphql-microservices/api-gateway/internal/querybuild"
	"github.com/benjsicam/react-golang-graphql-microservices/gen/proto/commonspb"
	"github.com/benjsicam/react-golang-graphql-microservices/gen/proto/postpb"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/logging"
)

// Posts is a page of the posts the viewer may see: published ones, and their own drafts.
func (r *queryResolver) Posts(ctx context.Context, after *string, before *string, first *int, last *int, orderBy []map[string]any, q *string, where map[string]any) (*model.PostsConnection, error) {
	visible, err := r.visiblePosts(ctx)
	if err != nil {
		return nil, err
	}

	query, err := querybuild.FindMany([]map[string]any{visible, querybuild.Search("title", q), where}, orderBy, querybuild.Connection{First: first, Last: last, Before: before, After: after})
	if err != nil {
		return nil, err
	}

	page, err := r.Clients.Posts.FindMany(ctx, query)
	if err != nil {
		return nil, err
	}

	return model.PostsConnectionFrom(page), nil
}

// Post is a post, if the viewer may see it: another user's draft is NOT_FOUND.
func (r *queryResolver) Post(ctx context.Context, id string) (*model.Post, error) {
	post, err := r.Clients.Posts.FindUnique(ctx, &commonspb.Id{Id: id})
	if err != nil {
		return nil, err
	}

	return r.visiblePost(ctx, model.PostFrom(post), nil)
}

// PostCount is how many of the posts the viewer may see match.
func (r *queryResolver) PostCount(ctx context.Context, q *string, where map[string]any) (int, error) {
	visible, err := r.visiblePosts(ctx)
	if err != nil {
		return 0, err
	}

	count, err := r.Clients.Posts.Count(ctx, &commonspb.Query{Where: querybuild.Where(visible, querybuild.Search("title", q), where)})
	if err != nil {
		return 0, err
	}

	return int(count.GetCount()), nil
}

// MyPosts is a page of the signed-in user's posts, drafts included.
func (r *queryResolver) MyPosts(ctx context.Context, after *string, before *string, first *int, last *int, orderBy []map[string]any, q *string, where map[string]any) (*model.PostsConnection, error) {
	user, err := r.Auth.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}

	query, err := querybuild.FindMany([]map[string]any{{"author": user.ID}, querybuild.Search("title", q), where}, orderBy, querybuild.Connection{First: first, Last: last, Before: before, After: after})
	if err != nil {
		return nil, err
	}

	page, err := r.Clients.Posts.FindMany(ctx, query)
	if err != nil {
		return nil, err
	}

	return model.PostsConnectionFrom(page), nil
}

// CreatePost writes a post. A published one is announced to postAdded.
func (r *mutationResolver) CreatePost(ctx context.Context, data model.CreatePostInput) (*model.PostPayload, error) {
	user, err := r.Auth.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}

	if err := checkAll(checkLength("title", &data.Title, MaxTitleLength, 1), checkLength("body", &data.Body, MaxBodyLength, 0)); err != nil {
		return nil, err
	}

	created, err := r.Clients.Posts.Create(ctx, &postpb.CreatePostInput{Title: &data.Title, Body: &data.Body, Published: &data.Published, Author: &user.ID})
	if err != nil {
		return nil, err
	}

	post := model.PostFrom(created)

	// postAdded is open to everyone, so a draft must never reach it
	if post.Published {
		if err := r.PubSub.Publish(ctx, pubsub.PostAdded, post); err != nil {
			return nil, err
		}
	}

	return &model.PostPayload{Post: post}, nil
}

// UpdatePost changes one of the signed-in user's posts (posts-svc refuses another user's). Unpublishing a post hides
// its comments from everyone but its author, until it is published again.
func (r *mutationResolver) UpdatePost(ctx context.Context, data model.UpdatePostInput, id string) (*model.PostPayload, error) {
	user, err := r.Auth.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}

	if err := checkAll(checkLength("title", data.Title, MaxTitleLength, 1), checkLength("body", data.Body, MaxBodyLength, 0)); err != nil {
		return nil, err
	}

	// The comments of a post that becomes a draft are hidden before it changes, and only when the caller is its
	// author: if that fails, the post stays published, with its comments
	if data.Published != nil && !*data.Published {
		current, err := r.Clients.Posts.FindUnique(ctx, &commonspb.Id{Id: id})
		if err != nil {
			return nil, err
		}

		if current.GetAuthor() == user.ID {
			if err := r.setCommentsVisibility(ctx, id, true, user.ID); err != nil {
				return nil, err
			}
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
		return nil, err
	}

	post := model.PostFrom(updated)

	// Shown again once it is published. A failure is answered as one, so that the client retries: the update is
	// idempotent
	if data.Published != nil && *data.Published && post.Published {
		if err := r.setCommentsVisibility(ctx, id, false, post.Author); err != nil {
			return nil, err
		}
	}

	if wasDraft && post.Published {
		if err := r.PubSub.Publish(ctx, pubsub.PostAdded, post); err != nil {
			return nil, err
		}
	}

	return &model.PostPayload{Post: post}, nil
}

// DeletePost deletes one of the signed-in user's posts, with its comments.
func (r *mutationResolver) DeletePost(ctx context.Context, id string) (*model.DeletePostPayload, error) {
	user, err := r.Auth.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}

	count, err := r.Clients.Posts.DeleteMany(ctx, &commonspb.Query{Where: querybuild.Encode(map[string]any{"id": id, "author": user.ID})})
	if err != nil {
		return nil, err
	}

	// The post is gone by then: a failure here is logged, not answered as one that the client would retry, finding no
	// post
	if count.GetCount() > 0 {
		if _, err := r.Clients.Comments.DeleteMany(ctx, &commonspb.Query{Where: querybuild.Encode(map[string]any{"post": id})}); err != nil {
			r.Logger.ErrorContext(ctx, "Failed to delete the comments of a deleted post", logging.Err(err), slog.String("postId", id))
		}
	}

	return &model.DeletePostPayload{Count: ptr(int(count.GetCount()))}, nil
}

// PostAdded announces the posts published from now on.
func (r *subscriptionResolver) PostAdded(ctx context.Context) (<-chan *model.Post, error) {
	return pubsub.Subscribe[model.Post](ctx, r.PubSub, pubsub.PostAdded, nil)
}

// Author is the post's author.
func (r *postResolver) Author(ctx context.Context, obj *model.Post) (*model.User, error) {
	return loaders.For(ctx).Users.Load(ctx, obj.Author)
}

// Comments are the post's comments.
func (r *postResolver) Comments(ctx context.Context, obj *model.Post, after *string, before *string, first *int, last *int, orderBy []map[string]any, q *string, where map[string]any) (*model.CommentsConnection, error) {
	query, err := querybuild.FindMany([]map[string]any{querybuild.Search("text", q), where}, orderBy, querybuild.Connection{First: first, Last: last, Before: before, After: after})
	if err != nil {
		return nil, err
	}

	return loaders.For(ctx).CommentsBy("post", query).Load(ctx, obj.ID)
}
