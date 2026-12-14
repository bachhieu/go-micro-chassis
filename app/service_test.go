package app

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/bachhieu/go-micro-chassis/core/chassiserr"
	"github.com/bachhieu/go-micro-chassis/core/metadata"
)

// fakeService records its calls; runErr makes Run fail at once.
type fakeService struct {
	initErr error
	runErr  error

	mu    sync.Mutex
	calls []string
	info  metadata.Info
}

func (s *fakeService) add(call string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
}

func (s *fakeService) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func (s *fakeService) Init(ctx context.Context) error {
	s.add("init")
	s.mu.Lock()
	s.info, _ = metadata.FromContext(ctx)
	s.mu.Unlock()
	return s.initErr
}

func (s *fakeService) Run(ctx context.Context) error {
	s.add("run")
	if s.runErr != nil {
		return s.runErr
	}
	<-ctx.Done()
	return ctx.Err()
}

func (s *fakeService) Close(context.Context) error {
	s.add("close")
	return nil
}

func TestServiceModule(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	tests := map[string]struct {
		svc       *fakeService
		shutdown  bool
		wantCalls []string
		wantErr   *chassiserr.Error
	}{
		"clean stop": {
			svc: &fakeService{}, shutdown: true,
			wantCalls: []string{"init", "run", "close"},
		},
		"init fails": {
			svc:       &fakeService{initErr: boom},
			wantCalls: []string{"init"},
			wantErr:   &chassiserr.Error{Module: "orders", Phase: chassiserr.PhaseInit, Code: chassiserr.CodeInitFailed},
		},
		"run fails": {
			svc:       &fakeService{runErr: boom},
			wantCalls: []string{"init", "run", "close"},
			wantErr:   &chassiserr.Error{Module: "orders", Phase: chassiserr.PhaseStart, Code: chassiserr.CodeRuntimeFailed},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newTestApp(WithName("orders"))
			if err := a.Register(ServiceModule(a.Info().Name, tt.svc)); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := runApp(ctx, a)
			if tt.shutdown {
				waitRunning(t, a)
				cancel()
			}
			err := result(t, done)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
			if tt.wantErr != nil && (!errors.Is(err, tt.wantErr) || !errors.Is(err, boom)) {
				t.Fatalf("Run = %v, want %v wrapping boom", err, tt.wantErr)
			}
			if got := tt.svc.list(); strings.Join(got, ",") != strings.Join(tt.wantCalls, ",") {
				t.Errorf("calls = %v, want %v", got, tt.wantCalls)
			}
		})
	}
}

func TestServiceModuleStoppedBeforeStart(t *testing.T) {
	t.Parallel()

	// The second module fails Init, so the service is stopped without
	// having been started: Close runs, Run never does.
	svc := &fakeService{}
	a := newTestApp()
	_ = a.Register(ServiceModule("", svc), ServiceModule("db", &fakeService{initErr: errors.New("down")}))

	if err := a.Run(context.Background()); err == nil {
		t.Fatal("Run = nil, want error")
	}
	if got := strings.Join(svc.list(), ","); got != "init,close" {
		t.Errorf("calls = %s, want init,close", got)
	}
}

func TestServiceGetsMetadata(t *testing.T) {
	t.Parallel()

	svc := &fakeService{}
	a := newTestApp(WithName("orders"), WithVersion("2.0.0"))
	m := ServiceModule("", svc)
	if m.Name() != "service" {
		t.Errorf("default name = %q, want service", m.Name())
	}
	_ = a.Register(m)
	ctx, cancel := context.WithCancel(context.Background())
	done := runApp(ctx, a)
	waitRunning(t, a)
	cancel()
	if err := result(t, done); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.info != a.Info() {
		t.Errorf("ctx info = %+v, want %+v", svc.info, a.Info())
	}
}

func TestBanner(t *testing.T) {
	t.Parallel()

	on, off := true, false
	tests := map[string]struct {
		banner    bannerConfig
		wantPrint bool
		wantColor bool
	}{
		"auto, not a terminal": {bannerConfig{}, false, false},
		"forced on, no color":  {bannerConfig{enabled: &on, color: &off}, true, false},
		"forced on, color":     {bannerConfig{enabled: &on, color: &on}, true, true},
		"forced off":           {bannerConfig{enabled: &off}, false, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			tt.banner.out = &out
			a := newTestApp(WithName("orders"), WithVersion("2.0.0"))
			a.banner = tt.banner
			_ = a.Register(ServiceModule("api", &fakeService{}))
			_ = a.RegisterOptional(ServiceModule("cache", &fakeService{runErr: errors.New("down")}))

			ctx, cancel := context.WithCancel(context.Background())
			done := runApp(ctx, a)
			waitRunning(t, a)
			cancel()
			_ = result(t, done)

			got := out.String()
			if !tt.wantPrint {
				if got != "" {
					t.Errorf("banner printed: %q", got)
				}
				return
			}
			for _, want := range []string{"go-micro-chassis", "orders", "2.0.0", a.Info().InstanceID, "PID", "GOMAXPROCS", "api", "cache (", "Started in"} {
				if !strings.Contains(got, want) {
					t.Errorf("banner missing %q:\n%s", want, got)
				}
			}
			if strings.Contains(got, "\x1b[") != tt.wantColor {
				t.Errorf("color = %v, want %v:\n%q", !tt.wantColor, tt.wantColor, got)
			}
		})
	}
}
