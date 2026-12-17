package worker_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/worker"
)

func TestMain(m *testing.M) {
	// The default handler of slog cannot be restored once replaced: start
	// from another one, which also keeps the output quiet.
	logger.SetDefault(slog.New(slog.DiscardHandler))
	chassistest.VerifyTestMain(m)
}

// start initializes and starts p, and returns a function that stops it
// with ctx and returns the result of Stop.
func start(t *testing.T, p *worker.Pool) (stop func(ctx context.Context) error) {
	t.Helper()
	if err := p.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ready := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- p.Start(context.Background(), func() { close(ready) }) }()
	<-ready
	return func(ctx context.Context) error {
		err := p.Stop(ctx)
		if startErr := <-result; startErr != nil {
			t.Errorf("Start = %v", startErr)
		}
		return err
	}
}

func newPool(cfg worker.Config, opts ...worker.Option) *worker.Pool {
	return worker.New("jobs", append([]worker.Option{worker.WithConfig(cfg)}, opts...)...)
}

// Not parallel: it replaces the logger of the process.
func TestFailureIsLogged(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { logger.SetDefault(prev) })
	p := newPool(worker.Config{Size: 1, QueueSize: 1, Drain: true})
	stop := start(t, p)

	var logs bytes.Buffer                                        // read once the pool has stopped
	logger.SetDefault(slog.New(slog.NewTextHandler(&logs, nil))) // after New: the pool follows it
	if err := p.Submit(context.Background(), func(context.Context) error { return errors.New("smtp down") }); err != nil {
		t.Fatal(err)
	}
	if err := stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := `level=ERROR msg="worker task failed" module=jobs err="smtp down"`; !strings.Contains(logs.String(), want) {
		t.Errorf("log = %s, want %s", logs.String(), want)
	}
}

func TestTasksKeepValuesNotCancellation(t *testing.T) {
	t.Parallel()

	p := newPool(worker.DefaultConfig())
	stop := start(t, p)

	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "req-1"))
	got := make(chan string, 1)
	started := make(chan struct{})
	if err := p.Submit(ctx, func(ctx context.Context) error {
		close(started)
		<-ctx.Done() // not cancelled by the submitter
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Submit(ctx, func(ctx context.Context) error {
		v, _ := ctx.Value(key{}).(string)
		got <- v
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	if v := <-got; v != "req-1" {
		t.Errorf("task value = %q, want req-1", v)
	}
	// Stop with a deadline cancels the first task, which waits on ctx.
	stopCtx, stopCancel := context.WithCancel(context.Background())
	stopCancel()
	if err := stop(stopCtx); err != nil {
		t.Errorf("Stop = %v", err)
	}
}

func TestFailuresAndPanicsAreReported(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var errs []error
	p := newPool(worker.Config{Size: 1, QueueSize: 4, Drain: true}, worker.WithErrorHandler(func(_ context.Context, err error) {
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, err)
	}))
	stop := start(t, p)

	boom := errors.New("smtp down")
	var ran atomic.Bool
	_ = p.Submit(context.Background(), func(context.Context) error { return boom })
	_ = p.Submit(context.Background(), func(context.Context) error { panic("nil map") })
	_ = p.Submit(context.Background(), func(context.Context) error { ran.Store(true); return nil })
	if err := stop(context.Background()); err != nil {
		t.Fatalf("Stop = %v", err)
	}

	if !ran.Load() {
		t.Error("pool stopped running tasks after a panic")
	}
	if len(errs) != 2 || !errors.Is(errs[0], boom) || !errors.Is(errs[1], &apperr.Error{Code: apperr.CodePanic}) {
		t.Fatalf("errors = %v, want the task error then a panic", errs)
	}
	var pe *apperr.Error
	if errors.As(errs[1], &pe); len(pe.Stack) == 0 || pe.Module != "jobs" {
		t.Errorf("panic error = %+v, want module and stack", pe)
	}
}

func TestTaskTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		got := make(chan error, 1)
		p := newPool(worker.Config{Size: 1, QueueSize: 1, TaskTimeout: time.Second, Drain: true},
			worker.WithErrorHandler(func(_ context.Context, err error) { got <- err }))
		stop := start(t, p)
		_ = p.Submit(context.Background(), func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		if err := <-got; !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("task error = %v, want deadline exceeded", err)
		}
		_ = stop(context.Background())
	})
}

func TestBackpressure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := newPool(worker.Config{Size: 1, QueueSize: 1, Drain: true})
		stop := start(t, p)

		release := make(chan struct{})
		block := func(context.Context) error { <-release; return nil }
		_ = p.Submit(context.Background(), block) // running
		synctest.Wait()
		_ = p.Submit(context.Background(), block) // queued

		if err := p.TrySubmit(block); !errors.Is(err, worker.ErrQueueFull) {
			t.Errorf("TrySubmit = %v, want ErrQueueFull", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := p.Submit(ctx, block); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Submit on a full queue = %v, want the caller's deadline", err)
		}
		close(release)
		_ = stop(context.Background())
	})
}

func TestStopDrainsQueue(t *testing.T) {
	t.Parallel()

	p := newPool(worker.Config{Size: 1, QueueSize: 10, Drain: true})
	stop := start(t, p)
	var n atomic.Int32
	for range 10 {
		_ = p.Submit(context.Background(), func(context.Context) error { n.Add(1); return nil })
	}
	if err := stop(context.Background()); err != nil {
		t.Fatalf("Stop = %v", err)
	}
	if n.Load() != 10 {
		t.Errorf("ran %d tasks, want 10", n.Load())
	}
	if err := p.Submit(context.Background(), func(context.Context) error { return nil }); !errors.Is(err, worker.ErrClosed) {
		t.Errorf("Submit after Stop = %v, want ErrClosed", err)
	}
}

