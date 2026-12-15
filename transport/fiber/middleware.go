package fiberserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/logger"
)

// RequestIDHeader is the header that carries the request ID.
const RequestIDHeader = "X-Request-ID"

type requestIDKey struct{}

// RequestIDFrom returns the request ID stored in ctx (c.Context()) by
// RequestID, or "".
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// RequestID keeps the X-Request-ID of the request, or makes a new one,
// stores it in the request context and sets it on the response.
func RequestID(c fiber.Ctx) error {
	id := c.Get(RequestIDHeader)
	if id == "" || len(id) > 128 {
		var b [16]byte
		_, _ = rand.Read(b[:])
		id = hex.EncodeToString(b[:])
	}
	c.Set(RequestIDHeader, id)
	c.SetContext(context.WithValue(c.Context(), requestIDKey{}, id))
	return c.Next() //nolint:wrapcheck // middleware passes the chain error through
}

// AccessLog logs one line per request: method, path, status, bytes,
// duration and request ID. It does not log headers, query or body. An
// error from the handler goes through the app's error handler first, so
// the logged status is the one sent.
func AccessLog(log logger.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		begin := time.Now()
		err := c.Next()
		if err != nil {
			if herr := c.App().Config().ErrorHandler(c, err); herr != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}
		status := c.Response().StatusCode()
		level := slog.LevelInfo
		if status >= fiber.StatusInternalServerError {
			level = slog.LevelError
		}
		ctx := c.Context()
		logAt(ctx, log, level, "http request",
			slog.String("method", c.Method()),
			slog.String("path", c.Path()),
			slog.Int("status", status),
			slog.Int("bytes", len(c.Response().Body())),
			slog.Duration("duration", time.Since(begin)),
			slog.String("request_id", RequestIDFrom(ctx)),
		)
		return nil
	}
}

// Recover turns a panic in the next handlers into a 500 and logs it with
// its stack. The stack is never sent to the client.
func Recover(log logger.Logger) fiber.Handler {
	return func(c fiber.Ctx) (err error) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			ctx := c.Context()
			log.Error(ctx, "http handler panic",
				"panic", rec,
				"stack", string(debug.Stack()),
				"request_id", RequestIDFrom(ctx),
			)
			err = fiber.ErrInternalServerError
		}()
		return c.Next()
	}
}

// logAt logs at info, or error when level is error or above.
func logAt(ctx context.Context, log logger.Logger, level slog.Level, msg string, attrs ...any) {
	if level >= slog.LevelError {
		log.Error(ctx, msg, attrs...)
		return
	}
	log.Info(ctx, msg, attrs...)
}
