# Admin API Authentication Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Require a valid bearer JWT on every Orchestrator route except health, metrics, login and the Sentinel routes. The token is issued by `POST /auth/login` against one admin account taken from configuration.

**Architecture:**
- `internal/orchestrator/auth` signs and parses HS256 JWTs using `AEGIS_SESSION_SECRET`.
- `service.AuthService` checks the credentials and issues the token.
- `handler.AuthHandler` serves login.
- A default-deny `middleware.Authenticate` with a public allowlist protects everything else.

**Tech Stack:** Go 1.26 standard library, chi, swag.

**Spec:** `docs/superpowers/specs/2026-12-08-admin-auth-design.md`

## Global Constraints

- Branch `feat/issue-37-admin-auth`. **Never commit, stage or stash.**
- No new Go module dependency.
- Env vars:
  - `AEGIS_ADMIN_USERNAME`: default `admin`.
  - `AEGIS_ADMIN_PASSWORD_FILE`: required. One trailing `\n` or `\r\n` is trimmed. Empty after trimming is an error.
- Signing secret: `cfg.SessionSecret`. TTL: `cfg.SessionTTL`.
- JWT:
  - HS256 with `typ` `JWT`.
  - Claims: `sub` (username), `iss` = `aegis-orchestrator`, `iat`, `exp`.
  - Reject: any other `alg`, a bad signature, a missing or past `exp`, a wrong `iss`, a malformed token.
- Public allowlist (exact `r.Method` + `r.URL.Path`): `GET /health`, `GET /metrics`, `POST /auth/login`, `POST /machines/authenticate/init`, `POST /machines/authenticate`, `POST /machines/heartbeat`.
- Responses:
  - `401 authentication required` + `WWW-Authenticate: Bearer`.
  - Login failure: `401 invalid username or password`.
  - Login success: `200 {"token","expiresAt"}`.
- Never log the password or tokens.
- AGENTS.md:
  - Doc comment on every symbol, starting with its name.
  - External test packages, named `Test<Type>_<Method>_<Scenario>_<ExpectedResult>`, Arrange-Act-Assert, plain `t.Errorf`/`t.Fatalf`.
  - Helpers at the end of the file. Table tests as `map[string]struct{...}` + `t.Run`.
  - Handler tests: service mock, status codes only. Short swag annotations.
- Coverage gate 75%. Add `./internal/orchestrator/auth` to `TEST_PACKAGES`.

## Review Focus

1. **A Sentinel session token sent as an admin bearer token, and an admin JWT sent to `/machines/heartbeat`.** Expected: rejected both ways. Pinned in Tasks 1 and 3.
2. **Path variants of public routes** (`/machines/heartbeat/`, `//health`, `POST /health`). Expected: `401`, not public. Pinned in Task 3.
3. **A password file with a trailing CRLF.** Expected: the admin logs in with the password without the CRLF. Pinned in Task 2.
4. **A forged token with `alg: none`.** Expected: `401`. Pinned in Task 1.
5. **An expired token.** Expected: `401`. Pinned in Task 1.

---

### Task 1: JWT helpers `internal/orchestrator/auth`

**Files:**
- Create `internal/orchestrator/auth/token.go` and `token_test.go`.
- Add `ErrAdminTokenInvalid = errors.New("invalid admin token")` and `ErrInvalidLogin = errors.New("invalid username or password")` in `internal/common/errors/admin.go`.
- Modify `Makefile` (`TEST_PACKAGES`).

**Interfaces (produces):**
```go
func SignToken(subject, secret string, ttl time.Duration, now time.Time) (token string, expiresAt time.Time, err error)
func ParseToken(token, secret string, now time.Time) (subject string, err error) // every failure wraps errors.ErrAdminTokenInvalid
```

- [ ] **Step 1: Failing tests.**
  - `TestToken_SignThenParse_ReturnsSubject`.
  - `TestToken_Parse_InvalidTokens_ReturnErrAdminTokenInvalid`: table with:
    - wrong secret;
    - expired (`now == exp`);
    - `alg: none` with an empty signature;
    - `alg: HS512`;
    - wrong `iss`;
    - 2 segments;
    - non-base64 segment;
    - a Sentinel session token from `auth.SignSessionToken` (package `internal/common/auth`).

    Each asserts `errors.Is`.
  - `TestToken_AdminTokenAsSessionToken_IsRejected`: `commonauth.ParseSessionToken(adminJWT, secret, now)` returns an error.
