// Command examples serves a Fiber API with health probes, calls it once,
// then stops as Ctrl+C would.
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
	fiberserver "github.com/bachhieu/go-micro-chassis/transport/fiber"
)

var errOrderNotFound = contract.NotFound(404001, "order not found")

func main() {
	a := app.Instance(app.WithName("orders"))
	srv := fiberserver.New(func(r *fiber.App) {
		r.Get("/orders", func(c fiber.Ctx) error { return fiberserver.OK(c, []fiber.Map{{"id": 1}}) })
		r.Get("/orders/:id", func(fiber.Ctx) error { return errOrderNotFound })
	}, fiberserver.WithAddr("127.0.0.1:0"), fiberserver.WithHealth(a))

	// Stand-in for real clients and Ctrl+C so the example ends by itself.
	time.AfterFunc(300*time.Millisecond, func() {
		call("http://" + srv.Addr() + "/orders")
		call("http://" + srv.Addr() + "/orders/2")
		call("http://" + srv.Addr() + "/readyz")
		_ = a.Shutdown(context.Background())
	})

	logger.Default().Info(context.Background(), "serve returned", "err", chassis.New(a, srv).Serve())
}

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
