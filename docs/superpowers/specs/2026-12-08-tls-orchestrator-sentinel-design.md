# TLS on the REST and gRPC channels: design

Status: approved scope, to be implemented on `feat/issue-36-tls`. Origin: issue #36.

## Intent

The Orchestrator serves REST with `srv.ListenAndServe()` and gRPC without credentials. The Sentinel dials gRPC with `insecure.NewCredentials()`. Anyone listening on the lab network can read the session token in the REST authentication response. With it, they can open the propagation stream, send fake ACKs or forge heartbeats until the token expires. The Sentinel does not verify who it talks to, so a host posing as the Orchestrator could push a policy that allows everything.

Both channels get server-side TLS. The Orchestrator presents one X.509 certificate. Each Sentinel verifies it against a CA file shipped in the lab image. TLS on gRPC alone is not enough, because the token that authorizes the stream is issued over REST.

## Goals

- REST and gRPC are served over TLS with the same certificate.
- The Sentinel trusts only the configured CA and rejects an untrusted certificate or one whose name does not match.
- TLS is on by default on both sides. Plaintext requires an explicit opt-out.
- A full propagation cycle (connect, bundle, ACK, change, revocation) runs over TLS in the containers e2e suite.
- The session token never travels on a plaintext channel unless an operator opts out on purpose.

## Non-goals

- No mTLS or per-Sentinel certificates. Machine identity stays the lab key plus the session token.
- No certificate rotation or automatic renewal.
- No TLS termination in a reverse proxy.
- No change to `proto/propagation.proto`, the session token format, the HTTP routes, or the sequence, epoch and audit model.
- No real certificates in the VM suite (`e2e/vm`). It opts out of TLS. A follow-up issue covers it.

## Anti-goals

- A misconfigured deployment must never fall back to plaintext silently. A missing or unreadable cert, key or CA is a startup error unless the operator opted out.
- The Sentinel must never skip verification (`InsecureSkipVerify` is never set).
- REST and gRPC must never use different TLS settings on the Orchestrator.

## Decisions (made with the developer)

1. **TLS required by default, explicit opt-out.** Orchestrator: `AEGIS_TLS_REQUIRED=false`. Sentinel: `"allow_insecure": "true"`. This is a breaking change for current deployments: they must add certificates or opt out.
2. **Scope: code, containers e2e, setup docs.** The VM suite opts out to keep working.
3. **Files are loaded in each binary's config layer**, as the lab key is today. `Load()` returns a ready `*tls.Config`; bad files fail at startup.
4. **Certificate generation lives outside the Orchestrator.** No `gen-tls` subcommand in the binary or the image. A `make tls-certs` target runs openssl on the admin's machine, and the setup guide documents the same steps for admins who run openssl by hand or use an existing PKI.

## Approaches

| Approach | Trade-off | Outcome |
| --- | --- | --- |
| Config layer loads the files and builds one `*tls.Config` per binary | Fails fast in `Load()`; one source of truth for REST and gRPC; mirrors lab-key loading | **Picked** |
| Load at call sites (`ListenAndServeTLS(cert, key)`, `credentials.NewServerTLSFromFile`) | Least code, as the issue sketched; files read twice, channels can drift, errors only at serve time | Rejected |
| Shared `internal/common/tlsutil` package | Reusable helpers for both binaries; an extra package, tests and `TEST_PACKAGES` entry for little logic | Rejected |

Certificate generation:

| Approach | Trade-off | Outcome |
| --- | --- | --- |
| `make tls-certs` (openssl on the host) + documented commands | Nothing added to the Orchestrator; needs openssl on the admin's machine | **Picked** |
| `gen-tls` subcommand in the Orchestrator binary, run with `docker run` | No host tools needed; puts PKI tooling into the production binary and image | Rejected by the developer |
| Orchestrator self-signs on first boot | Zero setup; the CA exists only after boot, so Sentinels would trust it on first use, reopening the MITM gap | Rejected |

## Behavior

### Orchestrator

New environment variables, read by `internal/orchestrator/config.Load()`:

