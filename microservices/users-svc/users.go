package main

import (
	"context"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/commonspb"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/userpb"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/query"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/rpcerr"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/service"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/store"
)

// NewModel is the users table, as the API names its fields.
func NewModel(schema string) *query.Model {
	return query.NewModel(schema, "users",
		query.Field{Name: "id", Column: "id", Type: query.UUID},
		query.Field{Name: "name", Column: "name", Type: query.String, Nullable: true},
		query.Field{Name: "email", Column: "email", Type: query.String, Nullable: true},
		query.Field{Name: "password", Column: "password", Type: query.String, Nullable: true},
		query.Field{Name: "age", Column: "age", Type: query.Int, Nullable: true},
		query.Field{Name: "createdAt", Column: "created_at", Type: query.DateTime},
		query.Field{Name: "updatedAt", Column: "updated_at", Type: query.DateTime},
		query.Field{Name: "version", Column: "version", Type: query.Int},
	)
}

// NewStore is the store of users. The password hash is never cached: findUnique and findMany, which read through the
// cache, leave it out (findMany returns it when its select asks for it). Signing in and checking the current password
// ask for it with findFirst, from the database.
func NewStore(deps service.Dependencies) *store.Store {
	return store.New(deps.DB, NewModel(deps.Schema), deps.Cache, store.Options{
		Entity:   "user",
		Writable: []string{"name", "email", "password", "age"},
		Omit:     []string{"password"},
	})
}

// Server implements user.UsersService.
type Server struct {
	userpb.UnimplementedUsersServiceServer
	store *store.Store
}

// NewServer is the gRPC service of users.
func NewServer(users *store.Store) *Server {
	return &Server{store: users}
}

func (s *Server) FindMany(ctx context.Context, q *commonspb.Query) (*userpb.FindUsersPayload, error) {
	args, err := query.ParseFindMany(q)
	if err != nil {
		return nil, err
	}

	page, err := s.store.FindMany(ctx, args)
	if err != nil {
		return nil, err
	}

	edges := make([]*userpb.UserEdge, len(page.Edges))
	for i, edge := range page.Edges {
		edges[i] = &userpb.UserEdge{Node: toUser(edge.Node), Cursor: edge.Cursor}
	}

	return &userpb.FindUsersPayload{Edges: edges, PageInfo: store.ProtoPageInfo(page.PageInfo)}, nil
}

func (s *Server) FindUnique(ctx context.Context, id *commonspb.Id) (*userpb.User, error) {
	row, err := s.store.FindUnique(ctx, id.GetId())
	if err != nil {
		return nil, err
	}

	if row == nil {
		return nil, rpcerr.NotFound()
	}

	return toUser(row), nil
}

func (s *Server) FindFirst(ctx context.Context, q *commonspb.Query) (*userpb.User, error) {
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

	return toUser(row), nil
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

func (s *Server) Create(ctx context.Context, input *userpb.CreateUserInput) (*userpb.User, error) {
	data := map[string]any{}
	store.Set(data, "name", input.Name)
	store.Set(data, "email", input.Email)
	store.Set(data, "password", input.Password)
	store.Set(data, "age", input.Age)

	row, err := s.store.Create(ctx, data)
	if err != nil {
		return nil, err
	}

	return toUser(row), nil
}

func (s *Server) Update(ctx context.Context, input *userpb.UpdateUserInput) (*userpb.User, error) {
	user := input.GetData()
	data := map[string]any{}

	if user != nil {
		store.Set(data, "name", user.Name)
		store.Set(data, "email", user.Email)
		store.Set(data, "password", user.Password)
		store.Set(data, "age", user.Age)
	}

	row, err := s.store.Update(ctx, input.GetId(), data)
	if err != nil {
		return nil, err
	}

	return toUser(row), nil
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

func toUser(row store.Row) *userpb.User {
	return &userpb.User{
		Id:        store.Text(row, "id"),
		Name:      store.OptionalText(row, "name"),
		Email:     store.OptionalText(row, "email"),
		Password:  store.OptionalText(row, "password"),
		Age:       store.OptionalInt(row, "age"),
		CreatedAt: store.Text(row, "createdAt"),
		UpdatedAt: store.Text(row, "updatedAt"),
		Version:   store.Int(row, "version"),
	}
}
