package fiberserver

import (
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/idempotency"
)

// idempotent runs the next handlers once per Idempotency-Key and answers the
// retries with the stored response, on the routes listed in the config; see
// package idempotency.
func idempotent(guard *idempotency.Guard) fiber.Handler {
	return func(c fiber.Ctx) error {
		route, ok := guard.Match(c.Method(), c.Path())
		if !ok {
			return c.Next() //nolint:wrapcheck // middleware passes the chain error through
		}
		ctx := c.Context()
		call, err := guard.Begin(ctx, route, idempotency.Request{
			Key:    c.Get(idempotency.Header),
			Method: c.Method(),
			Path:   c.Path(),
			Query:  string(c.Request().URI().QueryString()),
			Body:   c.Body(),
			Header: func(name string) string { return c.Get(name) },
		})
		if err != nil {
			return err //nolint:wrapcheck // a contract.Error for the client
		}
		if call == nil {
			return c.Next() //nolint:wrapcheck // middleware passes the chain error through
		}
		if call.Replay != nil {
			for name, values := range call.Replay.Header {
				c.Response().Header.Del(name)
				for _, v := range values {
					c.Response().Header.Add(name, v)
				}
			}
			c.Set(idempotency.ReplayedHeader, "true")
			return c.Status(call.Replay.Status).Send(call.Replay.Body) //nolint:wrapcheck // handled by ErrorHandler
		}

		defer call.Cancel(ctx)
		before := responseHeader(c)
		if err := c.Next(); err != nil {
			// The error handler makes the response, which is what gets stored.
			if err := c.App().Config().ErrorHandler(c, err); err != nil {
				return err //nolint:wrapcheck // handled by ErrorHandler
			}
		}
		call.Finish(ctx, idempotency.Response{
			Status: c.Response().StatusCode(),
			Header: idempotency.HandlerHeader(before, responseHeader(c)),
			Body:   c.Response().Body(),
		})
		return nil
	}
}

// responseHeader returns a copy of the response headers: Fiber reuses their
// memory.
func responseHeader(c fiber.Ctx) http.Header {
	h := http.Header{}
	for name, values := range c.GetRespHeaders() {
		for _, v := range values {
			h.Add(strings.Clone(name), strings.Clone(v))
		}
	}
	return h
}
