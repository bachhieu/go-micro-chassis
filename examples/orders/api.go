package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/bachhieu/go-micro-chassis/logger"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

// api is the HTTP handler of the orders API.
func api(s *store) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /orders", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.list())
	})

	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "id must be a number")
			return
		}
		o, err := s.get(id)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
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
		o, err := s.create(in.Item, in.Quantity)
		if errors.Is(err, errFull) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		logger.Default().Info(r.Context(), "order created", "id", o.ID, "request_id", httpserver.RequestIDFrom(r.Context()))
		writeJSON(w, http.StatusCreated, o)
	})

	mux.HandleFunc("DELETE /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.Atoi(r.PathValue("id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "id must be a number")
			return
		}
		if err := s.delete(id); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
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

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
