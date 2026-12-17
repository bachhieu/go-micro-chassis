// Package scheduler runs jobs on cron schedules, as an app module: Init
// reads the config and parses the schedules, Start fires the jobs, Stop
// stops firing and waits for the running jobs within the shutdown
// deadline.
//
//	s := scheduler.New("jobs")
//	_ = s.Add("cleanup", "0 3 * * *", cleanup, scheduler.WithTimeout(10*time.Minute))
//	_ = s.Add("refresh", "@every 30s", refresh)
//	_ = a.Register(db, s)
//
// The config section schedulers.<name> can change a job by name, e.g. turn
// it off in staging. A job that fails or panics is logged and passed to the
// error handler; it is never retried before its next scheduled time.
//
// Every replica of the service runs the jobs, unless the config sets
// single_replica: then one replica runs all of them, and another takes over
// when it stops or dies. A run that is due in between is not made up for, and
// no job runs while Redis is down. Jobs that each replica needs, such as
// cleaning a local cache, go to another scheduler.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/robfig/cron/v3"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Job is the work of a scheduled job.
type Job func(ctx context.Context) error

// Errors returned by Add and Init.
var (
	// ErrDuplicateJob means two jobs have the same name.
	ErrDuplicateJob = errors.New("scheduler: duplicate job")
	// ErrUnknownJob means the config names a job that was not added.
	ErrUnknownJob = errors.New("scheduler: unknown job")
	// ErrAddAfterInit means a job was added after Init.
	ErrAddAfterInit = errors.New("scheduler: job added after Init")
)

// Stats are the counters of a job.
type Stats struct {
	// Runs is how many runs started.
	Runs int64
	// Failures is how many runs returned an error or panicked.
	Failures int64
	// Skipped is how many due runs were skipped by OverlapSkip.
	Skipped int64
	// LastStart is when the last run started.
	LastStart time.Time
	// LastDuration is how long the last finished run took.
	LastDuration time.Duration
	// LastSuccess is when the last successful run finished.
	LastSuccess time.Time
}

type job struct {
	name     string
	spec     string
	fn       Job
	timeout  time.Duration
	overlap  Overlap
	disabled bool
	schedule cron.Schedule

	attrs metric.MeasurementOption // scheduler and job, for metrics

	// guarded by Scheduler.mu
	running map[*run]struct{}
	stats   Stats
}

type run struct{ cancel context.CancelFunc }

// JobOption configures a job.
type JobOption func(*job)

// WithTimeout bounds each run of the job.
func WithTimeout(d time.Duration) JobOption { return func(j *job) { j.timeout = d } }

// WithOverlap sets the overlap policy of the job; the default is
// OverlapSkip.
func WithOverlap(o Overlap) JobOption { return func(j *job) { j.overlap = o } }

// Disabled adds the job turned off; the config can turn it on.
func Disabled() JobOption { return func(j *job) { j.disabled = true } }

// Scheduler fires jobs on their schedules. It implements app.Module.
type Scheduler struct {
	name    string
	cfg     Config
	cfgSet  bool
	onError func(ctx context.Context, job string, err error)

	mu    sync.Mutex
	jobs  map[string]*job
	order []string
	init  bool
	loc   *time.Location

	locker  Locker      // nil: every replica runs the jobs
	leading atomic.Bool // this replica holds the lock

	stop     chan struct{}
	stopOnce sync.Once
	base     context.Context // cancelled when the runs must end
	cancel   context.CancelFunc
	loops    sync.WaitGroup // one per enabled job, or the one of lead
	runs     sync.WaitGroup // running jobs

	meterProvider metric.MeterProvider // nil: the global provider
	metrics       *schedulerMetrics
	metricsDone   sync.Once
}

var _ app.Module = (*Scheduler)(nil)

// Option configures a Scheduler.
type Option func(*Scheduler)

// WithConfig sets the config and skips the config section.
func WithConfig(c Config) Option { return func(s *Scheduler) { s.cfg, s.cfgSet = c, true } }

