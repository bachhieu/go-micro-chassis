// Command examples runs an App with the observability module and a worker
// pool, then prints the chassis metrics as Prometheus would scrape them.
//
// In a service, serve the handler on the admin server:
//
//	err := chassis.New(a, transport.New(api), transport.New(admin.New(a, admin.WithHandler("GET /metrics", obs.Handler())))).Serve()
//
//	go run ./observability/examples
package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/observability"
	"github.com/bachhieu/go-micro-chassis/worker"
)

func main() {
	obs := observability.New()
	pool := worker.New("emails", worker.WithConfig(worker.Config{Size: 2, QueueSize: 10, Drain: true}))
	a := app.Instance(app.WithName("mailer"))
	_ = a.Register(obs, pool) // observability first: the others report to it

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	<-a.Running()

	sent := make(chan struct{}, 3)
	for range 3 {
		_ = pool.Submit(ctx, func(context.Context) error { sent <- struct{}{}; return nil })
	}
	for range 3 {
		<-sent
	}

	// What GET /metrics answers; only the chassis lines.
	rec := httptest.NewRecorder()
	obs.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/metrics", nil))
	sc := bufio.NewScanner(rec.Body)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "chassis_module_up") || strings.HasPrefix(line, "chassis_worker_tasks_total") {
			fmt.Println(line)
		}
	}

	cancel()
	if err := <-done; err != nil {
		fmt.Println("run:", err)
	}
}
