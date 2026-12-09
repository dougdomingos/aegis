package service

import (
	"context"
	"crypto/subtle"
	"fmt"
	"time"

	"dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/auth"
)

// AuthService checks the admin credentials and issues and verifies the bearer
// tokens of the admin API.
type AuthService struct {

	// username is the configured admin username.
	username []byte

	// password is the configured admin password.
	password []byte

	// secret signs and verifies the admin tokens.
	secret string

	// ttl is the lifetime of an issued token.
	ttl time.Duration

	// now returns the current time.
	now func() time.Time
}

// NewAuthService creates an AuthService for the admin account with the
// provided credentials, signing tokens with secret for ttl.
func NewAuthService(username string, password []byte, secret string, ttl time.Duration, now func() time.Time) *AuthService {
	return &AuthService{
		username: []byte(username),
		password: password,
		secret:   secret,
		ttl:      ttl,
		now:      now,
	}
}

// Login issues a bearer token when the credentials match the admin account,
// and returns errors.ErrInvalidLogin otherwise.
func (service *AuthService) Login(_ context.Context, payload schemas.LoginSchema) (*schemas.LoginOutputSchema, error) {
	usernameMatches := subtle.ConstantTimeCompare([]byte(payload.Username), service.username)
	passwordMatches := subtle.ConstantTimeCompare([]byte(payload.Password), service.password)
	if usernameMatches&passwordMatches != 1 {
		return nil, errors.ErrInvalidLogin
	}

	token, expiresAt, err := auth.SignToken(payload.Username, service.secret, service.ttl, service.now())
	if err != nil {
		return nil, fmt.Errorf("failed to issue admin token: %w", err)
	}

	return &schemas.LoginOutputSchema{Token: token, ExpiresAt: expiresAt}, nil
}

// Verify reports whether token is a valid, unexpired admin token. Every
// failure wraps errors.ErrAdminTokenInvalid.
func (service *AuthService) Verify(token string) error {
	_, err := auth.ParseToken(token, service.secret, service.now())
	return err
}
