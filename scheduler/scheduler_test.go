package scheduler_test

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
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/scheduler"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func newScheduler(opts ...scheduler.Option) *scheduler.Scheduler {
	return scheduler.New("jobs", append([]scheduler.Option{scheduler.WithConfig(scheduler.Config{})}, opts...)...)
}

// start initializes and starts s, and returns a function that stops it with
// ctx. It runs inside a synctest bubble: time moves only when every
// goroutine of the bubble is blocked.
func start(t *testing.T, s *scheduler.Scheduler) (stop func(ctx context.Context) error) {
	t.Helper()
	if err := s.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	ready := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- s.Start(context.Background(), func() { close(ready) }) }()
	<-ready
	return func(ctx context.Context) error {
		err := s.Stop(ctx)
		if startErr := <-result; startErr != nil {
			t.Errorf("Start = %v", startErr)
		}
		return err
	}
}

// advance moves the fake clock by d and lets the fired runs finish.
func advance(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func stats(t *testing.T, s *scheduler.Scheduler, job string) scheduler.Stats {
	t.Helper()
	st, ok := s.Stats(job)
	if !ok {
		t.Fatalf("no stats for %q", job)
	}
	return st
}

func TestFiresOnSchedule(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var n atomic.Int32
		s := newScheduler()
		_ = s.Add("tick", "@every 1m", func(context.Context) error { n.Add(1); return nil })
		_ = s.Add("nightly", "0 3 * * *", func(context.Context) error { return errors.New("not yet") })
		stop := start(t, s)

		advance(3*time.Minute + time.Second)
		if n.Load() != 3 {
			t.Errorf("tick ran %d times in 3m, want 3", n.Load())
		}
		if st := stats(t, s, "tick"); st.Runs != 3 || st.Failures != 0 || st.LastSuccess.IsZero() {
			t.Errorf("tick stats = %+v", st)
		}
		if st := stats(t, s, "nightly"); st.Runs != 0 {
			t.Errorf("nightly ran before 03:00: %+v", st)
		}
		if err := stop(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestLocation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// The bubble starts at 2000-01-01 00:00 UTC, 07:00 in Ho Chi Minh
		// City: the next 03:00 there is 20:00 UTC.
		var at atomic.Pointer[time.Time]
		s := newScheduler(scheduler.WithConfig(scheduler.Config{Location: "Asia/Ho_Chi_Minh"}))
		_ = s.Add("nightly", "0 3 * * *", func(context.Context) error {
			now := time.Now().UTC()
			at.Store(&now)
			return nil
		})
		stop := start(t, s)

		advance(24 * time.Hour)
		if want := time.Date(2000, 1, 1, 20, 0, 0, 0, time.UTC); at.Load() == nil || !at.Load().Equal(want) {
			t.Errorf("ran at %v, want %v", at.Load(), want)
		}
		_ = stop(context.Background())
	})
}

func TestOverlap(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                  string
		overlap               scheduler.Overlap
		wantRuns, wantSkipped int64
		wantCancelled         int32
	}{
		{name: "skip", overlap: scheduler.OverlapSkip, wantRuns: 1, wantSkipped: 2},
		{name: "allow", overlap: scheduler.OverlapAllow, wantRuns: 3},
		{name: "replace", overlap: scheduler.OverlapReplace, wantRuns: 3, wantCancelled: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var cancelled atomic.Int32
				s := newScheduler()
				_ = s.Add("slow", "@every 1m", func(ctx context.Context) error {
					<-ctx.Done() // runs until cancelled
					cancelled.Add(1)
					return nil
				}, scheduler.WithOverlap(tt.overlap))
				stop := start(t, s)

				advance(3*time.Minute + time.Second)
				st := stats(t, s, "slow")
				if st.Runs != tt.wantRuns || st.Skipped != tt.wantSkipped || cancelled.Load() != tt.wantCancelled {
					t.Errorf("runs %d skipped %d cancelled %d; want %d %d %d",
						st.Runs, st.Skipped, cancelled.Load(), tt.wantRuns, tt.wantSkipped, tt.wantCancelled)
				}
				ctx, cancel := context.WithCancel(context.Background())
				cancel() // stop cancels the runs still going
				_ = stop(ctx)
			})
		})
	}
}

func TestTimeoutAndPanic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		errs := map[string]error{}
		s := newScheduler(scheduler.WithErrorHandler(func(_ context.Context, job string, err error) {
			mu.Lock()
			defer mu.Unlock()
			errs[job] = err
		}))
		_ = s.Add("slow", "@every 1m", func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, scheduler.WithTimeout(10*time.Second))
		_ = s.Add("broken", "@every 1m", func(context.Context) error { panic("nil map") })
		stop := start(t, s)

		advance(time.Minute + 11*time.Second)
		mu.Lock()
		defer mu.Unlock()
		if !errors.Is(errs["slow"], context.DeadlineExceeded) {
			t.Errorf("slow error = %v, want deadline exceeded", errs["slow"])
		}
		if !errors.Is(errs["broken"], &apperr.Error{Code: apperr.CodePanic}) {
			t.Errorf("broken error = %v, want a panic error", errs["broken"])
		}
		if st := stats(t, s, "broken"); st.Failures != 1 || !st.LastSuccess.IsZero() {
			t.Errorf("broken stats = %+v", st)
		}
		_ = stop(context.Background())
	})
}

