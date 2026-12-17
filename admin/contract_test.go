package admin_test

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/admin"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/transport"
)

func TestModuleContract(t *testing.T) {
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return transport.New(admin.New(app.Instance(), admin.WithConfig(admin.Config{Addr: "127.0.0.1:0"})))
	})
}
