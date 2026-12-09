# Admin API authentication with a bearer token: design

Status: approved scope, to be implemented on `feat/issue-37-admin-auth` (stacked on `feat/issue-36-tls`). Origin: issue #37.

## Intent

The admin API has no authentication. Lab machines must reach port 8080 for their Sentinels, so any student can call it. A single `curl` to `DELETE /groups/{name}/policy` turns filtering off for a lab.

The developer wants the simplest protection for now: one admin account from configuration, a login that returns a JWT, and a middleware that rejects requests without a valid token. Robustness (users, roles, rate limiting, LDAP) comes later.

## Goals

- Every route except the public ones returns `401` without a valid bearer token.
- `POST /auth/login` checks one admin username and password from configuration and returns a JWT.
- Any valid token grants full access.

## Non-goals (developer decisions)

- No users table, no roles, no user management API.
- No rate limiting, no lockout.
- No separate signing secret: tokens are signed with `AEGIS_SESSION_SECRET`.
- No token revocation. Rotating `AEGIS_SESSION_SECRET` revokes every admin token and every Sentinel session.
- No change to the Sentinel routes or the gRPC server.

## Anti-goals

- The admin password and tokens are never logged.
- A Sentinel session token is never accepted as an admin token, and the reverse. The formats differ (2 segments vs a 3-segment JWT with a header), so each parser rejects the other's tokens. Tests pin this.

## Decisions (made with the developer)

1. One admin from env: `AEGIS_ADMIN_USERNAME`, `AEGIS_ADMIN_PASSWORD_FILE`.
2. No roles: a valid token is full access.
3. Public routes: `GET /health`, `GET /metrics`, `POST /auth/login`, and the three Sentinel routes. `/metrics` stays public so Prometheus is unchanged.
4. Same secret as the Sentinel sessions.
5. Branch stacked on `feat/issue-36-tls`, because a login without TLS sends the password in the clear.

## Approaches

| Approach | Trade-off | Outcome |
| --- | --- | --- |
| One admin from env + login + JWT | No users table; one shared credential | **Picked** |
| Users table + login | Per-person accounts; more code the developer doesn't need yet | Rejected |
| CLI that prints a token | No passwords; issuing a token needs shell access to the host | Rejected |

## Behavior

### Configuration (`internal/orchestrator/config`)

| Variable | Default | Meaning |
| --- | --- | --- |
| `AEGIS_ADMIN_USERNAME` | `admin` | Admin username. |
| `AEGIS_ADMIN_PASSWORD_FILE` | — (required) | File holding the admin password. One trailing `\n` or `\r\n` is trimmed. Empty after trimming is an error. |

- Missing variable: `AEGIS_ADMIN_PASSWORD_FILE is required`.
- The password is read at startup, like the lab key. Changing it needs a restart.
- Token lifetime reuses `AEGIS_SESSION_TTL` (default `24h`).

### Token

- JWT, HS256, standard library only. Header `{"alg":"HS256","typ":"JWT"}`.
- Claims: `sub` (the admin username), `iss` (`aegis-orchestrator`), `iat`, `exp`.
- Parsing rejects a malformed token, any `alg` other than `HS256`, a bad signature, a missing or past `exp`, and a wrong `iss`.

### `POST /auth/login`

- Body `{"username": "...", "password": "..."}`.
- Both compared with `subtle.ConstantTimeCompare`. Any mismatch → `401 invalid username or password`. Malformed body → `400`.
- Success → `200 {"token": "...", "expiresAt": "..."}`.

### Middleware (`internal/orchestrator/api/middleware`)

Mounted right after `Logger`:

1. If `r.Method` + `r.URL.Path` is in the public list, forward.
2. Otherwise read `Authorization: Bearer <token>` (scheme case-insensitive). Missing, or the token fails parsing → `401 authentication required` with `WWW-Authenticate: Bearer`.
3. Otherwise forward.

Public list: `GET /health`, `GET /metrics`, `POST /auth/login`, `POST /machines/authenticate/init`, `POST /machines/authenticate`, `POST /machines/heartbeat`.

## Layering

- `internal/orchestrator/auth/token.go`: `SignToken` and `ParseToken`, pure functions.
- `service.AuthService.Login`: credential check and token issue.
- `handler.AuthHandler`: the login route.
- `middleware.Authenticate`: token check.
- Wiring in `api.NewRuntime`.

## Testing

- Token: round trip; wrong secret, expired, `alg: none`, wrong `iss`, malformed → error. A Sentinel session token from `auth.SignSessionToken` fails `ParseToken`, and an admin JWT fails `auth.ParseSessionToken`.
- Config: default username, missing variable, empty file, trailing newline trimmed.
- Service: right credentials → token; wrong username or password → `ErrInvalidLogin`.
- Middleware:
  - public routes pass without a token;
  - protected routes without a token, or with an invalid one, get `401`;
  - a valid token passes;
  - a Sentinel session token gets `401`.
- Handler: status codes only.
- `router_test.go`: admin calls log in first. New checks: anonymous admin call → `401`; heartbeat not blocked.
- e2e: the harness logs in and sends the token. A new test checks that anonymous `DELETE /groups/{name}/policy` gets `401` while the Sentinel stays `CONNECTED`.

## Ops

- `.env.example`, `README.md`, `packaging/orchestrator/Dockerfile` comment block: the two new variables.
- `docs/setting-up-the-orchestrator.md`:
  - create `secrets/admin.password` and mount it read-only;
  - a "Log in" step with `curl`;
  - every admin `curl` sends `-H "Authorization: Bearer $TOKEN"`.
- `docs/setting-up-the-sentinels.md`: its `curl .../machines/` check sends the token.
- VM suite: `deploy.sh` writes the password file and the variable; the suite's admin API calls log in first.
- `make openapi` after adding `@securityDefinitions.apikey BearerAuth` and `@Security BearerAuth` on protected handlers.

## Left to the builder

- Error variable names, following `internal/common/errors`.
- Whether the token helpers take `[]byte` or `string` secrets (the session helpers take `string`).
