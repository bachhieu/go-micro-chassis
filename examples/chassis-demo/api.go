package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/bachhieu/go-micro-chassis/database/sqldb"
	"github.com/bachhieu/go-micro-chassis/logger"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
	"github.com/bachhieu/go-micro-chassis/worker"
)

// api is the HTTP handler of the orders API. A created order is handed to
// the notifications pool, which sends the confirmation in the background.
func api(s *store, notifications *worker.Pool) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /orders", func(w http.ResponseWriter, r *http.Request) {
		orders, err := s.list(r.Context())
		if err != nil {
			writeStoreError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, orders)
	})

	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "id must be a number")
			return
		}
		o, err := s.get(r.Context(), id)
		if err != nil {
			writeStoreError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, o)
	})

	mux.HandleFunc("POST /orders", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Item     string `json:"item"`
			Quantity int    `json:"quantity"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Item == "" || in.Quantity < 1 {
			writeError(w, http.StatusBadRequest, `body must be {"item": "...", "quantity": >= 1}`)
			return
		}
		o, err := s.create(r.Context(), in.Item, in.Quantity)
		if err != nil {
			writeStoreError(w, r, err)
			return
		}
		logger.Default().Info(r.Context(), "order created", "id", o.ID, "request_id", httpserver.RequestIDFrom(r.Context()))
		// The task keeps the values of the request context (trace, request
		// ID) but not its cancellation: it runs after the response.
		if err := notifications.Submit(r.Context(), func(ctx context.Context) error {
			return notify(ctx, o)
		}); err != nil {
			logger.Default().Warn(r.Context(), "order confirmation not queued", "id", o.ID, "err", err)
		}
		writeJSON(w, http.StatusCreated, o)
	})

	mux.HandleFunc("DELETE /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "id must be a number")
			return
		}
		if err := s.delete(r.Context(), id); err != nil {
			writeStoreError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// Shows the recovery middleware: the client gets a 500, the log gets
	// the stack.
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) {
		panic("something went wrong")
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeStoreError answers a store failure: 404 for a missing order, 503
// while the database is not ready, else 500. The client never sees the
// cause; the log does.
func writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, sqldb.ErrClientNotReady):
		writeError(w, http.StatusServiceUnavailable, "service unavailable")
	default:
		logger.Default().Error(r.Context(), "store failed", "err", err, "request_id", httpserver.RequestIDFrom(r.Context()))
		writeError(w, http.StatusInternalServerError, "internal error")
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// notify stands for sending the order confirmation (email, push, ...).
func notify(ctx context.Context, o Order) error {
	logger.Default().Info(ctx, "order confirmation sent", "id", o.ID, "item", o.Item)
	return nil
}
