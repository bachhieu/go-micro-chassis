package fluentd

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/tinylib/msgp/msgp"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/logger/sink"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// forward is a forward input: every message it receives, [tag, time, record,
// option], goes to messages.
type forward struct {
	ln       net.Listener
	messages chan []any
}

func listen(t *testing.T, addr string) *forward {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	f := &forward{ln: ln, messages: make(chan []any, 100)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			r := msgp.NewReader(conn)
			for {
				v, err := r.ReadIntf()
				if err != nil {
					break
				}
				f.messages <- v.([]any)
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); <-done })
	return f
}

func (f *forward) next(t *testing.T) (tag string, record map[string]any) {
	t.Helper()
	select {
	case m := <-f.messages:
		return m[0].(string), m[2].(map[string]any)
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
		return "", nil
	}
}

// TestModule goes from the config section to the server. It replaces the
// config and the logger of the process: not parallel.
func TestModule(t *testing.T) {
	f := listen(t, "127.0.0.1:0")
	c, err := config.New(config.WithOverrides(map[string]any{"log.sinks.fluentd.addr": f.ln.Addr().String()}))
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
	if err := m.Init(app.ContextWithConfig(context.Background(), app.Config{Name: "orders"})); err != nil {
		t.Fatal(err)
	}
	logger.Warn(context.Background(), "stock low", "order", int64(9007199254740993), "ratio", 0.5, "items", []int{1, 2})
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}

	tag, rec := f.next(t)
	if tag != "orders" || rec["msg"] != "stock low" || rec["level"] != "WARN" || rec["order"] != int64(9007199254740993) || rec["ratio"] != 0.5 {
		t.Errorf("message = %s %v", tag, rec)
	}
	if items, _ := rec["items"].([]any); len(items) != 2 || items[0] != int64(1) {
		t.Errorf("items = %v", rec["items"])
	}
}

func TestSendConnectsWhenTheServerIsUp(t *testing.T) {
	t.Parallel()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nothing listens there now

	cfg := DefaultConfig()
	cfg.Addr, cfg.Tag = addr, "svc"
	s := &sender{cfg: cfg, cfgSet: true}
	if _, err := s.Init(context.Background()); err != nil {
		t.Fatalf("Init = %v, want nil while the server is down", err)
	}
	entries := []sink.Entry{{Time: time.Now(), Line: []byte(`{"msg":"a"}`)}}
	if n, err := s.Send(context.Background(), entries); n != 0 || err == nil {
		t.Errorf("Send = %d, %v, want an error", n, err)
	}

	f := listen(t, addr)
	if n, err := s.Send(context.Background(), entries); n != 1 || err != nil {
		t.Errorf("Send = %d, %v", n, err)
	}
	if tag, rec := f.next(t); tag != "svc" || rec["msg"] != "a" {
		t.Errorf("message = %s %v", tag, rec)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := s.Send(ctx, entries); n != 0 || err == nil {
		t.Errorf("Send after the deadline = %d, %v", n, err)
	}
	if err := s.Close(); err != nil {
		t.Error(err)
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	for _, addr := range []string{"", "fluentd", ":24224", "fluentd:x", "fluentd:0"} {
		cfg := DefaultConfig()
		cfg.Addr = addr
		if cfg.Validate() == nil {
			t.Errorf("addr %q accepted", addr)
		}
	}
	if err := DefaultConfig().Validate(); err != nil {
		t.Errorf("default config: %v", err)
	}
}
