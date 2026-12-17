// Command examples calls the health service of another service, played by a
// server in the same process.
//
//	go run ./client/grpc/examples
package main

import (
	"context"
	"net"
	"os"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	grpcclient "github.com/bachhieu/go-micro-chassis/client/grpc"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	ctx := context.Background()
	if err := run(ctx); err != nil {
		logger.Error(ctx, "example failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return err //nolint:wrapcheck // an example
	}
	srv := grpc.NewServer()
	healthpb.RegisterHealthServer(srv, health.NewServer())
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()

	// A service registers grpcclient.Module() and calls
	// grpcclient.GetClient("orders") instead: its clients are in the config.
	cfg := grpcclient.DefaultClientConfig()
	cfg.Target, cfg.Insecure = ln.Addr().String(), true
	conn, err := grpcclient.New("orders", cfg) //nolint:contextcheck // it does nothing that ctx could stop
	if err != nil {
		return err //nolint:wrapcheck // an example
	}
	defer func() { _ = conn.Close() }()

	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	logger.Info(ctx, "answer of orders", "status", resp.GetStatus().String(), "err", err)
	return nil
}
