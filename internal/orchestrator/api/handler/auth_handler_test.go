package handler_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	authErrors "dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/api/handler"
	"github.com/go-chi/chi/v5"
)

func TestAuthHandler_Login_WithValidCredentials_ReturnsStatus200(t *testing.T) {
	mock := &mockAuthService{
		loginFn: func(_ context.Context, _ schemas.LoginSchema) (*schemas.LoginOutputSchema, error) {
			return &schemas.LoginOutputSchema{Token: "token", ExpiresAt: time.Now()}, nil
		},
	}

	rec := performRequest(t, setupAuthRouter(t, mock), http.MethodPost, "/auth/login", schemas.LoginSchema{Username: "admin", Password: "secret"})
	assertStatusCode(t, rec, http.StatusOK)
}

func TestAuthHandler_Login_WithWrongCredentials_ReturnsStatus401(t *testing.T) {
	mock := &mockAuthService{
		loginFn: func(_ context.Context, _ schemas.LoginSchema) (*schemas.LoginOutputSchema, error) {
			return nil, authErrors.ErrInvalidLogin
		},
	}

	rec := performRequest(t, setupAuthRouter(t, mock), http.MethodPost, "/auth/login", schemas.LoginSchema{Username: "admin", Password: "wrong"})
	assertStatusCode(t, rec, http.StatusUnauthorized)
}

func TestAuthHandler_Login_WithMalformedBody_ReturnsStatus400(t *testing.T) {
	mock := &mockAuthService{
		loginFn: func(_ context.Context, _ schemas.LoginSchema) (*schemas.LoginOutputSchema, error) {
			t.Fatal("expected the service not to be called for a malformed body")
			return nil, nil
		},
	}

	rec := performRequest(t, setupAuthRouter(t, mock), http.MethodPost, "/auth/login", "not-an-object")
	assertStatusCode(t, rec, http.StatusBadRequest)
}

// ============================================================================
// Helpers
// ============================================================================

// setupAuthRouter builds a router wired with an auth handler backed by the
// provided service mock.
func setupAuthRouter(t *testing.T, svc handler.AuthServiceInterface) *chi.Mux {
	t.Helper()

	r := chi.NewRouter()
	h := handler.NewAuthHandler(svc)
	h.RegisterRoutes(r)

	return r
}
