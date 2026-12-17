package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/contract"
)

// tokens is an auth.Authenticator that knows the role of each token.
type tokens map[string]string

func (t tokens) Authenticate(_ context.Context, token string) (*auth.User, error) {
	role, ok := t[token]
	if !ok {
		return nil, contract.ErrUnauthorized
	}
	return &auth.User{ID: token, Roles: []string{role}}, nil
}

func TestAuthenticateAndRequireRole(t *testing.T) {
	t.Parallel()
	whoami := HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		user, _ := auth.UserFrom(r.Context())
		return OK(w, user.ID)
	})
	known := tokens{"an": "buyer", "binh": "admin"}
	mux := http.NewServeMux()
	mux.Handle("/me", Authenticate(whoami, known))
	mux.Handle("/admin", Authenticate(RequireRole(whoami, "admin"), known))
	mux.Handle("/open", RequireRole(whoami, "admin")) // Authenticate forgotten

	for _, tt := range []struct {
		path, authorization string
		status              int
		body                string
	}{
		{"/me", "Bearer an", 200, `"data":"an"`},
		{"/me", "", 401, `"code":401000`},
		{"/me", "Bearer x", 401, `"code":401000`},
		{"/admin", "Bearer binh", 200, `"data":"binh"`},
		{"/admin", "Bearer an", 403, `"code":403000`},
		{"/open", "Bearer binh", 401, `"code":401000`},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.path, nil)
		r.Header.Set("Authorization", tt.authorization)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.body) {
			t.Errorf("%s with %q = %d %s, want %d %s", tt.path, tt.authorization, w.Code, w.Body, tt.status, tt.body)
		}
		if asks := w.Header().Get("WWW-Authenticate") != ""; asks != (tt.status == 401 && tt.path != "/open") {
			t.Errorf("%s with %q: WWW-Authenticate sent = %v", tt.path, tt.authorization, asks)
		}
	}
}
