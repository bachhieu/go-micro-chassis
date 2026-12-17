// Command chassis-demo is a service built on every part of the chassis, run
// by one config file (config.yaml, or the ConfigMap of its Helm chart):
//
//   - observability: traces and metrics to an OpenTelemetry collector
//     (SigNoz) over OTLP, Prometheus metrics on the admin server;
//   - sqldb: orders in PostgreSQL (required), schema checked at startup;
//   - redb: a read-through Redis cache (optional: the service runs
//     degraded without it);
//   - worker: the notifications pool sends the order confirmations;
//   - scheduler: the reports scheduler counts the orders every minute;
//   - an orders API that also answers the Kubernetes probes, and an admin
//     server with /metrics, /buildinfo and pprof.
//
// Secrets are references (${env:...}, ${file:...}) resolved at startup:
// locally main sets the environment for the make dev-up containers, in
// Kubernetes they are files of a Secret.
//
// Run it locally from the repo root:
//
//	make dev-up
//	go run ./examples/chassis-demo migrate up
//	go run ./examples/chassis-demo        # --config examples/chassis-demo/config.yaml
//
//	curl -X POST localhost:8080/orders -d '{"item":"cake","quantity":2}'
//	curl localhost:8080/orders/1
//	curl localhost:8080/readyz            # JSON health report
//	curl localhost:9090/metrics
//
// Traces go to the Jaeger of make dev-up: http://127.0.0.1:16686.
//
// With CHASSIS_EXAMPLE_SMOKE=1 (set by make examples) it runs the
// migrations, binds free ports, calls the API once and stops by itself; it
// only logs a warning when the database is not running.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/admin"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/redb"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/observability"
	"github.com/bachhieu/go-micro-chassis/scheduler"
	"github.com/bachhieu/go-micro-chassis/transport"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
	"github.com/bachhieu/go-micro-chassis/worker"
)

// version is set at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

//go:embed migrations/*.sql
var migrations embed.FS

// schemaVersion is the latest migration this code needs.
const schemaVersion = 1

// defaultConfig is the run manifest when --config is not given.
const defaultConfig = "examples/chassis-demo/config.yaml"

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
}

// run returns once the service has stopped; main exits after the deferred
// cleanup ran.
func run() error {
	flag.Parse() // --config is defined by the app package
	devDefaults()
	defer logger.Close()

	ctx := context.Background()
	log := logger.Default()
	smoke := os.Getenv("CHASSIS_EXAMPLE_SMOKE") == "1"

	if args := flag.Args(); len(args) > 0 && args[0] == "migrate" {
		if err := migrate(ctx, args[1:]); err != nil {
			log.Error(ctx, "migrate failed", "err", err)
			return err
		}
		return nil
	}
	if smoke { // a deploy runs the migrations as its own step (a Job)
		if err := migrate(ctx, []string{"up"}); err != nil {
			log.Warn(ctx, "smoke run skipped: start the databases with make dev-up", "err", err)
			return nil
		}
	}
	if err := serve(smoke); err != nil {
		log.Error(ctx, "service failed", "err", err)
		return err
	}
	return nil
}

// devDefaults points the ${env:...} references of config.yaml at the make
// dev-up containers when they are not set. In Kubernetes the config uses
// ${file:...} references to a Secret instead.
func devDefaults() {
	for name, value := range map[string]string{ //nolint:gosec // local credentials of compose.yaml
		"DEMO_DB_DSN":         "postgres://chassis:chassis@127.0.0.1:15432/orders?sslmode=disable",
		"DEMO_REDIS_PASSWORD": "chassis",
	} {
		if _, ok := os.LookupEnv(name); !ok {
			_ = os.Setenv(name, value)
		}
	}
}

func configPath() string {
	path := defaultConfig
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			path = f.Value.String()
		}
	})
	return path
}

