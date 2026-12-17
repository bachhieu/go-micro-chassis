package fiberserver

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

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
	whoami := func(c fiber.Ctx) error {
		user, _ := auth.UserFrom(c.Context())
		return OK(c, user.ID)
	}
	known := tokens{"an": "buyer", "binh": "admin"}
	_, url := start(t, nil, func(r *fiber.App) {
		r.Get("/me", Authenticate(known), whoami)
		r.Get("/admin", Authenticate(known), RequireRole("admin"), whoami)
		r.Get("/open", RequireRole("admin"), whoami) // Authenticate forgotten
	})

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
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url+tt.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", tt.authorization)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != tt.status || !strings.Contains(string(body), tt.body) {
			t.Errorf("%s with %q = %d %s (%v), want %d %s", tt.path, tt.authorization, resp.StatusCode, body, err, tt.status, tt.body)
		}
		if asks := resp.Header.Get("WWW-Authenticate") != ""; asks != (tt.status == 401 && tt.path != "/open") {
			t.Errorf("%s with %q: WWW-Authenticate sent = %v", tt.path, tt.authorization, asks)
		}
	}
}
