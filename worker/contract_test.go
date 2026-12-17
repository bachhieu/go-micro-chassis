package worker_test

import (
	"context"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/worker"
)

func TestModuleContract(t *testing.T) {
	chassistest.RunModuleContract(t, func(testing.TB) app.Module {
		return worker.New("emails", worker.WithConfig(worker.DefaultConfig()))
	})
}

func TestConcurrentStopsDoNotPanic(t *testing.T) {
	t.Parallel()
	for range 200 {
		m := worker.New("emails", worker.WithConfig(worker.DefaultConfig()))
		if err := m.Init(context.Background()); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if err := m.Stop(context.Background()); err != nil {
					t.Errorf("Stop = %v", err)
				}
			})
		}
		wg.Wait()
	}
}
