// Command examples serves an app with a database module and the mock
// transport, then stops it after a moment as Ctrl+C would.
//
//	go run ./examples/serve
package main

import (
	"context"
	"time"

	chassis "github.com/bachhieu/go-micro-chassis"
	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {

	a := app.Instance()
	if err := a.Register(); err != nil {
		logger.Default().Error(context.Background(), "register", "err", err)
		return
	}

	// Stand-in for Ctrl+C so the example ends by itself.
	time.AfterFunc(3000*time.Millisecond, func() { _ = a.Shutdown(context.Background()) })

	svc := chassis.New(a, &chassis.MockTransport{Label: "http"})
	logger.Default().Info(context.Background(), "serve returned", "err", svc.Serve())
}
