package health

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/goleak"

	"github.com/bachhieu/go-micro-chassis/logger"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func newTestChecker(timeout, ttl time.Duration) *Checker {
	return NewChecker(timeout, ttl, logger.Nop())
}

func TestAggregate(t *testing.T) {
	t.Parallel()

	ok := Result{Name: "a", Status: StatusHealthy}
	optFail := Result{Name: "b", Status: StatusUnhealthy, Optional: true}
	reqFail := Result{Name: "c", Status: StatusUnhealthy}

	tests := map[string]struct {
		in        []Result
		want      Status
		wantReady bool
	}{
		"no checks":      {want: StatusHealthy, wantReady: true},
		"all healthy":    {in: []Result{ok}, want: StatusHealthy, wantReady: true},
		"optional fails": {in: []Result{ok, optFail}, want: StatusDegraded, wantReady: true},
		"required fails": {in: []Result{ok, reqFail}, want: StatusUnhealthy},
		"both fail":      {in: []Result{optFail, reqFail}, want: StatusUnhealthy},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := Aggregate(tt.in)
			if r.Status != tt.want || r.Ready() != tt.wantReady || r.Checks == nil {
				t.Errorf("Aggregate = %+v, want %s ready=%v", r, tt.want, tt.wantReady)
			}
		})
	}
}

func TestReportJSONHidesErrors(t *testing.T) {
	t.Parallel()

	r := Aggregate([]Result{{Name: "db", Status: StatusUnhealthy, Err: errors.New("password=hunter2"), Duration: time.Second}})
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), `{"status":"unhealthy","checks":[{"name":"db","status":"unhealthy"}]}`; got != want {
		t.Errorf("JSON = %s\nwant   %s", got, want)
	}
}

func TestCheckerRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testCheckerRun)
}

func testCheckerRun(t *testing.T) {
	c := newTestChecker(50*time.Millisecond, 0)
	c.Add("ok", false, func(context.Context) error { return nil })
	c.Add("fails", true, func(context.Context) error { return errors.New("down") })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c.Add("hangs", false, func(context.Context) error { <-release; return nil }) // ignores ctx
	c.Add("panics", false, func(context.Context) error { panic("boom") })

	results := c.Run(context.Background())
	want := []Status{StatusHealthy, StatusUnhealthy, StatusUnhealthy, StatusUnhealthy}
	if len(results) != len(want) {
		t.Fatalf("results = %+v", results)
	}
	for i, r := range results {
		if r.Status != want[i] {
			t.Errorf("%s = %s, want %s (err %v)", r.Name, r.Status, want[i], r.Err)
		}
	}
	if !errors.Is(results[2].Err, context.DeadlineExceeded) {
		t.Errorf("hang err = %v, want deadline exceeded", results[2].Err)
	}
	if !results[1].Optional || results[0].Optional {
		t.Error("optional flag not kept")
	}
}

func TestCheckerCache(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	now := time.Unix(0, 0)
	var mu sync.Mutex
	c := newTestChecker(DefaultTimeout, time.Second)
	c.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	c.Add("db", false, func(context.Context) error { calls.Add(1); return nil })

	c.Run(context.Background())
	c.Run(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("calls = %d within TTL, want 1", calls.Load())
	}
	mu.Lock()
	now = now.Add(2 * time.Second)
	mu.Unlock()
	c.Run(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("calls = %d after TTL, want 2", calls.Load())
	}
}

func TestCheckerSharesConcurrentRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testCheckerSharesConcurrentRun)
}

func testCheckerSharesConcurrentRun(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	c := newTestChecker(DefaultTimeout, time.Minute)
	c.Add("db", false, func(context.Context) error {
		calls.Add(1)
		<-release
		return nil
	})

	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { c.Run(context.Background()) })
	}
	synctest.Wait() // every caller is waiting on the one run
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1 shared run", calls.Load())
	}
}

func TestCheckerCallerGivesUp(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testCheckerCallerGivesUp)
}

func testCheckerCallerGivesUp(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	c := newTestChecker(DefaultTimeout, DefaultCacheTTL)
	c.Add("db", false, func(context.Context) error { <-release; return nil })
	go c.Run(context.Background()) // the shared run

	synctest.Wait() // the shared run is in progress
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	results := c.Run(ctx)
	if len(results) != 1 || results[0].Status != StatusUnhealthy {
		t.Errorf("results = %+v, want db unhealthy", results)
	}
}
