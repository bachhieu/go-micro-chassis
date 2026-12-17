package fiberserver

import (
	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/app"
)

// Health answers the probes of Kubernetes from app.Instance and passes every
// other request on: /healthz (liveness), /startupz (startup) and /readyz
// (readiness) with 200 "ok" or 503 "unavailable". It does not tell which module
// fails, since clients reach this server: the admin server does.
func Health(c fiber.Ctx) error {
	if c.Method() != fiber.MethodGet && c.Method() != fiber.MethodHead {
		return c.Next() //nolint:wrapcheck // middleware passes the chain error through
	}
	switch c.Path() {
	case "/healthz":
		return probe(c, app.Instance().Live())
	case "/startupz":
		return probe(c, app.Instance().Started())
	case "/readyz":
		return probe(c, app.Instance().Ready())
	default:
		return c.Next() //nolint:wrapcheck // middleware passes the chain error through
	}
}

func probe(c fiber.Ctx, ok bool) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	if !ok {
		return c.Status(fiber.StatusServiceUnavailable).SendString("unavailable\n") //nolint:wrapcheck // handled by ErrorHandler
	}
	return c.SendString("ok\n") //nolint:wrapcheck // handled by ErrorHandler
}
