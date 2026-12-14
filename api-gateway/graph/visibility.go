package graph

import (
	"context"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/graph/model"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/gqlerr"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/loaders"
)

// Drafts are private: a visitor sees only published posts, and a signed-in user sees published posts and their own
// drafts. The rules are applied by the gateway to every way of reading posts (posts, postCount, post, a user's posts,
// a comment's post, commenting and subscribing to a post's comments), whatever filter the client sends.

// viewer is the signed-in user of the operation, or nil for a visitor.
func (r *Resolver) viewer(ctx context.Context) (*model.User, error) {
	return loaders.For(ctx).Viewer(ctx, r.Auth.OptionalUser)
}

// visiblePosts is the condition, ANDed with the client's where, that leaves out the posts the viewer may not see.
func (r *Resolver) visiblePosts(ctx context.Context) (map[string]any, error) {
	user, err := r.viewer(ctx)
	if err != nil {
		return nil, err
	}

	return visibleTo(user), nil
}

func visibleTo(user *model.User) map[string]any {
	if user == nil {
		return map[string]any{"published": true}
	}

	return map[string]any{"OR": []any{map[string]any{"published": true}, map[string]any{"author": user.ID}}}
}

// canSee tells whether the viewer may see a post: it is published, or it is theirs.
func canSee(user *model.User, post *model.Post) bool {
	return post.Published || (user != nil && user.ID == post.Author)
}

// visiblePost is the post, or NOT_FOUND if it does not exist or the viewer may not see it (a draft looks like no
// post at all, so that its existence is not given away).
func (r *Resolver) visiblePost(ctx context.Context, post *model.Post, err error) (*model.Post, error) {
	if err != nil {
		return nil, err
	}

	user, err := r.viewer(ctx)
	if err != nil {
		return nil, err
	}

	if !canSee(user, post) {
		return nil, gqlerr.NotFound()
	}

	return post, nil
}

// postByID is a post the viewer may see, by id, through the operation's loader.
func (r *Resolver) postByID(ctx context.Context, id string) (*model.Post, error) {
	post, err := loaders.For(ctx).Posts.Load(ctx, id)

	return r.visiblePost(ctx, post, err)
}
