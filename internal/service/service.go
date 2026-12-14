// Package service starts a database-backed microservice: its logger, tracing, database (and migrations), read cache,
// gRPC server and health checks.
package service

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/benjsicam/react-golang-graphql-microservices/internal/database"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/entitycache"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/env"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/grpcserver"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/health"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/logging"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/store"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/telemetry"
)

// Dependencies are what a service's handlers use.
type Dependencies struct {
	DB     *pgxpool.Pool
	Cache  *entitycache.Cache
	Schema string
	Logger *slog.Logger
}

// Definition is a database-backed microservice.
type Definition struct {
	// The service's name, in its logs and cache keys
	Name string
	// The gRPC service's full name (such as user.UsersService), which health checks take
	GRPCService string
	// The migrations: the .sql files of MigrationsDir in Migrations
	Migrations    fs.FS
	MigrationsDir string
	// Registers the service's gRPC handlers
	Register func(server *grpc.Server, deps Dependencies)
}

// Main runs a service. With the argument "healthcheck", it checks the health of the service running on this host and
// exits 0 if it is serving (the image's health check). With "migrate", it applies the migrations and exits. Otherwise it applies them
// first unless DB_MIGRATE=false (to run them separately, for example from a Kubernetes Job), then serves gRPC until
// SIGTERM. A failure to start is logged at fatal, and the process exits with 1.
func Main(definition Definition) {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(health.Probe(env.String("GRPC_PORT", "50051")))
	}

	logger := logging.New(definition.Name)
	slog.SetDefault(logger)

	ctx := context.Background()
	schema := database.Schema(nil)

	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := migrate(ctx, definition, schema, logger); err != nil {
			logging.Fatal(logger, "Migrations failed", err)
		}

		return
	}

	stopTracing := telemetry.Start(ctx, definition.Name, logger)
	defer stopTracing()

	if env.Bool("DB_MIGRATE", true) {
		if err := migrate(ctx, definition, schema, logger); err != nil {
			logging.Fatal(logger, "Migrations failed", err)
		}
	}

	db, err := database.Open(ctx, database.URL(nil))
	if err != nil {
		logging.Fatal(logger, "Failed to start", err)
	}
	defer db.Close()

	cache := entitycache.New(entitycache.Options{
		Addr:     env.String("REDIS_HOST", "localhost") + ":" + env.String("REDIS_PORT", "6379"),
		Password: env.String("REDIS_PASSWORD", ""),
		Service:  definition.Name,
		TTL:      time.Duration(env.Int("CACHE_TTL_SECONDS", int(entitycache.DefaultTTL/time.Second))) * time.Second,
	}, logger)
	defer cache.Close()

	server := grpcserver.New(logger)
	healthpb.RegisterHealthServer(server, health.NewServer(func(ctx context.Context) bool { return store.IsHealthy(ctx, db) }, definition.GRPCService))
	definition.Register(server, Dependencies{DB: db, Cache: cache, Schema: schema, Logger: logger})

	address := grpcserver.Address(env.String("GRPC_HOST", "0.0.0.0"), env.String("GRPC_PORT", "50051"))
	if err := grpcserver.Serve(server, address, logger); err != nil {
		logging.Fatal(logger, "Failed to start", err)
	}
}

func migrate(ctx context.Context, definition Definition, schema string, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	return database.Migrate(ctx, database.DirectURL(nil), schema, definition.Migrations, definition.MigrationsDir, logger)
}
