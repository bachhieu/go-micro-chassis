package grpcserver

import (
	"testing"

	"google.golang.org/grpc"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/transport"
)

func TestModuleContract(t *testing.T) {
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return transport.New(New(func(*grpc.Server) {}, WithConfig(Config{Addr: "127.0.0.1:0"})))
	})
}