- [ ] **Step 2:** Run `go test ./internal/orchestrator/auth/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Segments use `base64.RawURLEncoding`. The private claims struct is marshalled with `encoding/json`.
  - Verify with `hmac.Equal` over `header.payload` before reading claims. Check `alg == "HS256"`.
- [ ] **Step 4:** GREEN. Add the package to `TEST_PACKAGES`, then run `make tests` → PASS.
- [ ] **Step 5:** Stop for review.

---

### Task 2: Config

**Files:** Modify `internal/orchestrator/config/config.go` and `config_test.go`.

**Interfaces (produces):** `Config.AdminUsername string`, `Config.AdminPassword []byte`.

- [ ] **Step 1:** The existing `TestMain` also sets `AEGIS_ADMIN_PASSWORD_FILE` to a temp file holding a valid password (create it in `TestMain` and remove it on exit), so the old tests keep passing.
- [ ] **Step 2: Failing tests.**
  - `TestConfig_Load_WithoutAdminUsername_DefaultsToAdmin`.
  - `TestConfig_Load_WithoutAdminPasswordFile_ReturnsError` (`"AEGIS_ADMIN_PASSWORD_FILE is required"`).
  - `TestConfig_Load_WithInvalidAdminPasswordFile_ReturnsError`: table with a missing file, and a file containing only `"\n"`.
  - `TestConfig_Load_WithCRLFPasswordFile_TrimsLineEnding`: content `"s3cret-pass\r\n"` gives `AdminPassword == "s3cret-pass"`.
- [ ] **Step 3:** RED. **Step 4:** Implement, in the style of `parseLabKey`. **Step 5:** GREEN, and `go build ./...` still passes.
- [ ] **Step 6:** Stop for review.

---

### Task 3: Auth service and middleware

**Files:**
- Create `internal/orchestrator/service/auth_service.go` and `auth_service_test.go`.
- Create `internal/orchestrator/api/middleware/authenticate.go` and `authenticate_test.go`.
- Create `internal/common/schemas/auth.go`.

**Interfaces (produces):**
```go
// schemas
type LoginSchema struct { Username string `json:"username"`; Password string `json:"password"` }
type LoginOutputSchema struct { Token string `json:"token"`; ExpiresAt time.Time `json:"expiresAt"` }
// service
func NewAuthService(username string, password []byte, secret string, ttl time.Duration, now func() time.Time) *AuthService
func (s *AuthService) Login(ctx context.Context, p schemas.LoginSchema) (*schemas.LoginOutputSchema, error) // ErrInvalidLogin on any mismatch
func (s *AuthService) Verify(token string) error // wraps ErrAdminTokenInvalid
// middleware
type TokenVerifier interface { Verify(token string) error }
func Authenticate(verifier TokenVerifier) func(http.Handler) http.Handler
```
`Login` compares both the username and the password with `subtle.ConstantTimeCompare`, and evaluates both before deciding.

- [ ] **Step 1: Failing tests.**
  - Service, using an `arrangeAuthServiceTest` helper:
    - right credentials → token that `Verify` accepts, with `ExpiresAt = now + ttl`;
    - wrong username or wrong password (table) → `ErrInvalidLogin`;
    - `Verify` on a garbage token → error.
  - Middleware (real `AuthService` as verifier, next handler returns 200):
    - `TestAuthenticate_PublicRoutes_PassWithoutToken`: table of the 6 entries.
    - `TestAuthenticate_PublicRouteVariants_Return401`: `/machines/heartbeat/`, `//health`, `POST /health`, `GET /auth/login`.
    - `TestAuthenticate_ProtectedRoute_WithoutValidToken_Returns401`: table of no header, `Basic x`, `Bearer `, `Bearer garbage`, and a Sentinel session token. Also assert the `WWW-Authenticate: Bearer` header.
    - `TestAuthenticate_ProtectedRoute_WithValidToken_Passes`: table with the scheme written `Bearer` and `bearer`.
- [ ] **Step 2:** RED. **Step 3:** Implement. **Step 4:** GREEN.
- [ ] **Step 5:** Stop for review.

---

### Task 4: Login handler, wiring, OpenAPI

**Files:**
- Create `handler/auth_handler.go`, `auth_handler_test.go` and `mock_auth_service_test.go`.
- Modify `router.go`, `router_test.go`, and `cmd/orchestrator/main.go` (annotation only).
- Regenerate `collections/orchestrator/openapi.yml`.

**Interfaces:** `AuthServiceInterface{ Login(ctx, schemas.LoginSchema) (*schemas.LoginOutputSchema, error) }`. Route `POST /auth/login`: success → 200; `ErrInvalidLogin` → 401; bad body → 400.

