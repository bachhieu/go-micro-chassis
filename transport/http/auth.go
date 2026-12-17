package httpserver

import (
	"net/http"

	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/logger"
)

// Authenticate lets only requests with a valid Authorization: Bearer token reach
// next, where auth.UserFrom returns the user. The others get a 401; why is logged
// at debug.
//
//	mux.Handle("GET /orders/{id}", httpserver.Authenticate(httpserver.HandlerFunc(getOrder), verifier))
func Authenticate(next http.Handler, a auth.Authenticator) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, err := auth.Authenticate(r.Context(), a, r.Header.Get("Authorization"))
		if err != nil {
			logger.Debug(ctx, "request not authenticated", "err", err)
			w.Header().Set("WWW-Authenticate", "Bearer")
			Error(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireRole lets only users with one of the roles reach next. It goes inside
// Authenticate. The others get a 403.
func RequireRole(next http.Handler, roles ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := auth.CheckRole(r.Context(), roles...); err != nil {
			Error(w, r, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}
