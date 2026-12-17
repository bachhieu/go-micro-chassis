package auth

// UserFromClaims returns the user that the claims of an OpenID Connect token
// describe. client is the client ID whose Keycloak roles count, next to those of
// the realm.
func UserFromClaims(claims map[string]any, client string) *User {
	u := &User{
		Issuer:   text(claims, "iss"),
		ID:       text(claims, "sub"),
		Username: text(claims, "preferred_username"),
		Name:     text(claims, "name"),
		Picture:  text(claims, "picture"),
		Email:    text(claims, "email"),
		Roles:    KeycloakRoles(claims, client),
		Claims:   claims,
	}
	u.EmailVerified, _ = claims["email_verified"].(bool)
	return u
}

// KeycloakRoles returns the roles of the realm (realm_access.roles) and of the
// client (resource_access.<client>.roles). The roles of other clients are not for
// this service.
func KeycloakRoles(claims map[string]any, client string) []string {
	clients, _ := claims["resource_access"].(map[string]any)
	return append(roles(claims["realm_access"]), roles(clients[client])...)
}

func roles(access any) []string {
	m, _ := access.(map[string]any)
	list, _ := m["roles"].([]any)
	var names []string
	for _, v := range list {
		if name, ok := v.(string); ok {
			names = append(names, name)
		}
	}
	return names
}

func text(claims map[string]any, name string) string {
	s, _ := claims[name].(string)
	return s
}