// TestFailureLogNamesTheJob replaces the logger of the process, so it is not
// parallel. The console hides what comes from the context.
func TestFailureLogNamesTheJob(t *testing.T) {
	var out bytes.Buffer
	cfg := logger.DefaultConfig()
	cfg.Format = "console"
	l, _, err := logger.NewSlog(cfg, logger.WithStdout(&out))
	if err != nil {
		t.Fatal(err)
	}
	prev := slog.Default()
	logger.SetDefault(l)
	t.Cleanup(func() { logger.SetDefault(prev) })

	synctest.Test(t, func(t *testing.T) {
		s := newScheduler()
		_ = s.Add("report", "@every 1m", func(context.Context) error { return errors.New("boom") })
		stop := start(t, s)
		advance(time.Minute)
		_ = stop(context.Background())
	})
	if !strings.Contains(out.String(), "scheduled job failed") || !strings.Contains(out.String(), "module=jobs job=report err=boom") {
		t.Errorf("logs = %s", out.String())
	}
}

func TestStopWaitsForRunningJob(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var finished atomic.Bool
		s := newScheduler()
		_ = s.Add("report", "@every 1m", func(context.Context) error {
			time.Sleep(30 * time.Second) // ignores ctx
			finished.Store(true)
			return nil
		})
		stop := start(t, s)
		advance(time.Minute)

		if err := stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !finished.Load() {
			t.Error("Stop returned before the running job finished")
		}
	})
}

func TestConfigOverrides(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		off, on := false, true
		var a, b atomic.Int32
		s := newScheduler(scheduler.WithConfig(scheduler.Config{Jobs: map[string]scheduler.JobConfig{
			"a": {Enabled: &off},
			"b": {Schedule: "@every 10s", Enabled: &on},
		}}))
		_ = s.Add("a", "@every 1m", func(context.Context) error { a.Add(1); return nil })
		_ = s.Add("b", "@hourly", func(context.Context) error { b.Add(1); return nil }, scheduler.Disabled())
		stop := start(t, s)

		advance(time.Minute + time.Second)
		if a.Load() != 0 || b.Load() != 6 {
			t.Errorf("a ran %d (want 0, disabled), b ran %d (want 6, every 10s)", a.Load(), b.Load())
		}
		_ = stop(context.Background())
	})
}

func TestInitErrors(t *testing.T) {
	t.Parallel()

	noop := func(context.Context) error { return nil }
	tests := []struct {
		name    string
		cfg     scheduler.Config
		spec    string
		wantErr error
	}{
		{name: "unknown job in config", cfg: scheduler.Config{Jobs: map[string]scheduler.JobConfig{"typo": {}}}, spec: "@daily", wantErr: scheduler.ErrUnknownJob},
		{name: "bad schedule", spec: "61 * * * *"},
		{name: "bad location", cfg: scheduler.Config{Location: "Mars/Olympus"}, spec: "@daily"},
		{name: "bad overlap", cfg: scheduler.Config{Jobs: map[string]scheduler.JobConfig{"job": {Overlap: "queue"}}}, spec: "@daily"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newScheduler(scheduler.WithConfig(tt.cfg))
			_ = s.Add("job", tt.spec, noop)
			err := s.Init(context.Background())
			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Errorf("Init = %v, want error %v", err, tt.wantErr)
			}
		})
	}

	s := newScheduler()
	if err := s.Add("job", "@daily", noop); err != nil {
		t.Fatal(err)
	}
	if err := s.Add("job", "@daily", noop); !errors.Is(err, scheduler.ErrDuplicateJob) {
		t.Errorf("second Add = %v, want ErrDuplicateJob", err)
	}
	_ = s.Init(context.Background())
	if err := s.Add("late", "@daily", noop); !errors.Is(err, scheduler.ErrAddAfterInit) {
		t.Errorf("Add after Init = %v, want ErrAddAfterInit", err)
	}
}

func TestSchedulerInApp(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var n atomic.Int32
		s := newScheduler()
		_ = s.Add("tick", "@every 1s", func(context.Context) error { n.Add(1); return nil })
		a := app.Instance(app.WithDrainDelay(0))
		_ = a.Register(s)
		stop := chassistest.Start(t, a)

		advance(5*time.Second + time.Millisecond)
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		if n.Load() != 5 {
			t.Errorf("tick ran %d times in 5s, want 5", n.Load())
		}
	})
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := chassistest.NewMetrics(t)
		s := newScheduler(scheduler.WithMeterProvider(m.Provider))
		_ = s.Add("tick", "@every 1m", func(context.Context) error { return nil })
		_ = s.Add("broken", "@every 1m", func(context.Context) error { panic("nil map") })
		_ = s.Add("slow", "@every 1m", func(ctx context.Context) error { <-ctx.Done(); return nil })
		stop := start(t, s)
		advance(2*time.Minute + time.Second)

		job := func(name string) []attribute.KeyValue {
			return []attribute.KeyValue{attribute.String("scheduler", "jobs"), attribute.String("job", name)}
		}
		runs := func(name, result string) float64 {
			v, _ := m.Value(t, "chassis.scheduler.runs", append(job(name), attribute.String("result", result))...)
			return v
		}
		if runs("tick", "ok") != 2 || runs("broken", "panic") != 2 || runs("slow", "skipped") != 1 {
			t.Errorf("runs: tick ok %v (want 2), broken panic %v (want 2), slow skipped %v (want 1)",
				runs("tick", "ok"), runs("broken", "panic"), runs("slow", "skipped"))
		}
		if v, _ := m.Value(t, "chassis.scheduler.run.duration", job("tick")...); v != 2 {
			t.Errorf("run.duration count = %v, want 2", v)
		}
		want := float64(time.Now().Add(-time.Second).Unix())
		if v, _ := m.Value(t, "chassis.scheduler.last.success", job("tick")...); v != want {
			t.Errorf("last.success = %v, want %v", v, want)
		}
		if _, ok := m.Value(t, "chassis.scheduler.last.success", job("broken")...); ok {
			t.Error("last.success reported for a job that never succeeded")
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_ = stop(ctx)
	})
}
