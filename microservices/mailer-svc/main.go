// mailer-svc renders the account emails from their templates and sends them over SMTP.
package main

import (
	"context"
	"log/slog"
	"os"

	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/benjsicam/react-golang-graphql-microservices/gen/proto/mailerpb"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/env"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/grpcserver"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/health"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/logging"
	"github.com/benjsicam/react-golang-graphql-microservices/internal/telemetry"
)

func main() {
	// The image's health check (see health.Probe)
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(health.Probe(env.String("GRPC_PORT", "50051")))
	}

	logger := logging.New("mailer-svc")
	slog.SetDefault(logger)

	stopTracing := telemetry.Start(context.Background(), "mailer-svc", logger)
	defer stopTracing()

	renderer, err := NewRenderer()
	if err != nil {
		logging.Fatal(logger, "Failed to start", err)
	}

	sender, err := NewSMTPSender(SMTPConfig{
		Host:     env.String("SMTP_HOST", "localhost"),
		Port:     env.String("SMTP_PORT", ""),
		Secure:   env.String("SMTP_SECURE", "") == "true",
		User:     env.String("SMTP_USER", ""),
		Password: env.String("SMTP_PASS", ""),
		From:     env.String("MAIL_FROM", ""),
	})
	if err != nil {
		logging.Fatal(logger, "Failed to start", err)
	}

	server := grpcserver.New(logger)
	// The mailer has no database: it is ready whenever it takes calls. SMTP is deliberately not checked, so that a
	// mail provider's outage does not restart the pods.
	healthpb.RegisterHealthServer(server, health.NewServer(func(context.Context) bool { return true }, mailerpb.MailerService_ServiceDesc.ServiceName))
	mailerpb.RegisterMailerServiceServer(server, NewServer(renderer, sender))

	if err := grpcserver.Serve(server, grpcserver.Address(env.String("GRPC_HOST", "0.0.0.0"), env.String("GRPC_PORT", "50051")), logger); err != nil {
		logging.Fatal(logger, "Failed to start", err)
	}
}
