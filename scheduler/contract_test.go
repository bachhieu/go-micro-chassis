package scheduler_test

import (
	"context"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/scheduler"
)

func TestModuleContract(t *testing.T) {
	chassistest.RunModuleContract(t, func(t testing.TB) app.Module {
		s := scheduler.New("reports", scheduler.WithConfig(scheduler.Config{}))
		if err := s.Add("daily", "@daily", func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		return s
	})
}

func TestConcurrentStopsDoNotPanic(t *testing.T) {
	t.Parallel()
	for range 200 {
		m := scheduler.New("reports", scheduler.WithConfig(scheduler.Config{}))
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
