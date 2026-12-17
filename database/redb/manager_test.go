package redb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// fakeRedis answers RESP commands over in-memory connections: PING with
// PONG (or the error set for the address), HELLO with an error so the
// client falls back to RESP2, anything else with OK.
type fakeRedis struct {
	mu   sync.Mutex
	down map[string]bool // guarded by mu: addresses whose PING fails
	wg   sync.WaitGroup
}

func newFakeRedis(t *testing.T) *fakeRedis {
	t.Helper()
	f := &fakeRedis{down: map[string]bool{}}
	t.Cleanup(f.wg.Wait) // every connection is closed by its client first
	return f
}

func (f *fakeRedis) setDown(addr string, down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down[addr] = down
}

func (f *fakeRedis) isDown(addr string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.down[addr]
}

func (f *fakeRedis) dial(_ context.Context, _, addr string) (net.Conn, error) {
	client, server := net.Pipe()
	f.wg.Go(func() { f.serve(server, addr) })
	return client, nil
}

func (f *fakeRedis) serve(conn net.Conn, addr string) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		args, err := readCommand(r)
		if err != nil {
			return
		}
		var reply string
		switch strings.ToUpper(args[0]) {
		case "PING":
			reply = "+PONG\r\n"
			if f.isDown(addr) {
				reply = "-ERR server down\r\n"
			}
		case "HELLO":
			reply = "-ERR unknown command 'HELLO'\r\n"
		default:
			reply = "+OK\r\n"
		}
		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

// readCommand reads one RESP array of bulk strings.
func readCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("unexpected %q", line)
	}
	n, err := strconv.Atoi(strings.TrimSpace(line[1:]))
	if err != nil || n < 1 {
		return nil, fmt.Errorf("bad array header %q", line)
	}
	args := make([]string, n)
	for i := range args {
		if _, err := r.ReadString('\n'); err != nil { // $<len>
			return nil, err
		}
		arg, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		args[i] = strings.TrimSuffix(arg, "\r\n")
	}
	return args, nil
}

func newTestManager(t *testing.T, opts ...Option) (*Manager, *fakeRedis) {
	t.Helper()
	f := newFakeRedis(t)
	m := NewManager(opts...)
	m.dialer = f.dial
	t.Cleanup(func() { _ = m.Stop(context.Background()) })
	return m, f
}

// clients returns a config with one client per name; client i listens on
// 127.0.0.<i+1>:6379. Addresses are IPs: go-redis resolves host names.
func clients(names ...string) Config {
	cfg := Config{Clients: map[string]ClientConfig{}}
	for i, n := range names {
		c := DefaultClientConfig()
		c.Addrs = []string{addr(i)}
		cfg.Clients[n] = c
	}
	return cfg
}

func addr(i int) string { return fmt.Sprintf("127.0.0.%d:6379", i+1) }

