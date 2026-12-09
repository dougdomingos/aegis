package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	aegiserrors "dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/service"
)

func TestAuthService_Login_WithValidCredentials_ReturnsVerifiableToken(t *testing.T) {
	authService, now := arrangeAuthServiceTest()

	output, err := authService.Login(context.Background(), schemas.LoginSchema{
		Username: "admin",
		Password: "correct-horse-battery",
	})

	if err != nil {
		t.Fatalf("Login() error = %v, want nil", err)
	}
	if !output.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Errorf("ExpiresAt = %v, want %v", output.ExpiresAt, now.Add(time.Hour))
	}
	if err := authService.Verify(output.Token); err != nil {
		t.Errorf("Verify() of the issued token error = %v, want nil", err)
	}
}

func TestAuthService_Login_WithWrongCredentials_ReturnsErrInvalidLogin(t *testing.T) {
	cases := map[string]struct {
		credentials schemas.LoginSchema
	}{
		"wrong username": {credentials: schemas.LoginSchema{Username: "root", Password: "correct-horse-battery"}},
		"wrong password": {credentials: schemas.LoginSchema{Username: "admin", Password: "wrong-password"}},
		"empty":          {credentials: schemas.LoginSchema{}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			authService, _ := arrangeAuthServiceTest()

			output, err := authService.Login(context.Background(), tc.credentials)

			if !errors.Is(err, aegiserrors.ErrInvalidLogin) {
				t.Errorf("Login() error = %v, want ErrInvalidLogin", err)
			}
			if output != nil {
				t.Errorf("Login() output = %+v, want nil", output)
			}
		})
	}
}

func TestAuthService_Verify_WithGarbageToken_ReturnsErrAdminTokenInvalid(t *testing.T) {
	authService, _ := arrangeAuthServiceTest()

	err := authService.Verify("not-a-token")

	if !errors.Is(err, aegiserrors.ErrAdminTokenInvalid) {
		t.Errorf("Verify() error = %v, want ErrAdminTokenInvalid", err)
	}
}

// arrangeAuthServiceTest builds an AuthService for the admin account
// admin/correct-horse-battery with a one-hour token lifetime and a fixed clock,
// and returns it with that clock's time.
func arrangeAuthServiceTest() (*service.AuthService, time.Time) {
	now := time.Unix(1_700_000_000, 0)
	clock := func() time.Time { return now }

	return service.NewAuthService("admin", []byte("correct-horse-battery"), "sign-secret", time.Hour, clock), now
}
