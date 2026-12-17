// Command orders is a small service built on the chassis: orders in
// PostgreSQL (database/sqldb, required), a Redis cache (database/redb,
// optional: the service runs degraded without it), an orders API and an
// admin server with health probes.
//
// Start the databases, run the migrations as a deploy would, then serve:
//
//	make dev-up
//	go run ./examples/orders migrate up
//	go run ./examples/orders            # --config examples/orders/config.yaml
//
//	curl localhost:8090/orders
//	curl -X POST localhost:8090/orders -d '{"item":"cake","quantity":2}'
//	curl localhost:8090/orders/1        # read through the cache
//	curl -X DELETE localhost:8090/orders/1
//	curl localhost:8090/panic
//	curl localhost:8091/readyz          # JSON health report
//	curl localhost:8091/startupz
//
// Serving fails at startup if the schema is older than schemaVersion. Stop
// it with Ctrl+C: the API drains first, then the admin server, then the
// cache and database clients close.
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
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/database/redb"
	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

const version = "1.1.0"

//go:embed migrations/*.sql
var migrations embed.FS

// schemaVersion is the latest migration this code needs.
const schemaVersion = 1

// defaultConfig is the run manifest when --config is not given.
const defaultConfig = "examples/orders/config.yaml"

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
	config.MustInit(config.WithFile(configPath()))
	logger.MustInit()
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
	if smoke { // a deploy runs the migrations as its own step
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

// devDefaults points the secret references of config.yaml at the make
// dev-up containers; a real deployment sets them (Kubernetes Secret, ...).
func devDefaults() {
	for name, value := range map[string]string{ //nolint:gosec // local credentials of compose.yaml
		"ORDERS_DB_DSN":         "postgres://chassis:chassis@127.0.0.1:15432/orders?sslmode=disable",
		"ORDERS_REDIS_PASSWORD": "chassis",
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
		return errors.New("usage: orders migrate up|status")
	}
}

func serve(smoke bool) error {
	a := app.Instance(app.WithName("orders"), app.WithVersion(version))

	db, err := sqldb.InstallClientManager(sqldb.WithMinSchemaVersion(dbClient, schemaVersion))
	if err != nil {
		return err
	}
	cache, err := redb.InstallClientManager()
	if err != nil {
		return err
	}
	// Infrastructure first: Init and Start run in this order, Stop in
	// reverse, after the transports.
	if err := a.Register(db); err != nil {
		return err
	}
	if err := a.RegisterOptional(cache); err != nil {
		return err
	}

	cfg := storeConfig{CacheTTL: time.Minute}
	if err := config.UnmarshalKey("orders", &cfg); err != nil {
		return err
	}
	orders := &store{cfg: cfg, log: logger.Default()}

	var apiOpts, adminOpts []httpserver.Option
	if smoke {
		apiOpts = append(apiOpts, httpserver.WithAddr("127.0.0.1:0"))
		adminOpts = append(adminOpts, httpserver.WithAddr("127.0.0.1:0"))
	}
	// Sections servers.http-main and servers.http-admin of the config set the addresses.
	main := httpserver.New(api(orders), append(apiOpts, httpserver.WithName("http-main"))...)
	admin := httpserver.New(nil, append(adminOpts, httpserver.WithName("http-admin"), httpserver.WithHealth(a))...)

	if smoke {
		go func() {
			select {
			case <-a.Running():
				demo(main.Addr(), admin.Addr())
			case <-a.Done():
			}
			_ = a.Shutdown(context.Background())
		}()
	}

	// The first transport is the main one: it starts last and stops first.
	return chassis.New(a, transport.New(main), transport.New(admin)).Serve()
}

// demo calls the API like the curl lines in the package comment.
func demo(apiAddr, adminAddr string) {
	api, admin := "http://"+apiAddr, "http://"+adminAddr
	call(http.MethodGet, api+"/orders", "")
	created := call(http.MethodPost, api+"/orders", `{"item":"cake","quantity":2}`)
	var o Order
	_ = json.Unmarshal([]byte(created), &o)
	order := api + "/orders/" + strconv.FormatInt(o.ID, 10)
	call(http.MethodGet, order, "") // database, fills the cache
	call(http.MethodGet, order, "") // cache
	call(http.MethodDelete, order, "")
	call(http.MethodGet, order, "") // 404: the delete cleared the cache
	call(http.MethodGet, api+"/panic", "")
	call(http.MethodGet, admin+"/readyz", "")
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
