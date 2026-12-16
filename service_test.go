package chassis

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/apperr"
	"github.com/bachhieu/go-micro-chassis/chassistest"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// callLog collects lifecycle calls in order.
type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(call string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
}

func (l *callLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.calls, ",")
}

// fakeTransport serves until Shutdown; serveErr makes Serve fail at once.
type fakeTransport struct {
	log      *callLog
	name     string
	serveErr error
	stop     chan struct{}
	once     sync.Once
	cfg      app.Config
}

func newFakeTransport(log *callLog) *fakeTransport {
	return &fakeTransport{log: log, name: "http", stop: make(chan struct{})}
}

func (t *fakeTransport) Name() string { return t.name }

func (t *fakeTransport) Serve(ctx context.Context, ready func()) error {
	t.log.add(t.name + ".serve")
	t.cfg, _ = app.ConfigFromContext(ctx)
	if t.serveErr != nil {
		return t.serveErr
	}
	ready()
	<-t.stop
	return nil
}

func (t *fakeTransport) Shutdown(context.Context) error {
	t.log.add(t.name + ".shutdown")
	t.once.Do(func() { close(t.stop) })
	return nil
}

// dbModule is an infrastructure module without background work.
type dbModule struct{ log *callLog }

func (dbModule) Name() string                          { return "db" }
func (dbModule) Category() string                      { return "database" }
func (dbModule) Validate(context.Context) error        { return nil }
func (dbModule) Check(context.Context) error           { return nil }
func (m dbModule) Init(context.Context) error          { m.log.add("db.init"); return nil }
func (m dbModule) Start(context.Context, func()) error { m.log.add("db.start"); return nil }
func (m dbModule) Stop(context.Context) error          { m.log.add("db.stop"); return nil }

func newApp() *app.App {
	return app.New(app.WithName("orders"))
}

// serveAsync runs serve in the background and waits until the app runs.
func serveAsync(ctx context.Context, t *testing.T, a *app.App, tr Transport) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- New(a, tr).serve(ctx) }()
	select {
	case <-a.Running():
	case <-a.Done(): // startup failed: the caller reads the error from done
	}
	return done
}

func TestServeRunsTransportLast(t *testing.T) {
	t.Parallel()

	var log callLog
	a := newApp()
	_ = a.Register(dbModule{&log})
	tr := newFakeTransport(&log)

	ctx, cancel := context.WithCancel(context.Background())
	done := serveAsync(ctx, t, a, tr)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve = %v", err)
	}
	want := "db.init,db.start,http.serve,http.shutdown,db.stop"
	if got := log.String(); got != want {
		t.Errorf("calls = %s, want %s", got, want)
	}
	if tr.cfg.Name != "orders" {
		t.Errorf("transport ctx config = %+v", tr.cfg)
	}
}

func TestServeTransportFails(t *testing.T) {
	t.Parallel()

	var log callLog
	boom := errors.New("listen tcp :8080: address already in use")
	a := newApp()
	_ = a.Register(dbModule{&log})
	tr := newFakeTransport(&log)
	tr.serveErr = boom

	err := New(a, tr).serve(context.Background())
	if !errors.Is(err, boom) || !errors.Is(err, &apperr.Error{Module: "http", Phase: apperr.PhaseStart}) {
		t.Fatalf("serve = %v, want http start error wrapping boom", err)
	}
	if got := log.String(); got != "db.init,db.start,http.serve,http.shutdown,db.stop" {
		t.Errorf("calls = %s", got)
	}
}

func TestServeErrors(t *testing.T) {
	t.Parallel()

	var log callLog
	tests := map[string]struct {
		setup   func() (*app.App, Transport)
		wantErr error
	}{
		"nil app": {
			setup:   func() (*app.App, Transport) { return nil, newFakeTransport(&log) },
			wantErr: ErrNilApp,
		},
		"nil transport": {
			setup:   func() (*app.App, Transport) { return newApp(), nil },
			wantErr: ErrNilTransport,
		},
		"name taken by a module": {
			setup: func() (*app.App, Transport) {
				a := newApp()
				_ = a.Register(namedModule("http"))
				return a, newFakeTransport(&log)
			},
			wantErr: apperr.ErrDuplicateModule,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, tr := tt.setup()
			s := New(nil, tr)
			if a != nil {
				s = New(a, tr)
			}
			if err := s.serve(context.Background()); !errors.Is(err, tt.wantErr) {
				t.Fatalf("serve = %v, want %v", err, tt.wantErr)
			}
			if a != nil && a.State().String() != "created" {
				t.Errorf("state = %v, want created", a.State())
			}
		})
	}
}

// namedModule is a module that does nothing.
type namedModule string

func (m namedModule) Name() string                      { return string(m) }
func (namedModule) Category() string                    { return "test" }
func (namedModule) Validate(context.Context) error      { return nil }
func (namedModule) Check(context.Context) error         { return nil }
func (namedModule) Init(context.Context) error          { return nil }
func (namedModule) Start(context.Context, func()) error { return nil }
func (namedModule) Stop(context.Context) error          { return nil }

func TestServiceAccessors(t *testing.T) {
	t.Parallel()

	a := newApp()
	tr := &MockTransport{}
	s := New(a, tr)
	if s.App() != a || len(s.Transports()) != 1 || s.Transports()[0] != tr {
		t.Error("accessors do not return the app and transport given to New")
	}
}

func TestServeWithMockTransport(t *testing.T) {
	t.Parallel()

	a := newApp()
	tr := &MockTransport{Label: "http"}
	ctx, cancel := context.WithCancel(context.Background())
	done := serveAsync(ctx, t, a, tr)
	if !tr.Served() {
		t.Error("mock not served")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve = %v", err)
	}
	if !tr.ShutDown() {
		t.Error("mock not shut down")
	}
}

func TestServeManyTransports(t *testing.T) {
	t.Parallel()

	var log callLog
	a := newApp()
	if err := a.Register(dbModule{&log}); err != nil {
		t.Fatal(err)
	}
	main := newFakeTransport(&log)
	admin := newFakeTransport(&log)
	admin.name = "admin"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- New(a, main, admin).serve(ctx) }()
	<-a.Running()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	want := "db.init,db.start,admin.serve,http.serve,http.shutdown,admin.shutdown,db.stop"
	if got := log.String(); got != want {
		t.Errorf("calls = %s\nwant    %s", got, want)
	}

	if err := New(newApp(), main, nil).serve(context.Background()); !errors.Is(err, ErrNilTransport) {
		t.Errorf("nil transport in list: %v", err)
	}
}