func TestStopDropsQueue(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := newPool(worker.Config{Size: 1, QueueSize: 10})
		stop := start(t, p)
		release := make(chan struct{})
		var ran atomic.Int32
		_ = p.Submit(context.Background(), func(context.Context) error { <-release; ran.Add(1); return nil })
		synctest.Wait()
		for range 3 {
			_ = p.Submit(context.Background(), func(context.Context) error { ran.Add(1); return nil })
		}

		go func() { synctest.Wait(); close(release) }()
		err := stop(context.Background())
		if !errors.Is(err, worker.ErrTasksDropped) || ran.Load() != 1 {
			t.Errorf("Stop = %v, ran %d; want 3 dropped and only the running task done", err, ran.Load())
		}
	})
}

func TestStopDeadlineCancelsTasks(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := newPool(worker.Config{Size: 1, QueueSize: 10, Drain: true})
		stop := start(t, p)
		_ = p.Submit(context.Background(), func(ctx context.Context) error { <-ctx.Done(); return nil })
		synctest.Wait()
		_ = p.Submit(context.Background(), func(context.Context) error { return nil })

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := stop(ctx); !errors.Is(err, worker.ErrTasksDropped) {
			t.Errorf("Stop = %v, want ErrTasksDropped", err)
		}
	})
}

func TestSubmitBeforeInit(t *testing.T) {
	t.Parallel()

	p := newPool(worker.DefaultConfig())
	if err := p.Submit(context.Background(), func(context.Context) error { return nil }); !errors.Is(err, worker.ErrNotInitialized) {
		t.Errorf("Submit = %v, want ErrNotInitialized", err)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Errorf("Stop before Init = %v", err)
	}
}

func TestStopWithoutStartDropsQueue(t *testing.T) {
	t.Parallel()

	p := newPool(worker.DefaultConfig())
	if err := p.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = p.Submit(context.Background(), func(context.Context) error { return nil })
	if err := p.Stop(context.Background()); !errors.Is(err, worker.ErrTasksDropped) {
		t.Errorf("Stop = %v, want ErrTasksDropped", err)
	}
}

// TestConfigSection is not parallel: it replaces the package config.
func TestConfigSection(t *testing.T) {
	tests := []struct {
		name    string
		section map[string]any
		want    worker.Config
		wantErr bool
	}{
		{name: "defaults", section: nil, want: worker.DefaultConfig()},
		{name: "override", section: map[string]any{"size": 2, "queue_size": 5, "task_timeout": "3s", "drain": false},
			want: worker.Config{Size: 2, QueueSize: 5, TaskTimeout: 3 * time.Second}},
		{name: "invalid size", section: map[string]any{"size": 0}, wantErr: true},
		{name: "unknown key", section: map[string]any{"workers": 2}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values := map[string]any{}
			if tt.section != nil {
				values["workers"] = map[string]any{"jobs": tt.section}
			}
			c, err := config.New(config.WithOverrides(values))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(config.ReplaceCfg(c))

			p := worker.New("jobs")
			err = p.Init(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("Init = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil {
				if err := p.Stop(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestPoolInApp(t *testing.T) {
	t.Parallel()

	rec := chassistest.NewRecorder()
	p := newPool(worker.Config{Size: 2, QueueSize: 10, Drain: true})
	a := app.Instance(app.WithDrainDelay(0))
	_ = a.Register(chassistest.NewFakeModule("db", chassistest.WithRecorder(rec)), p)
	stop := chassistest.Start(t, a)

	var n atomic.Int32
	for range 20 {
		if err := p.Submit(context.Background(), func(context.Context) error { n.Add(1); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 20 {
		t.Errorf("ran %d tasks, want 20 (drained on shutdown)", n.Load())
	}
	chassistest.AssertStopOrder(t, rec, "db") // the pool stops before db
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := chassistest.NewMetrics(t)
		p := newPool(worker.Config{Size: 1, QueueSize: 10}, worker.WithMeterProvider(m.Provider))
		stop := start(t, p)

		release := make(chan struct{})
		_ = p.Submit(context.Background(), func(context.Context) error { <-release; return nil })
		synctest.Wait()
		_ = p.Submit(context.Background(), func(context.Context) error { return errors.New("smtp down") })
		_ = p.Submit(context.Background(), func(context.Context) error { panic("nil map") })

		pool := attribute.String("pool", "jobs")
		if v, _ := m.Value(t, "chassis.worker.queue.length", pool); v != 2 {
			t.Errorf("queue length = %v, want 2", v)
		}
		close(release)
		synctest.Wait()
		hold := make(chan struct{})
		_ = p.Submit(context.Background(), func(context.Context) error { <-hold; return nil })
		synctest.Wait()
		_ = p.Submit(context.Background(), func(context.Context) error { return nil })
		go func() { synctest.Wait(); close(hold) }()
		_ = stop(context.Background()) // drain: false, the queued task is dropped

		for result, want := range map[string]float64{"ok": 2, "error": 1, "panic": 1, "dropped": 1} {
			if v, _ := m.Value(t, "chassis.worker.tasks", pool, attribute.String("result", result)); v != want {
				t.Errorf("tasks{result=%s} = %v, want %v", result, v, want)
			}
		}
		if v, _ := m.Value(t, "chassis.worker.task.duration", pool); v != 4 {
			t.Errorf("task.duration count = %v, want 4", v)
		}
	})
}
