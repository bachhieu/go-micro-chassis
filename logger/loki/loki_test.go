package loki

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/logger/sink"
)

var at = time.Unix(1700000000, 123456789)

func newSender(t *testing.T, cfg Config) *sender {
	t.Helper()
	s := &sender{cfg: cfg, cfgSet: true}
	ctx := app.ContextWithConfig(context.Background(), app.Config{Name: "orders", Environment: "prod"})
	if _, err := s.Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSend(t *testing.T) {
	t.Parallel()
	type push struct {
		Streams []struct {
			Stream map[string]string
			Values [][2]string
		}
	}
	var got push
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		if r.Method != http.MethodPost || r.URL.Path != "/loki/api/v1/push" || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("X-Scope-OrgID") != "team-a" || user != "u" || pass != "p" {
			t.Errorf("request = %s %s %v", r.Method, r.URL, r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.URL, cfg.TenantID, cfg.Username, cfg.Password = srv.URL+"/", "team-a", "u", "p"
	cfg.Labels = map[string]string{"region": "hn"}
	s := newSender(t, cfg)
	n, err := s.Send(context.Background(), []sink.Entry{
		{Time: at, Level: slog.LevelInfo, Line: []byte(`{"msg":"a"}`)},
		{Time: at, Level: slog.LevelError, Line: []byte(`{"msg":"b"}`)},
		{Time: at, Level: slog.LevelInfo, Line: []byte(`{"msg":"c"}`)},
	})
	if n != 3 || err != nil {
		t.Fatalf("Send = %d, %v", n, err)
	}
	if len(got.Streams) != 2 {
		t.Fatalf("streams = %+v, want one per level", got.Streams)
	}
	info := got.Streams[0]
	if want := map[string]string{"service": "orders", "env": "prod", "region": "hn", "level": "info"}; !maps.Equal(info.Stream, want) {
		t.Errorf("labels = %v, want %v", info.Stream, want)
	}
	if len(info.Values) != 2 || info.Values[1] != [2]string{"1700000000123456789", `{"msg":"c"}`} {
		t.Errorf("values = %q", info.Values)
	}
}

func TestSendFailure(t *testing.T) {
	t.Parallel()
	for status, rejected := range map[int]bool{400: true, 401: true, 429: false, 500: false, 503: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "the reason", status)
		}))
		cfg := DefaultConfig()
		cfg.URL = srv.URL
		n, err := newSender(t, cfg).Send(context.Background(), []sink.Entry{{Time: at, Line: []byte(`{}`)}})
		if n != 0 || err == nil || !strings.Contains(err.Error(), "the reason") || errors.Is(err, sink.ErrRejected) != rejected {
			t.Errorf("status %d: Send = %d, %v; want rejected = %v", status, n, err, rejected)
		}
		srv.Close()
	}
}

// TestModule goes from the config section to the server. It replaces the
// config and the logger of the process: not parallel.
func TestModule(t *testing.T) {
	bodies := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- string(b)
	}))
	defer srv.Close()
	c, err := config.New(config.WithOverrides(map[string]any{"log.sinks.loki.url": srv.URL, "log.sinks.loki.batch_size": 100, "log.sinks.loki.labels.region": "hn"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
	l, _, err := logger.NewSlog(logger.DefaultConfig(), logger.WithStdout(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	prev := slog.Default()
	logger.SetDefault(l)
	t.Cleanup(func() { logger.SetDefault(prev) })

	m := New()
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	logger.Error(context.Background(), "payment failed", "order", 7)
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b := <-bodies; !strings.Contains(b, `"level":"error","region":"hn"`) || !strings.Contains(b, `payment failed`) || !strings.Contains(b, `\"order\":7`) {
		t.Errorf("body = %s", b)
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"", "loki:3100", "ftp://loki", "http://"} {
		cfg := DefaultConfig()
		cfg.URL = u
		if cfg.Validate() == nil {
			t.Errorf("url %q accepted", u)
		}
	}
	cfg := DefaultConfig()
	cfg.URL, cfg.Timeout = "http://loki:3100", 0
	if cfg.Validate() == nil {
		t.Error("timeout 0 accepted")
	}
}
