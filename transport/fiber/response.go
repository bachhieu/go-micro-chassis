package fiberserver

import (
	"errors"

	"github.com/gofiber/fiber/v3"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// OK answers 200 with data.
func OK(c fiber.Ctx, data any) error {
	return c.Status(fiber.StatusOK).JSON(contract.OK(data)) //nolint:wrapcheck // handled by ErrorHandler
}

// Created answers 201 with data.
func Created(c fiber.Ctx, data any) error {
	return c.Status(fiber.StatusCreated).JSON(contract.OK(data)) //nolint:wrapcheck // handled by ErrorHandler
}

// OKPage answers 200 with one page of a list.
func OKPage(c fiber.Ctx, data any, page contract.Page) error {
	return c.Status(fiber.StatusOK).JSON(contract.OKPage(data, page)) //nolint:wrapcheck // handled by ErrorHandler
}

// OKCursor answers 200 with a part of a list; next is the cursor of the part
// after it, "" when there is none.
func OKCursor(c fiber.Ctx, data any, next string) error {
	return c.Status(fiber.StatusOK).JSON(contract.OKCursor(data, next)) //nolint:wrapcheck // handled by ErrorHandler
}

// PageRequest reads the query parameters page and page_size.
func PageRequest(c fiber.Ctx) (contract.PageRequest, error) {
	return contract.ParsePage(c.Query("page"), c.Query("page_size")) //nolint:wrapcheck // a contract.Error for the client
}

// CursorRequest reads the query parameters cursor and limit.
func CursorRequest(c fiber.Ctx) (contract.CursorRequest, error) {
	return contract.ParseCursor(c.Query("cursor"), c.Query("limit")) //nolint:wrapcheck // a contract.Error for the client
}

// ErrorHandler answers the error returned by a handler with the status, code
// and message of its contract.Error. A *fiber.Error, such as the 404 of an
// unknown route, keeps its status and message. For any other error the client
// only sees contract.ErrInternal. Errors of the server (5xx) are logged with
// their cause.
func ErrorHandler(c fiber.Ctx, err error) error {
	var ce *contract.Error
	var fe *fiber.Error
	if !errors.As(err, &ce) && errors.As(err, &fe) {
		if fe.Code >= fiber.StatusInternalServerError {
			logger.Error(c.Context(), "http request failed", "err", err)
		}
		return c.Status(fe.Code).JSON(contract.Response{Code: fe.Code * 1000, Message: fe.Message}) //nolint:wrapcheck // fiber answers it
	}
	e := contract.From(err)
	if e.Kind() >= contract.KindInternal {
		logger.Error(c.Context(), "http request failed", "err", err)
	}
	return c.Status(int(e.Kind())).JSON(contract.Fail(e)) //nolint:wrapcheck // fiber answers it
}
