// Package hostedauth implements opt-in OIDC sign-in and a stateless encrypted
// session cookie for hosted Twisty. It writes nothing to disk or a database.
// It is separate from internal/auth, which holds the local CLI's credentials.
package hostedauth

import (
	"errors"
	"fmt"
)

// Identity is the provider-neutral result of a successful sign-in.
type Identity struct {
	Subject       string
	Email         string
	EmailVerified bool
}

// Provider describes one OIDC issuer. Everything issuer-specific lives here so
// the rest of the package never depends on a particular IdP.
type Provider struct {
	Name         string
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
	// MapClaims turns verified ID token claims into an Identity. Nil uses
	// StandardClaims.
	MapClaims func(claims map[string]any) (Identity, error)
}

// Google returns the Google provider.
func Google(clientID, clientSecret string) Provider {
	return Provider{
		Name:         "google",
		Issuer:       "https://accounts.google.com",
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Scopes:       []string{"openid", "email"},
	}
}

// StandardClaims maps the standard OIDC sub, email and email_verified claims.
func StandardClaims(claims map[string]any) (Identity, error) {
	sub, _ := claims["sub"].(string)
	if sub == "" {
		return Identity{}, errors.New("missing sub claim")
	}
	email, _ := claims["email"].(string)
	verified, _ := claims["email_verified"].(bool)
	return Identity{Subject: sub, Email: email, EmailVerified: verified}, nil
}

func (p Provider) mapClaims(claims map[string]any) (Identity, error) {
	if p.MapClaims != nil {
		return p.MapClaims(claims)
	}
	return StandardClaims(claims)
}

func (p Provider) validate() error {
	switch {
	case p.Issuer == "":
		return fmt.Errorf("provider issuer is required")
	case p.ClientID == "":
		return fmt.Errorf("provider client ID is required")
	case p.ClientSecret == "":
		return fmt.Errorf("provider client secret is required")
	}
	return nil
}
