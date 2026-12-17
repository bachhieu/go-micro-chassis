package fiberserver

import (
	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/app/health"
)

// Health answers the probes of Kubernetes from app.Instance and passes every
// other request on: /healthz (liveness) and /startupz (startup) with 200 "ok"
// or 503, /readyz (readiness) with the health report as JSON, 200 or 503.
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
		return readiness(c, app.Instance().Health(c.Context()))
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

func readiness(c fiber.Ctx, report health.Report) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	status := fiber.StatusOK
	if !report.Ready() {
		status = fiber.StatusServiceUnavailable
	}
	return c.Status(status).JSON(report) //nolint:wrapcheck // handled by ErrorHandler
}
