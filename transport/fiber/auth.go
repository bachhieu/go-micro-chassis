package fiberserver

import (
	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Authenticate lets only requests with a valid Authorization: Bearer token reach
// the next handlers, where auth.UserFrom(c.Context()) returns the user. The
// others get a 401; why is logged at debug.
//
//	api := r.Group("/orders", fiberserver.Authenticate(verifier))
func Authenticate(a auth.Authenticator) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx, err := auth.Authenticate(c.Context(), a, c.Get(fiber.HeaderAuthorization))
		if err != nil {
			logger.Debug(ctx, "request not authenticated", "err", err)
			c.Set(fiber.HeaderWWWAuthenticate, "Bearer")
			return err //nolint:wrapcheck // a contract.Error for ErrorHandler
		}
		c.SetContext(ctx)
		return c.Next() //nolint:wrapcheck // middleware passes the chain error through
	}
}

// RequireRole lets only users with one of the roles reach the next handlers. It
// goes after Authenticate. The others get a 403.
func RequireRole(roles ...string) fiber.Handler {
	return func(c fiber.Ctx) error {
		if err := auth.CheckRole(c.Context(), roles...); err != nil {
			return err //nolint:wrapcheck // a contract.Error for ErrorHandler
		}
		return c.Next() //nolint:wrapcheck // middleware passes the chain error through
	}
}
