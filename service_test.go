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
	"github.com/bachhieu/go-micro-chassis/transport"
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

// fakeApp is an app.Application that runs one module: the transport.
type fakeApp struct {
	app.Application // nil: Service calls no other method

	registerErr error
	running     chan struct{}
	module      app.Module
	ran         bool
}

func newFakeApp() *fakeApp { return &fakeApp{running: make(chan struct{})} }

func (a *fakeApp) Register(modules ...app.Module) error {
	if a.registerErr != nil {
		return a.registerErr
	}
	a.module = modules[0]
	return nil
}

func (a *fakeApp) Run(ctx context.Context) error {
	a.ran = true
	result := make(chan error, 1)
	go func() { result <- a.module.Start(context.WithoutCancel(ctx), func() { close(a.running) }) }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return errors.Join(a.module.Stop(context.WithoutCancel(ctx)), <-result)
	}
}

// TestServeRunsTransportsLast is the only test that runs the App of the
// process: an App runs once.
func TestServeRunsTransportsLast(t *testing.T) {
	t.Parallel()

	var log callLog
	a := app.Instance(app.WithName("orders"))
	if err := a.Register(dbModule{&log}); err != nil {
		t.Fatal(err)
	}
	main := newFakeTransport(&log)
	admin := newFakeTransport(&log)
	admin.name = "admin"

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- New(a, main, admin).serve(ctx) }()
	select {
	case <-a.Running():
	case <-a.Done(): // startup failed: done has the error
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve = %v", err)
	}
	want := "db.init,db.start,admin.serve,http.serve,http.shutdown,admin.shutdown,db.stop"
	if got := log.String(); got != want {
		t.Errorf("calls = %s\nwant    %s", got, want)
	}
	if main.cfg.Name != "orders" {
		t.Errorf("transport ctx config = %+v", main.cfg)
	}
}

func TestServeTransportFails(t *testing.T) {
	t.Parallel()

	var log callLog
	tr := newFakeTransport(&log)
	tr.serveErr = errors.New("listen tcp :8080: address already in use")
	if err := New(newFakeApp(), tr).serve(context.Background()); !errors.Is(err, tr.serveErr) {
		t.Fatalf("serve = %v, want %v", err, tr.serveErr)
	}
}

func TestServeErrors(t *testing.T) {
	t.Parallel()

	var log callLog
	tr := newFakeTransport(&log)
	tests := map[string]struct {
		app        *fakeApp
		transports []transport.Transport
		wantErr    error
	}{
		"nil app":               {transports: []transport.Transport{tr}, wantErr: ErrNilApp},
		"no transport":          {app: newFakeApp(), wantErr: ErrNilTransport},
		"nil transport":         {app: newFakeApp(), transports: []transport.Transport{nil}, wantErr: ErrNilTransport},
		"nil transport in list": {app: newFakeApp(), transports: []transport.Transport{tr, nil}, wantErr: ErrNilTransport},
		"registration fails": {
			app:        &fakeApp{registerErr: apperr.ErrDuplicateModule},
			transports: []transport.Transport{tr}, wantErr: apperr.ErrDuplicateModule,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := New(nil, tt.transports...)
			if tt.app != nil {
				s = New(tt.app, tt.transports...)
			}
			if err := s.serve(context.Background()); !errors.Is(err, tt.wantErr) {
				t.Fatalf("serve = %v, want %v", err, tt.wantErr)
			}
			if tt.app != nil && tt.app.ran {
				t.Error("the app ran")
			}
		})
	}
}

func TestServiceAccessors(t *testing.T) {
	t.Parallel()

	a := newFakeApp()
	tr := newFakeTransport(&callLog{})
	s := New(a, tr)
	if s.App() != a || len(s.Transports()) != 1 || s.Transports()[0] != tr {
		t.Error("accessors do not return the app and transport given to New")
	}
}

func TestServeUntilCancelled(t *testing.T) {
	t.Parallel()

	a := newFakeApp()
	var log callLog
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- New(a, newFakeTransport(&log)).serve(ctx) }()
	<-a.running
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve = %v", err)
	}
	if got, want := log.String(), "http.serve,http.shutdown"; got != want {
		t.Errorf("calls = %s, want %s", got, want)
	}
}