func TestInitReadsClientsWithDefaults(t *testing.T) {
	c, err := config.New(config.WithOverrides(map[string]any{
		"redis.cache.addrs":     []string{addr(0)},
		"redis.cache.pool_size": 7,
		"redis.sessions.addrs":  addr(1),
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))

	m, _ := newTestManager(t)
	if err := m.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	cache, err := m.Client("cache")
	if err != nil {
		t.Fatal(err)
	}
	single, ok := cache.(*redis.Client)
	if !ok {
		t.Fatalf("cache is %T, want a single node client", cache)
	}
	if got := single.Options(); got.PoolSize != 7 || got.ReadTimeout != DefaultClientConfig().ReadTimeout {
		t.Errorf("cache options: pool_size %d read_timeout %v, want 7 and the default", got.PoolSize, got.ReadTimeout)
	}
	if _, err := m.Client("sessions"); err != nil {
		t.Fatalf("Client(sessions): %v", err)
	}
}

func TestInitRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name      string
		overrides map[string]any
		want      string
	}{
		{"no clients", map[string]any{"other.key": 1}, "no clients configured"},
		{"not a client", map[string]any{"redis.timeout": "5s"}, "redis.timeout: addrs is required"},
		{"old clients level", map[string]any{"redis.clients.cache.addrs": "x"}, `"redis.clients"`},
		{"missing addrs", map[string]any{"redis.cache.db": 1}, "addrs is required"},
		{"db on cluster", map[string]any{"redis.cache.addrs": "a:1,b:1", "redis.cache.db": 2}, "db must be 0"},
		{"unknown key", map[string]any{"redis.cache.addrs": "a:1", "redis.cache.addr": "a:1"}, "addr"},
		{"negative pool", map[string]any{"redis.cache.addrs": "a:1", "redis.cache.pool_size": -1}, "pool_size"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := config.New(config.WithOverrides(tt.overrides))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(config.ReplaceCfg(c))
			m, _ := newTestManager(t)
			err = m.Init(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Init error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestInitFailureClosesCreatedClients(t *testing.T) {
	t.Parallel()
	m, f := newTestManager(t, WithConfig(clients("a", "b")))
	f.setDown(addr(1), true)

	err := m.Init(context.Background())
	if err == nil || !strings.Contains(err.Error(), `client "b": ping`) {
		t.Fatalf("Init error = %v, want ping failure of client b", err)
	}
	if _, err := m.Client("a"); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("Client after failed Init = %v, want ErrClientNotReady", err)
	}
	// newFakeRedis' cleanup waits for every connection: client a was closed.
}

func TestClientLifecycleErrors(t *testing.T) {
	t.Parallel()
	m, _ := newTestManager(t, WithConfig(clients("cache")))

	if _, err := m.Client("cache"); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("before Init: %v, want ErrClientNotReady", err)
	}
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Client("cache"); err != nil {
		t.Fatalf("after Init: %v", err)
	}
	if _, err := m.Client("sessions"); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("unknown name: %v, want ErrClientNotFound", err)
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Client("cache"); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("after Stop: %v, want ErrClientNotReady", err)
	}
}

func TestCheckReportsFailingClient(t *testing.T) {
	t.Parallel()
	m, f := newTestManager(t, WithConfig(clients("cache", "sessions")))
	if err := m.Check(context.Background()); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("Check before Init = %v, want ErrClientNotReady", err)
	}
	if err := m.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(context.Background()); err != nil {
		t.Fatalf("Check = %v, want nil", err)
	}

	f.setDown(addr(1), true)
	err := m.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), `client "sessions"`) || strings.Contains(err.Error(), `client "cache"`) {
		t.Fatalf("Check = %v, want only sessions failing", err)
	}
}

func TestOptionalManagerDegradesApp(t *testing.T) {
	t.Cleanup(ReplaceDefault(nil))

	if _, err := GetClient("cache"); !errors.Is(err, ErrManagerNotInstalled) {
		t.Fatalf("GetClient before install = %v, want ErrManagerNotInstalled", err)
	}
	m, err := InstallClientManager(WithConfig(clients("cache")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InstallClientManager(); !errors.Is(err, ErrManagerAlreadyInstalled) {
		t.Fatalf("second install = %v, want ErrManagerAlreadyInstalled", err)
	}
	f := newFakeRedis(t)
	m.dialer = f.dial

	a := app.Instance(app.WithName("orders"), app.WithDrainDelay(0))
	if err := a.RegisterOptional(m); err != nil {
		t.Fatal(err)
	}
	stop := chassistest.Start(t, a)
	if _, err := GetClient("cache"); err != nil {
		t.Fatalf("GetClient while running: %v", err)
	}
	f.setDown(addr(0), true)
	if r := a.Health(context.Background()); r.Status != health.StatusDegraded {
		t.Errorf("health with redis down = %s, want degraded", r.Status)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := GetClient("cache"); !errors.Is(err, ErrClientNotReady) {
		t.Fatalf("GetClient after shutdown = %v, want ErrClientNotReady", err)
	}
}
