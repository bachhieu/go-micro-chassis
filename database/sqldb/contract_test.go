//go:build integration

package sqldb

import (
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

func TestIntegrationModuleContract(t *testing.T) {
	for _, d := range integrationDrivers {
		t.Run(d.driver, func(t *testing.T) {
			cfg := integrationConfig(d.driver, integrationDSN(t, d))
			chassistest.RunModuleContract(t, func(testing.TB) app.Module { return NewManager(WithConfig(cfg)) })
		})
	}
}
