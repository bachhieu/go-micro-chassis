package fiberserver

import (
	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/app/health"
)

// readiness answers the health report as JSON.
func readiness(p health.Prober) fiber.Handler {
	return func(c fiber.Ctx) error {
		report := p.Health(c.Context())
		c.Set(fiber.HeaderCacheControl, "no-store")
		status := fiber.StatusOK
		if !report.Ready() {
			status = fiber.StatusServiceUnavailable
		}
		return c.Status(status).JSON(report)
	}
}

func probe(ok func() bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "no-store")
		if !ok() {
			return c.Status(fiber.StatusServiceUnavailable).SendString("unavailable\n")
		}
		return c.SendString("ok\n")
	}
}
