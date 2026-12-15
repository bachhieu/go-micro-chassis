// Command orders is a small service built on the chassis: an in-memory
// store module, an orders API and an admin server with health probes.
//
// Run it and call it with curl:
//
//	go run ./examples/orders --config examples/orders/config.yaml
//
//	curl localhost:8090/orders
//	curl -X POST localhost:8090/orders -d '{"item":"cake","quantity":2}'
//	curl localhost:8090/orders/3
//	curl -X DELETE localhost:8090/orders/3
//	curl localhost:8090/panic
//	curl localhost:8091/readyz     # JSON health report
//	curl localhost:8091/startupz
//
// Stop it with Ctrl+C: the API drains first, then the admin server, then
// the store closes.
//
// With CHASSIS_EXAMPLE_SMOKE=1 (set by make examples) it binds free ports,
// calls the API once and stops by itself.
package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

const version = "1.0.0"

func main() {
	// Loads --config and the logger.
	a := app.New(app.WithName("orders"), app.WithVersion(version))

	orders := &store{}
	if err := a.Register(orders); err != nil {
		logger.Default().Error(context.Background(), "register", "err", err)
		os.Exit(1)
	}

	smoke := os.Getenv("CHASSIS_EXAMPLE_SMOKE") == "1"
	var apiOpts, adminOpts []httpserver.Option
	if smoke {
		apiOpts = append(apiOpts, httpserver.WithAddr("127.0.0.1:0"))
		adminOpts = append(adminOpts, httpserver.WithAddr("127.0.0.1:0"))
	}

	// Sections servers.http-main and servers.http-admin of the config set the addresses.
	main := httpserver.New(api(orders), append(apiOpts, httpserver.WithName("http-main"))...)
	admin := httpserver.New(nil, append(adminOpts, httpserver.WithName("http-admin"), httpserver.WithHealth(a))...)

	if smoke {
		time.AfterFunc(500*time.Millisecond, func() {
			demo(main.Addr(), admin.Addr())
			_ = a.Shutdown(context.Background())
		})
	}

	// The first transport is the main one: it starts last and stops first.
	if err := chassis.New(a, main, admin).Serve(); err != nil {
		logger.Default().Error(context.Background(), "service failed", "err", err)
		os.Exit(1)
	}
}

// demo calls the API like the curl lines in the package comment.
func demo(apiAddr, adminAddr string) {
	api, admin := "http://"+apiAddr, "http://"+adminAddr
	call(http.MethodGet, api+"/orders", "")
	call(http.MethodPost, api+"/orders", `{"item":"cake","quantity":2}`)
	call(http.MethodGet, api+"/orders/3", "")
	call(http.MethodDelete, api+"/orders/3", "")
	call(http.MethodGet, api+"/orders/3", "")
	call(http.MethodGet, api+"/panic", "")
	call(http.MethodGet, admin+"/readyz", "")
}

func call(method, url, body string) {
	req, _ := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logger.Default().Error(context.Background(), "call", "url", url, "err", err)
		return
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	logger.Default().Info(context.Background(), "demo call", "method", method, "url", url, "status", resp.StatusCode, "body", strings.TrimSpace(string(out)))
}