// WithErrorHandler calls fn with every failed run: the job error or, for a
// panic, an *apperr.Error with CodePanic and the stack.
func WithErrorHandler(fn func(ctx context.Context, job string, err error)) Option {
	return func(s *Scheduler) { s.onError = fn }
}

// New returns a scheduler named name; its config section is
// schedulers.<name>.
func New(name string, opts ...Option) *Scheduler {
	s := &Scheduler{name: name, jobs: map[string]*job{}, stop: make(chan struct{})}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Add registers a job before Init. schedule is a five-field cron expression
// or a descriptor such as @daily or "@every 30s"; it is parsed in Init,
// after the config may have replaced it.
func (s *Scheduler) Add(name, schedule string, fn Job, opts ...JobOption) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.init:
		return ErrAddAfterInit
	case name == "" || fn == nil:
		return fmt.Errorf("scheduler %s: job needs a name and a function", s.name)
	case s.jobs[name] != nil:
		return fmt.Errorf("%w: %q", ErrDuplicateJob, name)
	}
	j := &job{name: name, spec: schedule, fn: fn, overlap: OverlapSkip, running: map[*run]struct{}{}}
	for _, opt := range opts {
		opt(j)
	}
	s.jobs[name] = j
	s.order = append(s.order, name)
	return nil
}

// Name returns the scheduler name.
func (s *Scheduler) Name() string { return s.name }

// Category returns "scheduler".
func (*Scheduler) Category() string { return "scheduler" }

// Validate does nothing: Init reads and validates the config.
func (*Scheduler) Validate(context.Context) error { return nil }

// Check returns nil: it has no health check of its own.
func (*Scheduler) Check(context.Context) error { return nil }

// Init reads the config section schedulers.<name>, unless WithConfig was
// given, applies the job overrides and parses every schedule.
func (s *Scheduler) Init(context.Context) error {
	cfg := s.cfg
	if !s.cfgSet {
		if err := config.UnmarshalKey(Section+"."+s.name, &cfg); err != nil {
			return fmt.Errorf("scheduler %s: %w", s.name, err)
		}
	}
	loc := time.UTC
	if cfg.Location != "" {
		l, err := time.LoadLocation(cfg.Location)
		if err != nil {
			return fmt.Errorf("scheduler %s: location: %w", s.name, err)
		}
		loc = l
	}
	locker, err := openLocker(cfg)
	if err != nil {
		return fmt.Errorf("scheduler %s: %w", s.name, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(cfg.Jobs)) {
		j := s.jobs[name]
		if j == nil {
			return fmt.Errorf("scheduler %s: %w: %q is in the config but was not added", s.name, ErrUnknownJob, name)
		}
		o := cfg.Jobs[name]
		if o.Schedule != "" {
			j.spec = o.Schedule
		}
		if o.Timeout > 0 {
			j.timeout = o.Timeout
		}
		if o.Overlap != "" {
			j.overlap = o.Overlap
		}
		if o.Enabled != nil {
			j.disabled = !*o.Enabled
		}
	}
	for _, name := range s.order {
		j := s.jobs[name]
		sched, err := cron.ParseStandard(j.spec)
		if err != nil {
			return fmt.Errorf("scheduler %s: job %q: schedule %q: %w", s.name, name, j.spec, err)
		}
		switch j.overlap {
		case OverlapSkip, OverlapAllow, OverlapReplace:
		default:
			return fmt.Errorf("scheduler %s: job %q: unknown overlap %q", s.name, name, j.overlap)
		}
		j.schedule = sched
	}
	for _, j := range s.jobs {
		j.attrs = s.jobAttrs(j.name, "")
	}
	s.locker = locker
	m, err := s.newMetrics()
	if err != nil {
		return err
	}
	s.cfg, s.loc, s.init, s.metrics = cfg, loc, true, m
	return nil
}

// Start fires the enabled jobs on their schedules, calls ready and blocks
// until Stop, or until ctx ends.
func (s *Scheduler) Start(ctx context.Context, ready func()) error {
	base, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.base, s.cancel = base, cancel
	if s.locker != nil {
		s.loops.Go(func() { s.lead(base) })
	} else {
		s.startLoops(base, &s.loops)
	}
	ready()
	select {
	case <-s.stop:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("scheduler %s: %w", s.name, ctx.Err())
	}
}

// startLoops starts the loop of every enabled job in wg. base is the parent of
// every run.
func (s *Scheduler) startLoops(base context.Context, wg *sync.WaitGroup) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range s.order {
		if j := s.jobs[name]; !j.disabled {
			wg.Go(func() { s.loop(base, j) })
		}
	}
}

