package fiberserver

import (
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/cors"
)

// RequestIDHeader is the header that carries the request ID.
const RequestIDHeader = "X-Request-ID"

// RequestID keeps the X-Request-ID of the request, or makes a new one,
// stores it in the request context and sets it on the response. Records
// logged with c.Context() carry it as request_id.
func RequestID(c fiber.Ctx) error {
	// Fiber reuses the memory of the header for the next request, and the
	// context may outlive this one: keep a copy.
	ctx, id := contract.Ensure(c.Context(), strings.Clone(c.Get(RequestIDHeader)))
	c.Set(RequestIDHeader, id)
	c.SetContext(ctx)
	return c.Next() //nolint:wrapcheck // middleware passes the chain error through
}

// AccessLog logs one line per request: method, path, status, bytes,
// duration and request ID, for the requests log asks for. It does not log
// headers, query or body. An error from the handler goes through the app's
// error handler first, so the logged status is the one sent. bytes is -1 for
// a stream of unknown size.
func AccessLog(log contract.AccessLog) fiber.Handler {
	return func(c fiber.Ctx) error {
		begin := time.Now()
		err := c.Next()
		if err != nil {
			if herr := c.App().Config().ErrorHandler(c, err); herr != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}
		status := c.Response().StatusCode()
		ctx := c.Context()
		log.Log(ctx, "http request", status >= fiber.StatusInternalServerError, time.Since(begin),
			slog.String("method", c.Method()),
			slog.String("path", c.Path()),
			slog.Int("status", status),
			slog.Int("bytes", responseSize(c)),
		)
		return nil
	}
}

// responseSize returns the size of the body. It does not read a stream: that
// would hold the whole response back until the stream ends.
func responseSize(c fiber.Ctx) int {
	if c.Response().IsBodyStream() {
		return max(c.Response().Header.ContentLength(), -1)
	}
	return len(c.Response().Body())
}

// corsHeaders adds the headers of p and answers the preflight requests.
func corsHeaders(p *cors.Policy) fiber.Handler {
	return func(c fiber.Ctx) error {
		preflight := cors.IsPreflight(c.Method(), c.Get("Access-Control-Request-Method"))
		for name, value := range p.Headers(c.Get("Origin"), preflight) {
			c.Append(name, value)
		}
		if preflight {
			return c.SendStatus(fiber.StatusNoContent) //nolint:wrapcheck // handled by ErrorHandler
		}
		return c.Next() //nolint:wrapcheck // middleware passes the chain error through
	}
}

// Recover turns a panic in the next handlers into a 500 and logs it with
// its stack. The stack is never sent to the client.
func Recover(c fiber.Ctx) (err error) {
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		ctx := c.Context()
		logger.Error(ctx, "http handler panic",
			"panic", rec,
			"stack", string(debug.Stack()),
			"request_id", contract.RequestIDFrom(ctx),
		)
		err = fiber.ErrInternalServerError
	}()
	return c.Next() //nolint:wrapcheck // middleware passes the chain error through
}
