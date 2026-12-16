package grpcserver

import (
	"context"

	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/bachhieu/go-micro-chassis/app/health"
)

// healthServer answers grpc.health.v1 from a Prober.
type healthServer struct {
	healthpb.UnimplementedHealthServer
	p health.Prober
}

// Health service names besides the overall service (""), which reports
// readiness.
const (
	// LivenessService reports liveness.
	LivenessService = "liveness"
	// StartupService reports the end of startup.
	StartupService = "startup"
)

func (h *healthServer) Check(ctx context.Context, req *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	var ok bool
	switch req.GetService() {
	case "":
		ok = h.p.Health(ctx).Ready()
	case LivenessService:
		ok = h.p.Live()
	case StartupService:
		ok = h.p.Started()
	default:
		return nil, statusNotFound(req.GetService())
	}
	st := healthpb.HealthCheckResponse_NOT_SERVING
	if ok {
		st = healthpb.HealthCheckResponse_SERVING
	}
	return &healthpb.HealthCheckResponse{Status: st}, nil
}