// Stop stops firing jobs and waits for the running ones. When ctx ends
// first, it cancels them and still waits for them to return.
func (s *Scheduler) Stop(ctx context.Context) error {
	s.stopOnce.Do(func() { close(s.stop) })
	defer s.metricsDone.Do(func() {
		if s.metrics != nil {
			s.metrics.unregister()
		}
	})
	if s.base == nil {
		return nil // never started
	}
	done := make(chan struct{})
	go func() { s.loops.Wait(); s.runs.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		s.cancel()
		<-done
	}
	s.cancel()
	return nil
}

// Stats returns the counters of the named job.
func (s *Scheduler) Stats(name string) (Stats, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[name]
	if j == nil {
		return Stats{}, false
	}
	return j.stats, true
}

// loop fires j at each scheduled time until Stop or the end of base, the parent
// of every run.
func (s *Scheduler) loop(base context.Context, j *job) {
	for {
		now := time.Now().In(s.loc)
		next := j.schedule.Next(now)
		if next.IsZero() {
			return // the schedule never fires again
		}
		t := time.NewTimer(next.Sub(now))
		select {
		case <-s.stop:
			t.Stop()
			return
		case <-base.Done():
			t.Stop()
			return
		case <-t.C:
			if base.Err() != nil {
				return
			}
			s.fire(base, j)
		}
	}
}

// fire starts a run of j according to its overlap policy.
func (s *Scheduler) fire(base context.Context, j *job) {
	s.mu.Lock()
	if len(j.running) > 0 {
		switch j.overlap {
		case OverlapSkip:
			j.stats.Skipped++
			s.mu.Unlock()
			s.metrics.skipped(base, s, j)
			logger.Warn(base, "scheduled job skipped: previous run still running", "module", s.name, "job", j.name)
			return
		case OverlapReplace:
			for r := range j.running {
				r.cancel()
			}
		}
	}
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if j.timeout > 0 {
		ctx, cancel = context.WithTimeout(base, j.timeout)
	} else {
		ctx, cancel = context.WithCancel(base)
	}
	r := &run{cancel: cancel}
	j.running[r] = struct{}{}
	j.stats.Runs++
	j.stats.LastStart = time.Now()
	s.mu.Unlock()

	s.runs.Go(func() { s.run(ctx, j, r) })
}

// run runs j once, recovers a panic and records the result.
func (s *Scheduler) run(ctx context.Context, j *job, r *run) {
	defer r.cancel()
	ctx = logger.WithAttrs(ctx, "module", s.name, "job", j.name)
	begin := time.Now()
	err := func() (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = apperr.NewPanicError(s.name+"/"+j.name, "", rec, debug.Stack())
			}
		}()
		return j.fn(ctx)
	}()

	s.mu.Lock()
	delete(j.running, r)
	took := time.Since(begin)
	j.stats.LastDuration = took
	if err != nil {
		j.stats.Failures++
	} else {
		j.stats.LastSuccess = time.Now()
	}
	s.mu.Unlock()
	s.metrics.record(ctx, s, j, err, took)

	if err == nil {
		return
	}
	args := []any{"module", s.name, "job", j.name, "err", err}
	if pe, ok := errors.AsType[*apperr.Error](err); ok && len(pe.Stack) > 0 {
		args = append(args, "stack", string(pe.Stack))
	}
	logger.Error(ctx, "scheduled job failed", args...)
	if s.onError != nil {
		s.onError(ctx, j.name, err)
	}
}
