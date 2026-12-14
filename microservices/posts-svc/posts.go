package main

import (
	"context"

	"golang.org/x/sync/errgroup"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/commonspb"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/postpb"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/grpcserver"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/query"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/rpcerr"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/service"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/store"
)

// NotAllowed is the error of a change to another user's post.
const NotAllowed = "You are not allowed to modify this post."

// NewModel is the posts table, as the API names its fields.
func NewModel(schema string) *query.Model {
	return query.NewModel(schema, "posts",
		query.Field{Name: "id", Column: "id", Type: query.UUID},
		query.Field{Name: "title", Column: "title", Type: query.String},
		query.Field{Name: "body", Column: "body", Type: query.String, Nullable: true},
		query.Field{Name: "published", Column: "published", Type: query.Bool, Nullable: true},
		query.Field{Name: "author", Column: "author", Type: query.UUID, Nullable: true},
		query.Field{Name: "createdAt", Column: "created_at", Type: query.DateTime},
		query.Field{Name: "updatedAt", Column: "updated_at", Type: query.DateTime},
		query.Field{Name: "version", Column: "version", Type: query.Int},
	)
}

// NewStore is the store of posts.
func NewStore(deps service.Dependencies) *store.Store {
	return store.New(deps.DB, NewModel(deps.Schema), deps.Cache, store.Options{
		Entity:   "post",
		Writable: []string{"title", "body", "published", "author"},
	})
}

// Server implements post.PostsService.
type Server struct {
	postpb.UnimplementedPostsServiceServer
	store *store.Store
}

// NewServer is the gRPC service of posts.
func NewServer(posts *store.Store) *Server {
	return &Server{store: posts}
}

func (s *Server) FindMany(ctx context.Context, q *commonspb.Query) (*postpb.FindPostsPayload, error) {
	args, err := query.ParseFindMany(q)
	if err != nil {
		return nil, err
	}

	return s.findMany(ctx, args)
}

// FindManyBatch is a page of posts for each value of the batch's field, in the order of the values: the posts of many
// authors at once, with the same query for each.
func (s *Server) FindManyBatch(ctx context.Context, batch *commonspb.BatchQuery) (*postpb.FindPostsBatchPayload, error) {
	args, err := query.ParseFindMany(batch.GetQuery())
	if err != nil {
		return nil, err
	}

	wheres, err := query.BatchWheres(batch.GetField(), batch.GetValues(), args.Where)
	if err != nil {
		return nil, err
	}

	results := make([]*postpb.FindPostsPayload, len(wheres))
	group, ctx := errgroup.WithContext(ctx)

	for i, where := range wheres {
		group.Go(func() error {
			pageArgs := args
			pageArgs.Where = where

			page, err := s.findMany(ctx, pageArgs)
			results[i] = page

			return err
		})
	}

	if err := group.Wait(); err != nil {
		return nil, err
	}

	return &postpb.FindPostsBatchPayload{Results: results}, nil
}

func (s *Server) FindUnique(ctx context.Context, id *commonspb.Id) (*postpb.Post, error) {
	row, err := s.store.FindUnique(ctx, id.GetId())
	if err != nil {
		return nil, err
	}

	if row == nil {
		return nil, rpcerr.NotFound()
	}

	return toPost(row), nil
}

func (s *Server) FindFirst(ctx context.Context, q *commonspb.Query) (*postpb.Post, error) {
	where, err := query.ParseWhere(q.GetWhere())
	if err != nil {
		return nil, err
	}

	row, err := s.store.FindFirst(ctx, where, q.GetSelect())
	if err != nil {
		return nil, err
	}

	if row == nil {
		return nil, rpcerr.NotFound()
	}

	return toPost(row), nil
}

func (s *Server) Count(ctx context.Context, q *commonspb.Query) (*commonspb.Count, error) {
	where, err := query.ParseWhere(q.GetWhere())
	if err != nil {
		return nil, err
	}

	count, err := s.store.Count(ctx, where)
	if err != nil {
		return nil, err
	}

	return &commonspb.Count{Count: int32(count)}, nil
}

func (s *Server) Create(ctx context.Context, input *postpb.CreatePostInput) (*postpb.Post, error) {
	data := map[string]any{}
	store.Set(data, "title", input.Title)
	store.Set(data, "body", input.Body)
	store.Set(data, "published", input.Published)
	store.Set(data, "author", input.Author)

	row, err := s.store.Create(ctx, data)
	if err != nil {
		return nil, err
	}

	return toPost(row), nil
}

// Update changes a post of the user named in the call's metadata (see grpcserver.UserKey): PERMISSION_DENIED for
// another user's post.
func (s *Server) Update(ctx context.Context, input *postpb.UpdatePostInput) (*postpb.Post, error) {
	current, err := s.store.FindUnique(ctx, input.GetId())
	if err != nil {
		return nil, err
	}

	if current == nil {
		return nil, rpcerr.NotFound()
	}

	if store.Text(current, "author") != grpcserver.User(ctx) {
		return nil, rpcerr.PermissionDenied(NotAllowed)
	}

	post := input.GetData()
	data := map[string]any{}

	if post != nil {
		store.Set(data, "title", post.Title)
		store.Set(data, "body", post.Body)
		store.Set(data, "published", post.Published)
		store.Set(data, "author", post.Author)
	}

	row, err := s.store.Update(ctx, input.GetId(), data)
	if err != nil {
		return nil, err
	}

	return toPost(row), nil
}

func (s *Server) DeleteMany(ctx context.Context, q *commonspb.Query) (*commonspb.Count, error) {
	where, err := query.ParseWhere(q.GetWhere())
	if err != nil {
		return nil, err
	}

	count, err := s.store.DeleteMany(ctx, where)
	if err != nil {
		return nil, err
	}

	return &commonspb.Count{Count: int32(count)}, nil
}

func (s *Server) findMany(ctx context.Context, args query.FindMany) (*postpb.FindPostsPayload, error) {
	page, err := s.store.FindMany(ctx, args)
	if err != nil {
		return nil, err
	}

	edges := make([]*postpb.PostEdge, len(page.Edges))
	for i, edge := range page.Edges {
		edges[i] = &postpb.PostEdge{Node: toPost(edge.Node), Cursor: edge.Cursor}
	}

	return &postpb.FindPostsPayload{Edges: edges, PageInfo: store.ProtoPageInfo(page.PageInfo)}, nil
}

func toPost(row store.Row) *postpb.Post {
	return &postpb.Post{
		Id:        store.Text(row, "id"),
		Title:     store.OptionalText(row, "title"),
		Body:      store.OptionalText(row, "body"),
		Published: store.OptionalBool(row, "published"),
		Author:    store.OptionalText(row, "author"),
		CreatedAt: store.Text(row, "createdAt"),
		UpdatedAt: store.Text(row, "updatedAt"),
		Version:   store.Int(row, "version"),
	}
}
