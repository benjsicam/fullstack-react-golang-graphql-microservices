package server

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/api-gateway/internal/clients"
	"github.com/benjsicam/fullstack-react-golang-graphql-microservices/internal/logging"
)

// HealthTimeout is how long the readiness probe waits for each backend.
const HealthTimeout = 3 * time.Second

// Unreachable is the status of a backend that did not answer its health check.
const Unreachable = "UNREACHABLE"

// Readiness is GET /readyz: every backend answers grpc.health.v1 Check with SERVING (200), or not (503), with the
// status of each.
func Readiness(c *clients.Clients, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		services := map[string]string{}
		ready := true

		var (
			mu sync.Mutex
			wg sync.WaitGroup
		)

		for name, client := range c.Health {
			wg.Go(func() {
				ctx, cancel := context.WithTimeout(r.Context(), HealthTimeout)
				defer cancel()

				status := Unreachable

				response, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
				if err != nil {
					logger.WarnContext(ctx, "Health check failed", logging.Err(err), "backend", name)
				} else {
					status = response.GetStatus().String()
				}

				mu.Lock()
				defer mu.Unlock()

				services[name] = status
				ready = ready && status == healthpb.HealthCheckResponse_SERVING.String()
			})
		}

		wg.Wait()

		if !ready {
			// Probes do not log their requests, so a gateway that is not ready says why here
			logger.WarnContext(r.Context(), "Not ready", "services", services)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "services": services})

			return
		}

		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "services": services})
	})
}
