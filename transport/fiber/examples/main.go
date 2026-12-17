// Command examples serves a Fiber API, calls it, then stops as Ctrl+C would.
// It listens on servers.fiber.addr of config.yaml.
//
//	go run ./transport/fiber/examples
package main

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport"
	fiberserver "github.com/bachhieu/go-micro-chassis/transport/fiber"
)

// baseURL matches servers.fiber.addr.
const baseURL = "http://localhost" + fiberserver.DefaultAddr

var errOrderNotFound = contract.NotFound(404001, "order not found")

type order struct {
	ID string `json:"id"`
}

func main() {
	a := app.Instance(app.WithName("orders"))
	srv := fiberserver.New(routes)

	// Stand-in for real clients and Ctrl+C so the example ends by itself.
	time.AfterFunc(300*time.Millisecond, func() {
		call(baseURL + "/orders")
		call(baseURL + "/orders/1")
		call(baseURL + "/orders/2")
		// _ = a.Shutdown(context.Background())
	})

	err := chassis.New(a, transport.New(srv)).Serve()
	logger.Info(context.Background(), "serve returned", "err", err)
}

func routes(r *fiber.App) {
	r.Get("/orders", listOrders)
	r.Get("/orders/:id", getOrder)
}

func listOrders(c fiber.Ctx) error {
	return fiberserver.OK(c, []order{{ID: "1"}})
}

func getOrder(c fiber.Ctx) error {
	if c.Params("id") != "1" {
		return errOrderNotFound
	}
	return fiberserver.OK(c, order{ID: "1"})
}

func call(url string) {
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logger.Error(context.Background(), "call", "url", url, "err", err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	logger.Info(context.Background(), "call", "url", url, "status", resp.StatusCode, "body", string(body))
}
