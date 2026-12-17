// Package auth is the convention for who calls a service. It knows no transport
// and no provider: auth/oidc checks the token of a request, auth/login lets a
// person log in with Keycloak, Google, Facebook or GitHub, and the transports
// put the User into the context of the request:
//
//	user, ok := auth.UserFrom(ctx)
//	if !ok || !user.HasRole("order-admin") {
//		return contract.ErrForbidden
//	}
package auth

import (
	"context"
	"slices"
	"strings"

	"github.com/bachhieu/go-micro-chassis/contract"
)

// User is a person, or a service, that a provider vouches for.
type User struct {
	// Issuer is the provider, such as https://sso.example.com/realms/shop, and ID
	// the user there. Only both together tell an account apart from all others.
	Issuer string `json:"issuer"`
	ID     string `json:"id"`

	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
	Picture  string `json:"picture,omitempty"` // a URL
	Email    string `json:"email,omitempty"`
	// EmailVerified is false when anyone could have entered this Email at the
	// provider: do not use it to find an existing account.
	EmailVerified bool `json:"email_verified"`

	// Roles are those of the realm and of the client in Keycloak.
	Roles []string `json:"roles,omitempty"`
	// Claims is everything that the provider said.
	Claims map[string]any `json:"-"`
}

// HasRole reports whether the user has one of the roles.
func (u *User) HasRole(roles ...string) bool {
	for _, role := range roles {
		if slices.Contains(u.Roles, role) {
			return true
		}
	}
	return false
}

// Authenticator finds out who sent a request.
type Authenticator interface {
	// Authenticate returns the user that token belongs to. The error is a
	// contract.ErrUnauthorized when the token is not valid.
	Authenticate(ctx context.Context, token string) (*User, error)
}

type userKey struct{}

// WithUser returns a context that carries user. The transports call it; a test
// of a handler can too.
func WithUser(ctx context.Context, user *User) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

// UserFrom returns the user that sent the request, and false when the route does
// not authenticate.
func UserFrom(ctx context.Context) (*User, bool) {
	user, ok := ctx.Value(userKey{}).(*User)
	return user, ok && user != nil
}

// CheckRole returns nil when the user in ctx has one of the roles,
// contract.ErrForbidden when they have none and contract.ErrUnauthorized when
// there is no user.
func CheckRole(ctx context.Context, roles ...string) error {
	user, ok := UserFrom(ctx)
	if !ok {
		return contract.ErrUnauthorized
	}
	if !user.HasRole(roles...) {
		return contract.ErrForbidden
	}
	return nil
}

// Authenticate returns ctx with the user of the header Authorization: Bearer
// <token>. It is what the middleware of a transport calls.
func Authenticate(ctx context.Context, a Authenticator, authorization string) (context.Context, error) {
	scheme, token, _ := strings.Cut(authorization, " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return ctx, contract.ErrUnauthorized
	}
	user, err := a.Authenticate(ctx, token)
	if err != nil {
		return ctx, err //nolint:wrapcheck // a contract.Error for the client
	}
	return WithUser(ctx, user), nil
}
