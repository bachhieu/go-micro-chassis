package httpserver

import (
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/transport/cors"
)

// RequestIDHeader is the header that carries the request ID.
const RequestIDHeader = "X-Request-ID"

// RequestID keeps the X-Request-ID of the request, or makes a new one,
// stores it in the request context and sets it on the response. Records
// logged with that context carry it as request_id.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, id := contract.Ensure(r.Context(), r.Header.Get(RequestIDHeader))
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Route names the server span of the request ("POST /api/v1/orders/{id}") and
// sets http.route on it and on the http.server.* metrics, after the pattern of
// the http.ServeMux it wraps. The server wraps its handler with it already. A
// service whose middleware copies the request (WithContext, Clone) before a
// mux of its own wraps that mux too: the innermost route wins. Requests the mux
// does not match keep the route of the server, "/" behind the probes.
func Route(mux http.Handler) http.Handler { return otelhttp.RouteMiddleware(mux) }

// AccessLog logs one line per request: method, path, status, bytes,
// duration and request ID, for the requests log asks for. It does not log
// headers, query or body.
func AccessLog(next http.Handler, log contract.AccessLog) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		begin := time.Now()
		rw := &statusWriter{ResponseWriter: w}
		ctx := r.Context()
		defer func() {
			status := rw.status
			if status == 0 {
				status = http.StatusOK
			}
			log.Log(ctx, "http request", status >= http.StatusInternalServerError, time.Since(begin),
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", status),
				slog.Int("bytes", rw.bytes),
			)
		}()
		next.ServeHTTP(rw, r)
	})
}

// Recover turns a panic in next into a 500 response and logs it with its
// stack. The stack is never sent to the client. http.ErrAbortHandler is
// re-panicked, as net/http expects.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler { //nolint:errorlint // sentinel compared as net/http does
				panic(rec)
			}
			logger.Error(ctx, "http handler panic",
				"panic", rec,
				"stack", string(debug.Stack()),
				"request_id", contract.RequestIDFrom(ctx),
			)
			if sw, ok := w.(*statusWriter); !ok || sw.status == 0 {
				_ = write(w, http.StatusInternalServerError, contract.Fail(contract.ErrInternal))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// corsHeaders adds the headers of p and answers the preflight requests.
func corsHeaders(p *cors.Policy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		preflight := cors.IsPreflight(r.Method, r.Header.Get("Access-Control-Request-Method"))
		for name, value := range p.Headers(r.Header.Get("Origin"), preflight) {
			w.Header().Add(name, value)
		}
		if preflight {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// statusWriter records the status and size of a response.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += n
	return n, err //nolint:wrapcheck // io.Writer contract
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
