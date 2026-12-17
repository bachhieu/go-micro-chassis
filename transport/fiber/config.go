package fiberserver

import (
	"time"

	"github.com/gofiber/fiber/v3"
)

// DefaultAddr is the listen address when the config section sets none.
const DefaultAddr = ":3000"

// DefaultConfig returns the settings used when the config section sets nothing.
func DefaultConfig() fiber.Config {
	return fiber.Config{
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
		BodyLimit:    4 << 20,
	}
}
