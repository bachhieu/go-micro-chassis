package sink_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/logger/sink"
)

// The tests replace the logger of the process: they are not parallel.
func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// useLogger makes a JSON logger the one of the process and returns its output,
// to read once the sink has stopped.
func useLogger(t *testing.T) *bytes.Buffer {
	t.Helper()
	var stdout bytes.Buffer
	l, _, err := logger.NewSlog(logger.DefaultConfig(), logger.WithStdout(&stdout))
	if err != nil {
		t.Fatal(err)
	}
	prev := slog.Default()
	logger.SetDefault(l)
	t.Cleanup(func() { logger.SetDefault(prev) })
	return &stdout
}

// fakeSender records the messages sent. fail, if set, decides the result of
// each call.
type fakeSender struct {
	cfg    sink.Config
	fail   func(ctx context.Context, call int, entries []sink.Entry) (int, error)
	closed bool

	mu    sync.Mutex
	calls int
	sent  []string
}

func (f *fakeSender) Init(context.Context) (sink.Config, error) { return f.cfg, nil }
func (f *fakeSender) Close() error                              { f.closed = true; return nil }

func (f *fakeSender) Send(ctx context.Context, entries []sink.Entry) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	n, err := len(entries), error(nil)
	if f.fail != nil {
		n, err = f.fail(ctx, f.calls, entries)
	}
	for _, e := range entries[:n] {
		f.sent = append(f.sent, string(e.Line))
	}
	return n, err
}

func start(t *testing.T, f *fakeSender) *sink.Sink {
	t.Helper()
	if f.cfg == (sink.Config{}) {
		f.cfg = sink.DefaultConfig()
	}
	s := sink.New("fake", f)
	if err := s.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func stop(t *testing.T, s *sink.Sink) {
	t.Helper()
	if err := s.Stop(context.Background()); err != nil {
		t.Errorf("Stop = %v", err)
	}
}

// count returns how many lines hold text.
func count(lines []string, text string) int {
	n := 0
	for _, l := range lines {
		n += strings.Count(l, text)
	}
	return n
}

func TestRecordsAreSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		useLogger(t)
		f := &fakeSender{}
		s := start(t, f)

		ctx := oteltrace.ContextWithSpanContext(context.Background(), oteltrace.NewSpanContext(oteltrace.SpanContextConfig{TraceID: oteltrace.TraceID{1}, SpanID: oteltrace.SpanID{2}}))
		ctx = logger.WithAttrs(ctx, "request_id", "r-1")
		logger.With("module", "db").Info(ctx, "login", "password", "s3cret", "user", slog.GroupValue(slog.Int("id", 7)))
		logger.Debug(ctx, "below the level")

		time.Sleep(sink.DefaultConfig().FlushInterval + time.Millisecond) // sent without Stop
		synctest.Wait()
		f.mu.Lock()
		sent := slices.Clone(f.sent)
		f.mu.Unlock()
		if len(sent) != 1 {
			t.Fatalf("sent = %q, want the one record", sent)
		}
		for _, want := range []string{`"level":"INFO"`, `"msg":"login"`, `"module":"db"`, `"password":"[REDACTED]"`, `"user":{"id":7}`, `"request_id":"r-1"`, `"trace_id":"01000000000000000000000000000000"`, `"span_id":"0200000000000000"`} {
			if !strings.Contains(sent[0], want) {
				t.Errorf("record misses %s: %s", want, sent[0])
			}
		}

		logger.Info(ctx, "last words")
		stop(t, s)
		logger.Info(ctx, "after stop")
		if count(f.sent, "last words") != 1 || count(f.sent, "after stop") != 0 || !f.closed {
			t.Errorf("after Stop: closed = %v, sent = %q", f.closed, f.sent)
		}
	})
}

func TestFailedBatchIsSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stdout := useLogger(t)
		f := &fakeSender{}
		f.fail = func(_ context.Context, call int, entries []sink.Entry) (int, error) {
			switch call {
			case 1:
				return 1, errors.New("connection reset") // the first record went through
			case 2:
				panic("bug in the sender")
			default:
				return len(entries), nil
			}
		}
		s := start(t, f)
		for i := range 3 {
			logger.Info(context.Background(), fmt.Sprintf("record %d", i))
		}
		time.Sleep(time.Minute)
		stop(t, s)
		for i := range 3 {
			if n := count(f.sent, fmt.Sprintf("record %d", i)); n != 1 {
				t.Errorf("record %d sent %d times, want 1", i, n)
			}
		}
		if strings.Contains(stdout.String(), "log sink failed") {
			t.Errorf("a failure that was retried is reported:\n%s", stdout)
		}
	})
}

func TestServerDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stdout := useLogger(t)
		down := true
		f := &fakeSender{cfg: sink.Config{QueueSize: 10, BatchSize: 1, FlushInterval: time.Second}}
		f.fail = func(_ context.Context, _ int, entries []sink.Entry) (int, error) {
			if down {
				return 0, errors.New("connection refused")
			}
			return len(entries), nil
		}
		s := start(t, f)
		for range 100 { // never blocks: the queue holds 10
			logger.Info(context.Background(), "during the outage")
		}
		time.Sleep(time.Hour)
		f.mu.Lock()
		down = false
		f.mu.Unlock()
		logger.Info(context.Background(), "after the outage")
		time.Sleep(time.Minute)
		stop(t, s)

		out := stdout.String()
		if strings.Count(out, "log sink failed") != 1 || strings.Count(out, "log sink recovered") != 1 || !strings.Contains(out, `"msg":"log records not delivered"`) {
			t.Errorf("want the failure, the recovery and the loss once each:\n%s", out)
		}
		if count(f.sent, "after the outage") != 1 {
			t.Errorf("sent = %q", f.sent)
		}
	})
}

func TestRejectedBatchIsNotSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stdout := useLogger(t)
		f := &fakeSender{}
		f.fail = func(_ context.Context, call int, entries []sink.Entry) (int, error) {
			if call == 1 {
				return 0, fmt.Errorf("%w: bad labels", sink.ErrRejected)
			}
			return len(entries), nil
		}
		s := start(t, f)
		logger.Info(context.Background(), "refused")
		time.Sleep(time.Minute)
		stop(t, s)
		if count(f.sent, "refused") != 0 || !strings.Contains(stdout.String(), `"dropped":1`) {
			t.Errorf("sent = %q, stdout:\n%s", f.sent, stdout)
		}
	})
}

func TestStopDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stdout := useLogger(t)
		f := &fakeSender{}
		f.fail = func(ctx context.Context, _ int, _ []sink.Entry) (int, error) {
			<-ctx.Done() // a server that does not answer
			return 0, ctx.Err()
		}
		s := start(t, f)
		logger.Info(context.Background(), "stuck")

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		begin := time.Now()
		if err := s.Stop(ctx); err != nil {
			t.Errorf("Stop = %v, want nil: lost logs do not fail the shutdown", err)
		}
		if d := time.Since(begin); d != 3*time.Second {
			t.Errorf("Stop took %s, want the 3s of its deadline", d)
		}
		if !strings.Contains(stdout.String(), `"module":"fake","dropped":`) {
			t.Errorf("loss not reported:\n%s", stdout)
		}
	})
}

func TestInitErrors(t *testing.T) {
	useLogger(t)
	if err := sink.New("fake", &fakeSender{}).Init(context.Background()); err == nil {
		t.Error("a zero config is accepted")
	}
	prev := slog.Default()
	defer logger.SetDefault(prev)
	logger.SetDefault(slog.New(slog.DiscardHandler))
	err := sink.New("fake", &fakeSender{cfg: sink.DefaultConfig()}).Init(context.Background())
	if !errors.Is(err, logger.ErrNotChassisLogger) {
		t.Errorf("Init = %v, want ErrNotChassisLogger", err)
	}
}
