package handler_test

import (
	"context"

	"dougdomingos.com/aegis/internal/common/schemas"
)

// ============================================================================
// Service mock
// ============================================================================

// mockAuthService provides an injectable implementation of
// handler.AuthServiceInterface for testing auth handler scenarios.
type mockAuthService struct {
	loginFn func(ctx context.Context, p schemas.LoginSchema) (*schemas.LoginOutputSchema, error)
}

func (m *mockAuthService) Login(ctx context.Context, p schemas.LoginSchema) (*schemas.LoginOutputSchema, error) {
	return m.loginFn(ctx, p)
}
