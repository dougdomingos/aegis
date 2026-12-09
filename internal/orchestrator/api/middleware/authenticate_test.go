package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	commonauth "dougdomingos.com/aegis/internal/common/auth"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/api/middleware"
	"dougdomingos.com/aegis/internal/orchestrator/service"
)

// ============================================================================
// Authenticate
// ============================================================================

func TestAuthenticate_PublicRoutes_PassWithoutToken(t *testing.T) {
	cases := map[string]struct {
		method string
		path   string
	}{
		"health":             {method: http.MethodGet, path: "/health"},
		"metrics":            {method: http.MethodGet, path: "/metrics"},
		"login":              {method: http.MethodPost, path: "/auth/login"},
		"authenticate init":  {method: http.MethodPost, path: "/machines/authenticate/init"},
		"authenticate":       {method: http.MethodPost, path: "/machines/authenticate"},
		"sentinel heartbeat": {method: http.MethodPost, path: "/machines/heartbeat"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			handler := arrangeAuthenticateTest()
			w := httptest.NewRecorder()

			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))

			if w.Code != http.StatusOK {
				t.Errorf("expected status %d, got %d", http.StatusOK, w.Code)
			}
		})
	}
}

func TestAuthenticate_PublicRouteVariants_Return401(t *testing.T) {
	cases := map[string]struct {
		method string
		path   string
	}{
		"trailing slash": {method: http.MethodPost, path: "/machines/heartbeat/"},
		"double slash":   {method: http.MethodGet, path: "//health"},
		"encoded path":   {method: http.MethodPost, path: "/machines/heartbea%74"},
		"post health":    {method: http.MethodPost, path: "/health"},
		"get login":      {method: http.MethodGet, path: "/auth/login"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			handler := arrangeAuthenticateTest()
			w := httptest.NewRecorder()

			handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))

			if w.Code != http.StatusUnauthorized {
				t.Errorf("expected status %d, got %d", http.StatusUnauthorized, w.Code)
			}
		})
	}
}

func TestAuthenticate_ProtectedRoute_WithoutValidToken_Returns401(t *testing.T) {
	sessionToken, _, err := commonauth.SignSessionToken(7, authTestSecret, time.Hour, time.Now())
	if err != nil {
		t.Fatalf("failed to sign a session token: %v", err)
	}

	cases := map[string]struct {
		authorization string
	}{
		"no header":     {authorization: ""},
		"basic scheme":  {authorization: "Basic x"},
		"empty bearer":  {authorization: "Bearer "},
		"garbage token": {authorization: "Bearer garbage"},
		"session token": {authorization: "Bearer " + sessionToken},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			handler := arrangeAuthenticateTest()
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodDelete, "/groups/lab/policy", nil)
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}

			handler.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Errorf("expected status %d, got %d", http.StatusUnauthorized, w.Code)
			}
			if got := w.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Errorf("expected WWW-Authenticate %q, got %q", "Bearer", got)
			}
		})
	}
}

func TestAuthenticate_ProtectedRoute_WithValidToken_Passes(t *testing.T) {
	cases := map[string]struct {
		scheme string
	}{
		"capitalized scheme": {scheme: "Bearer"},
		"lowercase scheme":   {scheme: "bearer"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			handler := arrangeAuthenticateTest()
			token := loginForTest(t)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodDelete, "/groups/lab/policy", nil)
			req.Header.Set("Authorization", tc.scheme+" "+token)

			handler.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Errorf("expected status %d, got %d", http.StatusOK, w.Code)
			}
		})
	}
}

// authTestSecret is the signing secret of the authenticate tests.
const authTestSecret = "sign-secret"

// newAuthTestService builds the AuthService the authenticate tests verify
// tokens with.
func newAuthTestService() *service.AuthService {
	return service.NewAuthService("admin", []byte("correct-horse-battery"), authTestSecret, time.Hour, time.Now)
}

// arrangeAuthenticateTest wraps a handler that always answers 200 with the
// Authenticate middleware.
func arrangeAuthenticateTest() http.Handler {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	return middleware.Authenticate(newAuthTestService())(next)
}

// loginForTest issues a valid admin token through the AuthService.
func loginForTest(t *testing.T) string {
	t.Helper()

	output, err := newAuthTestService().Login(t.Context(), schemas.LoginSchema{Username: "admin", Password: "correct-horse-battery"})
	if err != nil {
		t.Fatalf("failed to log in: %v", err)
	}

	return output.Token
}
