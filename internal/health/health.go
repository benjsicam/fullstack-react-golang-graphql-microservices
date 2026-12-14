// Package health implements the standard gRPC health checking protocol (grpc.health.v1.Health), for the images'
// health check in Docker Compose (Probe) and native gRPC probes in Kubernetes.
package health

import (
	"context"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// Liveness is the service name that probes ask for to check that the process is up, without touching its
// dependencies, so that a database outage takes pods out of rotation instead of restarting them.
const Liveness = "liveness"

// Server answers health checks: the empty service name and the service's own names report readiness, SERVING only
// when ready says so.
type Server struct {
	healthpb.UnimplementedHealthServer
	services map[string]bool
	ready    func(ctx context.Context) bool
}

// NewServer is the health service of a server whose gRPC services are named services. A nil ready is always ready.
func NewServer(ready func(ctx context.Context) bool, services ...string) *Server {
	names := map[string]bool{"": true}
	for _, service := range services {
		names[service] = true
	}

	return &Server{services: names, ready: ready}
}

// Check reports the status of a service.
func (s *Server) Check(ctx context.Context, request *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	return &healthpb.HealthCheckResponse{Status: s.status(ctx, request.GetService())}, nil
}

// List reports the status of every service.
func (s *Server) List(ctx context.Context, _ *healthpb.HealthListRequest) (*healthpb.HealthListResponse, error) {
	statuses := make(map[string]*healthpb.HealthCheckResponse, len(s.services))

	for name := range s.services {
		statuses[name] = &healthpb.HealthCheckResponse{Status: s.status(ctx, name)}
	}

	return &healthpb.HealthListResponse{Statuses: statuses}, nil
}

// Watch sends the status of a service, then again whenever it changes, until the caller goes away.
func (s *Server) Watch(request *healthpb.HealthCheckRequest, stream healthpb.Health_WatchServer) error {
	last := healthpb.HealthCheckResponse_UNKNOWN
	ticker := time.NewTicker(5 * time.Second)

	defer ticker.Stop()

	for {
		current := s.status(stream.Context(), request.GetService())
		if current != last {
			if err := stream.Send(&healthpb.HealthCheckResponse{Status: current}); err != nil {
				return err
			}

			last = current
		}

		select {
		case <-stream.Context().Done():
			return status.Error(codes.Canceled, "Stream has ended.")
		case <-ticker.C:
		}
	}
}

func (s *Server) status(ctx context.Context, service string) healthpb.HealthCheckResponse_ServingStatus {
	if service == Liveness {
		return healthpb.HealthCheckResponse_SERVING
	}

	if !s.services[service] {
		return healthpb.HealthCheckResponse_SERVICE_UNKNOWN
	}

	if s.ready == nil || s.ready(ctx) {
		return healthpb.HealthCheckResponse_SERVING
	}

	return healthpb.HealthCheckResponse_NOT_SERVING
}

// Probe asks the gRPC health service on this host (GRPC_PORT) whether the default service is serving, and returns
// the exit code of a container health check: 0 if it is, 1 if not. The images have no shell or probe binary, so
// `<service> healthcheck` is their Docker health check.
func Probe(port string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, err := grpc.NewClient(net.JoinHostPort("localhost", port), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return 1
	}
	defer conn.Close()

	response, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil || response.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return 1
	}

	return 0
}