| Variable | Default | Meaning |
| --- | --- | --- |
| `AEGIS_TLS_CERT` | — | Path to the PEM server certificate (chain allowed). |
| `AEGIS_TLS_KEY` | — | Path to the PEM private key. |
| `AEGIS_TLS_REQUIRED` | `true` | When `true`, cert and key are mandatory. |

Rules:

- `AEGIS_TLS_REQUIRED=true` and either path empty: error `AEGIS_TLS_CERT is required` (or `_KEY`).
- Both paths set: `tls.LoadX509KeyPair`. A failure returns `invalid AEGIS_TLS_CERT value ...`. Applies whatever `AEGIS_TLS_REQUIRED` says.
- Only one path set: error, whatever `AEGIS_TLS_REQUIRED` says.
- `AEGIS_TLS_REQUIRED=false` and both paths empty: `Config.TLS` is nil and both servers run plaintext. `main` logs a warning.
- The resulting `tls.Config` has `MinVersion: tls.VersionTLS12`.

`cmd/orchestrator/main.go`:

- REST: `srv.TLSConfig = cfg.TLS` and `srv.ListenAndServeTLS("", "")` when TLS is on, `srv.ListenAndServe()` otherwise.
- gRPC: `grpc.Creds(credentials.NewTLS(cfg.TLS))` is added to `grpc.NewServer` options when TLS is on.
- Shutdown is unchanged.

### Sentinel

New keys in the JSON config (added to `document`, since it uses `DisallowUnknownFields`):

| Key | Default | Meaning |
| --- | --- | --- |
| `tls_ca_path` | — | PEM bundle of CAs (or the server certificate itself) trusted for the Orchestrator. |
| `tls_server_name` | — | Optional. Overrides the name checked against the certificate SAN. |
| `allow_insecure` | `"false"` | String boolean, like `filtering_enabled`. Allows an `http://` `orchestrator_url`. |

Rules:

- `orchestrator_url` scheme `https`: `tls_ca_path` is required. The pool is built with `x509.NewCertPool().AppendCertsFromPEM`. A file with no certificate is an error. `Config.TLS` holds `RootCAs`, `ServerName` (when set) and `MinVersion: tls.VersionTLS12`.
- Scheme `http` and `allow_insecure` false: error `orchestrator_url must use https unless allow_insecure is true`.
- Scheme `http` and `allow_insecure` true: `Config.TLS` is nil. The REST and gRPC channels both run plaintext. `tls_ca_path` is ignored.
- One `tls.Config` covers both channels, so the certificate SAN must hold the host of `orchestrator_url` and of `propagation_address`. These are the same host by default.

`internal/sentinel/client.New` gains a `tlsConfig *tls.Config` parameter:

- Non-nil: `transport.TLSClientConfig = tlsConfig.Clone()` for REST, and `grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig.Clone()))` for gRPC.
- Nil: today's behavior (`insecure.NewCredentials()`).

`cmd/sentinel/main.go` passes `cfg.TLS`.

## Testing

- Test certificates are generated in Go with `crypto/x509` (a CA plus a server certificate with IP SANs). They are written to `t.TempDir()`. No certificate is committed, so none can expire in the repo.
- The generation code lives in `internal/common/tlstest`, a test-support package shared by the config, client and e2e tests. Test files import it instead of each building certificates. It is not in `TEST_PACKAGES`, since it has no tests of its own.
- Orchestrator config: valid pair; required without paths; unreadable or mismatched pair; opt-out without paths; only one path set.
- Sentinel config: `https` with CA; `http` rejected without `allow_insecure`; `http` accepted with it; `https` without CA; CA file with no PEM; `tls_server_name` applied.
- Sentinel client: one TLS handshake test per channel (REST and gRPC). Negative tests per channel: untrusted CA, and a name not in the SAN.
- The `bufconn` tests in `internal/orchestrator/api/grpcserver` stay plaintext.
- Containers e2e (`e2e/containers/harness_test.go`):
  - `TestMain` generates a CA and a server certificate with SAN IP `172.30.0.10`.
  - The Orchestrator container gets the cert and key through `injectedFile` and `AEGIS_TLS_CERT` / `AEGIS_TLS_KEY`.
  - Sentinel containers get the CA and use `https://172.30.0.10:8080`.
  - The readiness wait and the host-side `doJSON` client use HTTPS and trust the test CA.
  - The existing propagation tests cover the full cycle over TLS.
  - A new negative test starts a Sentinel trusting a different CA and asserts that it never authenticates.

