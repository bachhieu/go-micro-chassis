// Command examples serves an API and an admin server with health probes,
// calls them once, then stops as Ctrl+C would.
//
//	go run ./transport/http/examples
package main

import (
	"context"
	"io"
	"net/http"
	"time"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

var errOrderNotFound = contract.NotFound(404001, "order not found")

func main() {
	a := app.Instance(app.WithName("orders"))

	api := http.NewServeMux()
	api.Handle("GET /orders", httpserver.HandlerFunc(listOrders))
	api.Handle("GET /orders/{id}", httpserver.HandlerFunc(getOrder))
	main := httpserver.New(api, httpserver.WithName("http-main"), httpserver.WithAddr("127.0.0.1:0"))
	admin := httpserver.New(nil, httpserver.WithName("http-admin"), httpserver.WithAddr("127.0.0.1:0"),
		httpserver.WithHealthReport(a))

	// Stand-in for real clients and Ctrl+C so the example ends by itself.
	time.AfterFunc(300*time.Millisecond, func() {
		call("http://" + main.Addr() + "/orders")
		call("http://" + main.Addr() + "/orders/2")
		call("http://" + admin.Addr() + "/readyz")
		_ = a.Shutdown(context.Background())
	})

	logger.Default().Info(context.Background(), "serve returned", "err", chassis.New(a, transport.New(main), transport.New(admin)).Serve())
}

func listOrders(w http.ResponseWriter, _ *http.Request) error {
	return httpserver.OK(w, []map[string]int{{"id": 1}})
}

func getOrder(http.ResponseWriter, *http.Request) error { return errOrderNotFound }

func call(url string) {
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logger.Default().Error(context.Background(), "call", "url", url, "err", err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	logger.Default().Info(context.Background(), "call", "url", url, "status", resp.StatusCode, "body", string(body))
}