- [ ] **Step 1: Failing handler test.** A status-code table for the three cases.
- [ ] **Step 2: Wiring** in `NewRuntime`:
  - `authService := service.NewAuthService(cfg.AdminUsername, cfg.AdminPassword, cfg.SessionSecret, cfg.SessionTTL, time.Now)`;
  - `router.Use(middleware.Authenticate(authService))` right after `Logger`;
  - register `handler.NewAuthHandler(authService)`.
- [ ] **Step 3: `router_test.go`.**
  - Set `cfg.AdminUsername` and `cfg.AdminPassword`.
  - Add a `loginAsAdmin(t, router) string` helper at the end of the file, and send the token on every admin call.
  - New tests: `TestNewRouter_AdminRouteWithoutToken_Returns401`, and `TestNewRouter_HeartbeatWithoutAdminToken_IsNotBlocked` (status ≠ 401 when the session token is valid; reuse the existing authenticate flow).
- [ ] **Step 4: Swag.**
  - `main.go`: `@securityDefinitions.apikey BearerAuth`, `@in header`, `@name Authorization`.
  - Add `@Security BearerAuth` to every protected handler method. Do not add it to health, metrics, login, or the three Sentinel routes.
  - Run `make openapi`.
- [ ] **Step 5:** Run `make tests`, `go build ./...` and `golangci-lint run ./...` → clean.
- [ ] **Step 6:** Stop for review.

---

### Task 5: e2e and VM suite

**Files:** `e2e/containers/harness_test.go`, a new `e2e/containers/auth_e2e_test.go`, `e2e/vm/scripts/deploy.sh`, and the VM-suite Go helpers that call the admin API.

- [ ] **Step 1: Harness.**
  - The Orchestrator env gets `AEGIS_ADMIN_PASSWORD_FILE=/etc/aegis/admin.password`, injected with `injectedFile` from a constant `adminPassword`.
  - After readiness: `f.adminToken = f.login(t)`.
  - Every admin call sends `Authorization: Bearer` + `f.adminToken`. That covers `doJSON`, `machines`, `importRegistry` and any other admin call found with grep.
  - `postHeartbeat` keeps the session token.
- [ ] **Step 2: New test** `TestAuthE2E_AnonymousRequest_CannotUnlinkPolicy`. One connected Sentinel with a linked policy. An anonymous `DELETE /groups/{name}/policy` → 401. The group is still linked, and the Sentinel is still `CONNECTED`.
- [ ] **Step 3: VM suite.**
  - `deploy.sh` writes `AEGIS_ADMIN_PASSWORD_FILE` and the file (generated with `openssl rand -base64 18`, mode 0600, owned by the service user).
  - The VM helpers log in once and send the token. Find them with `grep -rn 'http' e2e/vm --include=*.go`.
- [ ] **Step 4:** Run `go vet -tags e2e ./e2e/containers/...`, `go vet -tags vm ./e2e/vm/...` and `make e2e` → PASS (report the list). Run `make vm-test` only if the KVM lab is up. Otherwise say it was skipped.
- [ ] **Step 5:** Stop for review.

---

### Task 6: Docs

**Files:** `.env.example`, `README.md`, `packaging/orchestrator/Dockerfile` (comment block), `docs/setting-up-the-orchestrator.md`, `docs/setting-up-the-sentinels.md`.

- [ ] **Step 1:** In `.env.example`, `README.md` and the Dockerfile comment, add the two variables, and say tokens are signed with `AEGIS_SESSION_SECRET` and last `AEGIS_SESSION_TTL`.
- [ ] **Step 2: Orchestrator guide.**
  - Create `secrets/admin.password` (`openssl rand -base64 18`), with the same ownership note as `server.key`. Mount it `:ro,Z` and set `AEGIS_ADMIN_PASSWORD_FILE`.
  - Add a "Log in" step: a `curl` to `/auth/login`, then `TOKEN=...`.
  - Every admin `curl` gets `-H "Authorization: Bearer $TOKEN"`.
  - Note that rotating `AEGIS_SESSION_SECRET` logs out the admin and every Sentinel.
  - Troubleshooting rows for `AEGIS_ADMIN_PASSWORD_FILE is required` and `401 authentication required`.
- [ ] **Step 3: Sentinel guide.** The `/machines/` check gets the token header.
- [ ] **Step 4: Final verification.** Run `make tests`, `make coverage` (≥ 75%), `golangci-lint run ./...`, `go build ./...` and `make e2e`, and report the real output.
- [ ] **Step 5:** Stop for review. Commit or PR only when the developer asks.
