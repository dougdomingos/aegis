package middleware

import (
	"net/http"
	"strings"

	"dougdomingos.com/aegis/internal/orchestrator/api/utils"
)

// TokenVerifier declares the token check the Authenticate middleware needs.
type TokenVerifier interface {
	Verify(token string) error
}

// publicRoutes lists the method and exact path of every route served without
// an admin token: the health and metrics probes, the admin login and the
// Sentinel routes, which carry their own authentication.
var publicRoutes = map[string]bool{
	http.MethodGet + " /health":                      true,
	http.MethodGet + " /metrics":                     true,
	http.MethodPost + " /auth/login":                 true,
	http.MethodPost + " /machines/authenticate/init": true,
	http.MethodPost + " /machines/authenticate":      true,
	http.MethodPost + " /machines/heartbeat":         true,
}

// Authenticate returns a middleware that forwards requests to public routes,
// and any other request only when it carries a bearer token the verifier
// accepts. Rejected requests get 401 with a WWW-Authenticate: Bearer header.
func Authenticate(verifier TokenVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// The escaped path is what chi routes on when the URL carries
			// encoded characters, so an encoded variant of a public path is
			// not treated as public.
			if publicRoutes[r.Method+" "+r.URL.EscapedPath()] {
				next.ServeHTTP(w, r)
				return
			}

			token, ok := bearerToken(r)
			if !ok || verifier.Verify(token) != nil {
				w.Header().Set("WWW-Authenticate", "Bearer")
				utils.EmitError(w, "authentication required", http.StatusUnauthorized)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// bearerToken extracts the token of an Authorization header that uses the
// Bearer scheme, matched case-insensitively.
func bearerToken(r *http.Request) (string, bool) {
	scheme, token, found := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}

	token = strings.TrimSpace(token)
	return token, token != ""
}
