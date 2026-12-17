package observability_test

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/observability"
)

func TestModuleContract(t *testing.T) {
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return observability.New(observability.WithConfig(observability.DefaultConfig()), observability.WithoutGlobal())
	})
}
