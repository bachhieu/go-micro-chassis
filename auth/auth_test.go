package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/bachhieu/go-micro-chassis/auth"
	"github.com/bachhieu/go-micro-chassis/contract"
)

// tokens is an Authenticator that knows the user of each token.
type tokens map[string]*auth.User

func (t tokens) Authenticate(_ context.Context, token string) (*auth.User, error) {
	if user, ok := t[token]; ok {
		return user, nil
	}
	return nil, contract.ErrUnauthorized
}

func TestAuthenticateReadsBearerToken(t *testing.T) {
	t.Parallel()
	known := tokens{"good": {ID: "42"}}
	for header, ok := range map[string]bool{
		"Bearer good": true, "bearer good": true, "Bearer  good": true,
		"": false, "good": false, "Bearer": false, "Bearer ": false, "Bearer bad": false, "Basic good": false,
	} {
		ctx, err := auth.Authenticate(context.Background(), known, header)
		user, found := auth.UserFrom(ctx)
		if ok && (err != nil || !found || user.ID != "42") {
			t.Errorf("%q: user = %v, %v", header, user, err)
		}
		if !ok && (!errors.Is(err, contract.ErrUnauthorized) || found) {
			t.Errorf("%q: user = %v, %v; want ErrUnauthorized", header, user, err)
		}
	}
}

func TestCheckRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if err := auth.CheckRole(ctx, "admin"); !errors.Is(err, contract.ErrUnauthorized) {
		t.Errorf("no user: %v, want ErrUnauthorized", err)
	}
	ctx = auth.WithUser(ctx, &auth.User{Roles: []string{"buyer"}})
	if err := auth.CheckRole(ctx, "admin", "buyer"); err != nil {
		t.Errorf("one of the roles: %v", err)
	}
	if err := auth.CheckRole(ctx, "admin"); !errors.Is(err, contract.ErrForbidden) {
		t.Errorf("another role: %v, want ErrForbidden", err)
	}
	if err := auth.CheckRole(ctx); !errors.Is(err, contract.ErrForbidden) {
		t.Errorf("no role listed: %v, want ErrForbidden", err)
	}
	if _, ok := auth.UserFrom(auth.WithUser(context.Background(), nil)); ok {
		t.Error("UserFrom found a nil user")
	}
}

func TestUserFromClaims(t *testing.T) {
	t.Parallel()
	var claims map[string]any
	err := json.Unmarshal([]byte(`{
		"iss": "https://sso/realms/shop", "sub": "42", "preferred_username": "an", "name": "An", "email": "an@example.com",
		"email_verified": true,
		"realm_access": {"roles": ["user", 7]},
		"resource_access": {"orders.api": {"roles": ["order-admin"]}, "account": {"roles": ["manage-account"]}}
	}`), &claims)
	if err != nil {
		t.Fatal(err)
	}
	u := auth.UserFromClaims(claims, "orders.api")
	if u.Issuer != "https://sso/realms/shop" || u.ID != "42" || u.Username != "an" || u.Name != "An" || u.Email != "an@example.com" || !u.EmailVerified {
		t.Errorf("user = %+v", u)
	}
	if !slices.Equal(u.Roles, []string{"user", "order-admin"}) {
		t.Errorf("roles = %v", u.Roles)
	}
	// Claims of other providers, or of the wrong type.
	for _, claims := range []map[string]any{nil, {"sub": 42, "email_verified": "true", "realm_access": "x", "resource_access": map[string]any{"orders.api": 1}}} {
		if u := auth.UserFromClaims(claims, "orders.api"); u.ID != "" || u.EmailVerified || len(u.Roles) != 0 {
			t.Errorf("user of %v = %+v", claims, u)
		}
	}
}
