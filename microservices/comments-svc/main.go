// comments-svc owns the comments: a gRPC service over its own PostgreSQL database, with a read cache of comments by
// id in Redis.
package main

import (
	"embed"

	"google.golang.org/grpc"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/gen/proto/commentpb"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/service"
)

//go:embed migrations/*.sql
var migrations embed.FS

func main() {
	service.Main(service.Definition{
		Name:          "comments-svc",
		GRPCService:   commentpb.CommentsService_ServiceDesc.ServiceName,
		Migrations:    migrations,
		MigrationsDir: "migrations",
		Register: func(server *grpc.Server, deps service.Dependencies) {
			commentpb.RegisterCommentsServiceServer(server, NewServer(NewStore(deps)))
		},
	})
}