## Ops

### Generating certificates: `make tls-certs`

New Makefile target. It needs `openssl` on the host and nothing from the Orchestrator image.

| Variable | Default | Meaning |
| --- | --- | --- |
| `TLS_SAN` | — (required) | openssl `subjectAltName` list, e.g. `IP:10.0.0.5,DNS:aegis.lab.local`. Every host the Sentinels dial (`orchestrator_url`, `propagation_address`). |
| `TLS_OUT` | `secrets/tls` | Output directory. |
| `TLS_DAYS` | `825` | Server certificate validity. The CA gets 3650 days. |

Behavior:

- Fails with a usage message when `TLS_SAN` is empty.
- If `$(TLS_OUT)/ca.pem` and `ca.key` do not exist, creates the lab CA (ECDSA P-256). If they exist, reuses them. This makes the target the re-issue path when the Orchestrator's address changes: Sentinels keep trusting the same `ca.pem` and the lab image is not rebuilt.
- Always writes a new `server.pem` / `server.key` signed by the CA, with the given SANs, `extendedKeyUsage=serverAuth`.
- Permissions: `ca.key` 0600, `server.key` 0640, certificates 0644.
- `secrets/` is added to `.gitignore`, so the default output can never be committed.

Files and where they go:

| File | Destination |
| --- | --- |
| `ca.pem` | Each Sentinel (lab image), `tls_ca_path`. |
| `ca.key` | Offline backup only. Never mounted into a container: whoever holds it can impersonate the Orchestrator. |
| `server.pem`, `server.key` | Orchestrator container, read-only mounts, `AEGIS_TLS_CERT` / `AEGIS_TLS_KEY`. |

The container runs as the non-root `aegis` user, so the guide tells the admin to make `server.key` readable by that user ID (`chown` to it, keeping 0640), rather than `chmod 644` as done for the lab key.

### Prometheus and the health check

TLS changes two things in the Compose setup of the Orchestrator guide:

- The container health check runs `wget --no-check-certificate` against `https://127.0.0.1:8080/health`. It is a liveness probe only, and the busybox `wget` in the image cannot load a CA file.
- The Prometheus job gets `scheme: https` and `tls_config` with `ca_file: /etc/prometheus/ca.pem`. The scrape host is the Compose service name `orchestrator`, which is not in the certificate SAN, so `server_name` is set to a SAN the admin generated. `ca.pem` is mounted read-only into the `prometheus` service.

### Docs and examples

- `.env.example`, `examples/sentinel.config.json` and `packaging/sentinel/sentinel.example.json` document the new fields.
- `docs/setting-up-the-orchestrator.md` gets a certificate step beside the lab-key step: `make tls-certs TLS_SAN=...`, the equivalent raw openssl commands, the Compose volume and environment lines, the `server.key` ownership note, re-issuing, and the opt-out. `docs/setting-up-the-sentinels.md` covers placing `ca.pem`, `tls_ca_path`, `tls_server_name` and `allow_insecure`.
- The VM suite sets `AEGIS_TLS_REQUIRED=false` in `e2e/vm/scripts/deploy.sh` and `"allow_insecure": "true"` in `e2e/vm/templates/sentinel.config.json`.

## Left to the builder

- Exact error wording, following the existing `invalid %s value %q: ...` and `%s is required` formats.
- How the e2e harness passes the CA to the host-side HTTP client and to `wait.ForHTTP` (for example `WithTLS(true, cfg)`).
- Wording of the plaintext warning log line.
