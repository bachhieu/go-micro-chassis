//go:build integration

package redb

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

func TestIntegrationModuleContract(t *testing.T) {
	cfg := integrationConfig(t)
	chassistest.RunModuleContract(t, func(testing.TB) app.Module { return NewManager(WithConfig(cfg)) })
}
