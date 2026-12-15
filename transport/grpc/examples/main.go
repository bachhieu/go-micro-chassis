// Command examples serves gRPC with the health service, checks it once,
// then stops as Ctrl+C would.
//
//	go run ./transport/grpc/examples
package main

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
	grpcserver "github.com/bachhieu/go-micro-chassis/transport/grpc"
)

func main() {
	a := app.New(app.WithName("orders"), app.WithBanner(false))
	srv := grpcserver.New(func(*grpc.Server) {
		// pb.RegisterOrdersServer(s, orders)
	}, grpcserver.WithAddr("127.0.0.1:0"), grpcserver.WithHealth(a))

	// Stand-in for a client and Ctrl+C so the example ends by itself.
	time.AfterFunc(300*time.Millisecond, func() {
		check(srv.Addr())
		_ = a.Shutdown(context.Background())
	})

	logger.Default().Info(context.Background(), "serve returned", "err", chassis.New(a, srv).Serve())
}

func check(addr string) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		logger.Default().Error(context.Background(), "dial", "err", err)
		return
	}
	defer conn.Close()
	for _, service := range []string{"", grpcserver.LivenessService} {
		resp, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{Service: service})
		logger.Default().Info(context.Background(), "health check", "service", service, "status", resp.GetStatus().String(), "err", err)
	}
}