// migrate runs "migrate up" or "migrate status" without starting the app.
func migrate(ctx context.Context, args []string) error {
	m := sqldb.NewManager() // no WithMinSchemaVersion: the schema may be old
	if err := m.Init(ctx); err != nil {
		return err
	}
	defer func() { _ = m.Stop(ctx) }()
	g, err := m.Migrator(dbClient, migrations)
	if err != nil {
		return err
	}
	log := logger.Default()
	cmd := "status"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "up":
		done, err := g.Up(ctx)
		log.Info(ctx, "migrate up", "applied", len(done))
		return err
	case "status":
		status, err := g.Status(ctx)
		for _, s := range status {
			log.Info(ctx, "migration", "migration_version", s.Version, "name", s.Name, "applied", s.Applied)
		}
		return err
	default:
		return errors.New("usage: chassis-demo migrate up|status")
	}
}

func serve(smoke bool) error {
	a := app.Instance(app.WithVersion(version)) // name, environment, ...: section app

	// The OpenTelemetry SDK first: every module after it reports to it.
	var obsOpts []observability.Option
	if smoke { // no collector in make examples
		obsOpts = append(obsOpts, observability.WithConfig(observability.DefaultConfig()))
	}
	obs := observability.New(obsOpts...)

	db, err := sqldb.InstallClientManager(sqldb.WithMinSchemaVersion(dbClient, schemaVersion))
	if err != nil {
		return err
	}
	cache, err := redb.InstallClientManager()
	if err != nil {
		return err
	}
	notifications := worker.New("notifications") // section workers.notifications

	cfg := storeConfig{CacheTTL: time.Minute}
	if err := config.UnmarshalKey("orders", &cfg); err != nil {
		return err
	}
	orders := &store{cfg: cfg, log: logger.Default()}

	reports := scheduler.New("reports") // section schedulers.reports
	if err := reports.Add("count-orders", "@every 1m", func(ctx context.Context) error {
		n, err := orders.count(ctx)
		if err != nil {
			return err
		}
		logger.Default().Info(ctx, "orders report", "orders", n)
		return nil
	}); err != nil {
		return err
	}

	// Init and Start run in this order, Stop in reverse, after the
	// transports: the pool drains before the database closes.
	if err := a.Register(obs, db); err != nil {
		return err
	}
	if err := a.RegisterOptional(cache); err != nil {
		return err
	}
	if err := a.Register(notifications, reports); err != nil {
		return err
	}

	// Section servers.api. It also answers the probes: the kubelet cannot
	// reach the admin server, which listens on loopback.
	apiOpts := []httpserver.Option{httpserver.WithName("api"), httpserver.WithHealth(a)}
	// Section servers.admin.
	adminOpts := []admin.Option{admin.WithHandler("GET /metrics", obs.Handler())}
	if smoke {
		apiOpts = append(apiOpts, httpserver.WithAddr("127.0.0.1:0"))
		adminOpts = append(adminOpts, admin.WithConfig(admin.Config{Addr: "127.0.0.1:0"}))
	}
	api := httpserver.New(api(orders, notifications), apiOpts...)
	adm := admin.New(a, adminOpts...)

	if smoke {
		go func() {
			select {
			case <-a.Running():
				demo(api.Addr(), adm.Addr())
			case <-a.Done():
			}
			_ = a.Shutdown(context.Background())
		}()
	}

	// The first transport is the main one: it starts last and stops first.
	return chassis.New(a, transport.New(api), transport.New(adm)).Serve()
}

// demo calls the API like the curl lines in the package comment.
func demo(apiAddr, adminAddr string) {
	api, adm := "http://"+apiAddr, "http://"+adminAddr
	created := call(http.MethodPost, api+"/orders", `{"item":"cake","quantity":2}`)
	var o Order
	_ = json.Unmarshal([]byte(created), &o)
	order := api + "/orders/" + strconv.FormatInt(o.ID, 10)
	call(http.MethodGet, order, "") // database, fills the cache
	call(http.MethodGet, order, "") // cache
	call(http.MethodDelete, order, "")
	call(http.MethodGet, api+"/readyz", "")
	call(http.MethodGet, adm+"/buildinfo", "")
}

func call(method, url, body string) string {
	req, _ := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logger.Default().Error(context.Background(), "call", "url", url, "err", err)
		return ""
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	logger.Default().Info(context.Background(), "demo call", "method", method, "url", url, "status", resp.StatusCode, "body", strings.TrimSpace(string(out)))
	return string(out)
}
