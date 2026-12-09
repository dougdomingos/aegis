# TLS on REST and gRPC Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Serve the Orchestrator's REST API and gRPC propagation server over server-side TLS, and make the Sentinel verify the Orchestrator against a configured CA, with TLS on by default and an explicit opt-out.

**Architecture:** Each binary's config layer loads its files and returns a ready `*tls.Config` (`nil` = plaintext). The Orchestrator shares one `*tls.Config` between `http.Server` and `grpc.NewServer`. The Sentinel shares one between its HTTP transport and its gRPC credentials. Certificates are generated outside the binaries: `make tls-certs` (openssl) for operators, and a Go test-support package for tests.

**Tech Stack:** Go 1.26 standard library (`crypto/tls`, `crypto/x509`, `crypto/ecdsa`), `google.golang.org/grpc/credentials`, testcontainers-go, openssl ≥ 3.0 (Makefile target only).

**Spec:** `docs/superpowers/specs/2026-12-08-tls-orchestrator-sentinel-design.md`

## Global Constraints

- Branch `feat/issue-36-tls` (already created from `develop`). **Never commit unless the developer asks.** Each task ends at "stop for review".
- No new Go module dependency. `crypto/*` from the standard library and `google.golang.org/grpc/credentials` (already in the grpc module) only.
- `MinVersion: tls.VersionTLS12` on every `tls.Config`. `InsecureSkipVerify` is never set outside test code, and not in test code either.
- Orchestrator env: `AEGIS_TLS_CERT`, `AEGIS_TLS_KEY`, `AEGIS_TLS_REQUIRED` (default `true`).
- Sentinel JSON keys: `tls_ca_path`, `tls_server_name`, `allow_insecure` (string boolean, default `"false"`).
- Error formats follow the packages: Orchestrator `"%s is required"` / `"invalid %s value %q: %w"`; Sentinel `"<key> is required"` / `"invalid <key>: %w"`.
- No change to `proto/propagation.proto`, HTTP routes, the session token or the propagation model. No `make openapi` needed.
- AGENTS.md: every new symbol gets a doc comment starting with its name; tests are external packages (`config_test`, `client_test`), named `Test<Type>_<Method>_<Scenario>_<ExpectedResult>`, Arrange-Act-Assert, plain `t.Errorf`/`t.Fatalf`, helpers at end of file, table-driven for several validations of one scenario.
- Coverage gate 75% (`make coverage`).

## Review Focus

1. **`ca.pem` present, `ca.key` absent (kept offline as the guide says) when running `make tls-certs` again.** Expected: the target fails with a message saying to restore `ca.key`. It must not silently create a new CA, which would orphan every Sentinel. Pinned in Task 7, step 3.
2. **Prometheus in the documented Compose stack scrapes `orchestrator:8080` over plain HTTP.** With TLS on, that scrape breaks, and `orchestrator` is not in the SAN. Expected: the guide's Prometheus job uses `scheme: https` with `tls_config.ca_file` and `server_name`. Same for the `wget` healthcheck. Pinned in Task 8.
3. **Host-side e2e clients reach the Orchestrator through a mapped port on `localhost`, not `172.30.0.10`.** Expected: verification still passes because the client sets `ServerName: orchestratorIP` (Go checks IP SANs when `ServerName` is an IP). Pinned in Task 6.
4. **Existing tests written for plaintext defaults.** The Orchestrator config tests set no TLS env, the Sentinel config tests use `http://` URLs, and the e2e harness uses `http`. Expected: they keep passing through explicit opt-outs or the new TLS wiring, not by weakening the defaults. Pinned in Tasks 2, 4 and 6.
5. **Mismatched cert/key pair, or a CA file holding no certificate.** Expected: a startup error naming the env var or key. It must not fall back to plaintext. Pinned in Tasks 2 and 4.

---

## File map

| File | Change |
| --- | --- |
| `internal/common/tlstest/tlstest.go` | **Create.** Test-support generator for a CA + server cert (used by unit tests and e2e). |
| `internal/orchestrator/config/config.go`, `config_test.go` | TLS env parsing, `Config.TLS`. |
| `cmd/orchestrator/main.go` | Serve REST and gRPC with `cfg.TLS`. |
| `internal/sentinel/config/config.go`, `config_test.go` | New keys, `Config.TLS`, https rule. |
| `internal/sentinel/client/client.go`, `client_test.go` | `New` takes `*tls.Config`. |
| `cmd/sentinel/main.go` | Pass `cfg.TLS`. |
| `e2e/containers/harness_test.go`, `fleet_e2e_test.go` | TLS fixtures, HTTPS host client, negative test. |
| `Makefile`, `.gitignore` | `tls-certs` target, ignore `secrets/`. |
| `.env.example`, `examples/sentinel.config.json`, `packaging/sentinel/sentinel.example.json`, `packaging/orchestrator/Dockerfile` (comment block) | Document new fields. |
| `docs/setting-up-the-orchestrator.md`, `docs/setting-up-the-sentinels.md` | Certificate guide. |
| `e2e/vm/scripts/deploy.sh`, `e2e/vm/templates/sentinel.config.json` | Opt out of TLS. |
| `docs/superpowers/specs/2026-12-08-tls-orchestrator-sentinel-design.md` | Record the `tlstest` package and the Prometheus/healthcheck finding. |

---

### Task 1: Test certificate generator `internal/common/tlstest`

A test-support package, so the four test suites don't each copy ~50 lines of x509 code. It is imported only from `_test.go` files, and the production binaries never link it. It has no tests of its own (Tasks 2, 4, 5 and 6 exercise it), so it is **not** added to `TEST_PACKAGES`.

**Files:**
- Create: `internal/common/tlstest/tlstest.go`

**Interfaces:**
- Produces:
  ```go
  // Bundle holds a generated CA and a server certificate signed by it, PEM encoded.
  type Bundle struct {
      CAPEM, CertPEM, KeyPEM    []byte
      CAPath, CertPath, KeyPath string // set by WriteFiles
  }
  // New generates an ECDSA P-256 CA and a server certificate for hosts.
  // Hosts parsing as IPs go to IPAddresses, others to DNSNames. ExtKeyUsage serverAuth, validity 24h.
  func New(hosts ...string) (*Bundle, error)
  // WriteFiles writes ca.pem, server.pem and server.key into dir (0600 key, 0644 certs) and fills the *Path fields.
  func (b *Bundle) WriteFiles(dir string) error
  // TLSCertificate returns the server key pair as a tls.Certificate.
  func (b *Bundle) TLSCertificate() (tls.Certificate, error)
  // CertPool returns a pool holding only the bundle's CA.
  func (b *Bundle) CertPool() *x509.CertPool
  ```

- [ ] **Step 1:** Implement the file. The CA has `IsCA: true`, `BasicConstraintsValid: true`, `KeyUsage: CertSign`. Serial numbers are random 128-bit. The key is PEM `PRIVATE KEY` from `x509.MarshalPKCS8PrivateKey`. `New` takes no `testing.TB`, so `e2e` `TestMain` can call it.
- [ ] **Step 2:** Run `go build ./internal/common/tlstest/ && go vet ./internal/common/tlstest/`. Expected: no output.
- [ ] **Step 3:** Stop for review.

---

### Task 2: Orchestrator TLS config

**Files:**
- Modify: `internal/orchestrator/config/config.go` (constants block, `Config`, `Load`, new parser after `parseGRPCAddr`)
- Test: `internal/orchestrator/config/config_test.go`

**Interfaces:**
- Consumes: `tlstest.New`, `(*Bundle).WriteFiles` (Task 1).
- Produces: `Config.TLS *tls.Config`. It is nil when TLS is off. Otherwise it has `Certificates` (one pair) and `MinVersion: tls.VersionTLS12`, and no `NextProtos` (the servers add their own).

- [ ] **Step 1: Keep the existing tests on plaintext.** Add a `TestMain` at the top of the test file that runs `os.Setenv("AEGIS_TLS_REQUIRED", "false")` before `m.Run()`. Its doc comment says the TLS tests override it with `t.Setenv`. The existing ~18 tests then stay untouched.
- [ ] **Step 2: Write the failing tests.** Add a helper `writeTLSBundle(t) *tlstest.Bundle` at the end of the file (`tlstest.New("127.0.0.1")` + `WriteFiles(t.TempDir())`).
  - `TestConfig_Load_WithTLSCertAndKey_ReturnsTLSConfig`: sets `AEGIS_TLS_REQUIRED=true`, cert and key. Asserts `cfg.TLS != nil`, `len(cfg.TLS.Certificates) == 1`, `cfg.TLS.MinVersion == tls.VersionTLS12`.
  - `TestConfig_Load_TLSRequiredWithoutFiles_ReturnsError`: table with `{"no cert": key only → error contains "AEGIS_TLS_CERT is required"}`, `{"no key": cert only → "AEGIS_TLS_KEY is required"}`, `{"neither": → "AEGIS_TLS_CERT is required"}`.
  - `TestConfig_Load_WithInvalidTLSFiles_ReturnsError`: table `{"missing cert file", "mismatched pair" (cert of bundle A, key of bundle B), "garbage key"}`. Each error contains `"invalid AEGIS_TLS_CERT"`.
  - `TestConfig_Load_TLSOptionalWithoutFiles_ReturnsNilTLS`: `AEGIS_TLS_REQUIRED=false`, no paths. `cfg.TLS == nil`.
  - `TestConfig_Load_TLSOptionalWithFiles_ReturnsTLSConfig`: `false` + both paths → `cfg.TLS != nil`.
  - `TestConfig_Load_TLSOptionalWithOnlyOnePath_ReturnsError`: `false` + cert only → error contains `"AEGIS_TLS_KEY is required"`.
  - `TestConfig_Load_WithInvalidTLSRequired_ReturnsError`: `AEGIS_TLS_REQUIRED=maybe` → error.
- [ ] **Step 3:** Run `go test ./internal/orchestrator/config/ -run TLS`. Expected: FAIL (`cfg.TLS undefined`).
- [ ] **Step 4: Implement.** Add constants `envTLSCert`, `envTLSKey`, `envTLSRequired`. Add the field `TLS *tls.Config` with a doc comment. Add `parseTLS(required bool, certPath, keyPath string) (*tls.Config, error)`:
  1. Trim both paths.
  2. Both empty and `!required` → `nil, nil`.
  3. Empty cert → `"%s is required"` (cert). Empty key → same message for the key.
  4. `tls.LoadX509KeyPair` error → `fmt.Errorf("invalid %s value %q: %w", envTLSCert, certPath, err)`.

  `Load` calls `parseBool(envTLSRequired, ..., true)`, then `parseTLS`, after `parseGRPCAddr`.
- [ ] **Step 5:** Run `go test ./internal/orchestrator/config/`. Expected: PASS, including all pre-existing tests.
- [ ] **Step 6:** Stop for review.

---

### Task 3: Orchestrator serves TLS

**Files:**
- Modify: `cmd/orchestrator/main.go` (server construction ~83-90, gRPC ~103-107, serve goroutines ~114-122)

**Interfaces:**
- Consumes: `cfg.TLS` (Task 2).

- [ ] **Step 1: Implement.**
  - Set `TLSConfig: cfg.TLS` on the `http.Server` literal.
  - Build gRPC options as a slice. When `cfg.TLS != nil`, append `grpc.Creds(credentials.NewTLS(cfg.TLS))` (import `google.golang.org/grpc/credentials`).
  - In the REST goroutine, use `srv.ListenAndServeTLS("", "")` when `cfg.TLS != nil`, else `srv.ListenAndServe()`.
  - When `cfg.TLS == nil`, log once before serving: `log.Printf("WARNING: TLS is disabled (AEGIS_TLS_REQUIRED=false); session tokens and rules travel in plaintext")`.
  - Make the two startup lines say `https`/`grpcs` or plaintext, to help operators.
  - Shutdown code is unchanged.
- [ ] **Step 2:** Run `go build ./... && go vet ./cmd/orchestrator/`. Expected: no output.
- [ ] **Step 3: Smoke test.** Use the scratchpad to generate a bundle: a throwaway `go run` program calling `tlstest.New("127.0.0.1")` + `WriteFiles`. Start the Orchestrator with `AEGIS_TLS_CERT/KEY` and the usual lab key and secret. Check:
  - `curl --cacert ca.pem https://127.0.0.1:8080/health` → 200.
  - `curl http://127.0.0.1:8080/health` → fails (client sent HTTP to an HTTPS server).
  - Without cert env and without `AEGIS_TLS_REQUIRED=false`, the process exits with `AEGIS_TLS_CERT is required`.
- [ ] **Step 4:** Stop for review.

---

### Task 4: Sentinel TLS config

**Files:**
- Modify: `internal/sentinel/config/config.go` (`Config`, `document`, `Load`, `parseOrchestratorURL`, new `parseTLS`)
- Test: `internal/sentinel/config/config_test.go`

**Interfaces:**
- Consumes: `tlstest` (Task 1).
- Produces: `Config.TLS *tls.Config`. It is nil only for `http` + `allow_insecure`. Otherwise it has `RootCAs` (from `tls_ca_path`), `ServerName` (when `tls_server_name` is set) and `MinVersion: tls.VersionTLS12`.

- [ ] **Step 1: Keep the existing tests valid.** In every existing test document with an `http://` `orchestrator_url`, add `"allow_insecure": "true"`. This is a mechanical edit, so no assertion changes. The `TestConfig_Load_WithInvalidOrchestratorURL_ReturnsError` cases still expect their original errors.
- [ ] **Step 2: Write the failing tests.** Add a helper `writeCA(t) (path string)` at the end of the file.
  - `TestConfig_Load_WithHTTPSAndCA_ReturnsTLSConfig`: asserts `cfg.TLS.RootCAs != nil`, `cfg.TLS.ServerName == ""`, `MinVersion == tls.VersionTLS12`.
  - `TestConfig_Load_WithTLSServerName_SetsServerName`: `"tls_server_name": "aegis.lab.local"` → `cfg.TLS.ServerName == "aegis.lab.local"`.
  - `TestConfig_Load_WithHTTPWithoutAllowInsecure_ReturnsError`: error contains `"orchestrator_url must use https unless allow_insecure is true"`.
  - `TestConfig_Load_WithHTTPAndAllowInsecure_ReturnsNilTLS`: `cfg.TLS == nil`, including when `tls_ca_path` is also set.
  - `TestConfig_Load_WithInvalidTLSCA_ReturnError`: table. `{"https without CA" → "tls_ca_path is required"}`, `{"missing CA file" → "invalid tls_ca_path"}`, `{"CA file without PEM" (write "not a cert") → "invalid tls_ca_path"}`.
  - `TestConfig_Load_WithInvalidAllowInsecure_ReturnsError`: `"allow_insecure": "yes please"` → error.
- [ ] **Step 3:** Run `go test ./internal/sentinel/config/ -run 'TLS|HTTP|AllowInsecure'`. Expected: FAIL.
- [ ] **Step 4: Implement.**
  - Add `TLSCAPath`, `TLSServerName` and `AllowInsecure` to `document`.
  - Parse `allow_insecure` the way `parseFilteringEnabled` does (`strconv.ParseBool`, default `false`), as `parseAllowInsecure(raw string) (bool, error)`.
  - Add `parseTLS(orchestratorURL *url.URL, allowInsecure bool, caPath, serverName string) (*tls.Config, error)`:
    1. `http` + `!allowInsecure` → the error above.
    2. `http` + `allowInsecure` → `nil, nil`.
    3. `https` with an empty CA path → `"tls_ca_path is required"`.
    4. `os.ReadFile` error, or `AppendCertsFromPEM` false → `fmt.Errorf("invalid tls_ca_path: ...")`.

  `Load` calls it right after `parseOrchestratorURL`.
- [ ] **Step 5:** Run `go test ./internal/sentinel/config/`. Expected: PASS.
- [ ] **Step 6:** Stop for review.

---

### Task 5: Sentinel client uses TLS

**Files:**
- Modify: `internal/sentinel/client/client.go` (`New`), `cmd/sentinel/main.go:74`
- Test: `internal/sentinel/client/client_test.go`

**Interfaces:**
- Consumes: `Config.TLS` (Task 4), `tlstest` (Task 1).
- Produces: `func New(baseURL *url.URL, propagationAddress string, labKey []byte, timeout time.Duration, tlsConfig *tls.Config, resolver *net.Resolver, logger *slog.Logger) (*Client, error)`. `nil` `tlsConfig` keeps today's plaintext behavior.

- [ ] **Step 1: Update the call sites.** Pass `nil` at `client_test.go` 321, 505, 528, 552, 650, 693. Update the doc comment of `New` to describe `tlsConfig`.
- [ ] **Step 2: Write the failing tests.** Add helpers at the end of the file:
  - `startTLSHTTPServer(t, bundle, handler) string`: `httptest.NewUnstartedServer` with `TLS = &tls.Config{Certificates: ...}`, then `StartTLS`. Returns the URL.
  - `startPropagationFakeTLS(t, bundle) (*propagationFake, string)`: the same as `startPropagationFake`, with `grpc.Creds(credentials.NewTLS(...))`.
  - `clientTLS(pool *x509.CertPool, serverName string) *tls.Config`.

  Tests:
  - `TestClient_Authenticate_OverTLSWithTrustedCA_ReturnsSession`: bundle for `127.0.0.1`. Reuse the handler of `TestClient_Authenticate_WithValidChallenge_ReturnsSession`. Expect no error.
  - `TestClient_Authenticate_OverTLSWithUntrustedCA_ReturnsUnreachableError`: client pool from a second bundle → `errors.Is(err, aegiserrors.ErrOrchestratorUnreachable)`, and `err` mentions `certificate`.
  - `TestClient_Authenticate_OverTLSWithMismatchedName_ReturnsUnreachableError`: bundle for `"aegis.lab.local"` only, dialed at `127.0.0.1` → error as above.
  - `TestClient_ConnectPropagation_OverTLSWithTrustedCA_SendsAuthorizationMetadata`: mirrors the existing metadata test over the TLS fake.
  - `TestClient_ConnectPropagation_OverTLSWithUntrustedCA_ReturnsError`: the connect or first receive returns an error, and the fake never sees the token.
- [ ] **Step 3:** Run `go test ./internal/sentinel/client/ -run TLS`. Expected: FAIL (wrong arg count, then TLS failures).
- [ ] **Step 4: Implement.** In `New`, when `tlsConfig != nil`:
  - `transport.TLSClientConfig = tlsConfig.Clone()`.
  - Transport credentials `credentials.NewTLS(tlsConfig.Clone())`.

  Otherwise keep `insecure.NewCredentials()`. In `cmd/sentinel/main.go`, pass `cfg.TLS`.
- [ ] **Step 5:** Run `go test ./internal/sentinel/client/ && go build ./...`. Expected: PASS.
- [ ] **Step 6:** Run `make tests`. Expected: all packages pass.
- [ ] **Step 7:** Stop for review.

---

### Task 6: e2e over TLS

**Files:**
- Modify: `e2e/containers/harness_test.go`, `e2e/containers/fleet_e2e_test.go`

**Interfaces:**
- Consumes: `tlstest.New`, `(*Bundle).CertPool` (Task 1). Orchestrator env (Task 2), Sentinel keys (Task 4).

- [ ] **Step 1: Fixtures.**
  - Add package vars `labTLS`, `otherTLS *tlstest.Bundle` and `hostHTTPClient *http.Client`.
  - In `TestMain`, after the build: `labTLS = tlstest.New(orchestratorIP)` and `otherTLS = tlstest.New(orchestratorIP)` (same SAN, different CA, for the negative test). Then `hostHTTPClient` with `RootCAs: labTLS.CertPool()`, `ServerName: orchestratorIP`.
  - Add constants `tlsCertPath = "/etc/aegis/tls/server.pem"`, `tlsKeyPath = "/etc/aegis/tls/server.key"`, `tlsCAPath = "/etc/aegis/tls/ca.pem"`. A `tlstest.New` error in `TestMain` prints and exits 1, like the image build failure.
- [ ] **Step 2: Orchestrator container.**
  - Add `AEGIS_TLS_CERT` and `AEGIS_TLS_KEY` to the default env, and inject both files with `injectedFile`.
  - Wait strategy: `wait.ForHTTP("/machines").WithPort(orchestratorPort).WithTLS(true, &tls.Config{RootCAs: labTLS.CertPool(), ServerName: orchestratorIP})`.
- [ ] **Step 3: Host-side requests.**
  - In `machines` (238), `postHeartbeat` (520) and `orchestratorEndpoint` (627), use `PortEndpoint(..., "https")`.
  - Replace `http.DefaultClient` at 534 and 657 with `hostHTTPClient`.
- [ ] **Step 4: Sentinel container.**
  - Add `caPEM []byte` to `sentinelOptions`. Empty means `labTLS.CAPEM`.
  - Inject it at `tlsCAPath`.
  - The rendered config uses `https://%s:8080` and adds `"tls_ca_path": %q`.
- [ ] **Step 5: Negative test.** Add `TestFleet_SentinelWithUntrustedCA_ExitsWithoutAuthenticating` in `fleet_e2e_test.go`:
  - Start a fleet with 1 machine. Start the Sentinel with `sentinelOptions{caPEM: otherTLS.CAPEM}`.
  - `waitForExitCode(t, 1, readyTimeout)`.
  - The logs contain `"certificate signed by unknown authority"`.
  - `assertNoSecrets(t, logs)`.
  - `f.machines(t)[sentinelIP(0)].Status != "CONNECTED"`.
- [ ] **Step 6:** Run `make e2e` (Docker required). Expected: every existing suite passes over TLS (propagation covers AC3: connect, bundle, ACK, change, revocation), plus the new negative test.
- [ ] **Step 7:** Stop for review.

---

### Task 7: `make tls-certs`

**Files:**
- Modify: `Makefile` (add `tls-certs` to `.PHONY`, variables near the top, target before `help`), `.gitignore` (add `secrets/`)

- [ ] **Step 1: Variables and target.**
  - Variables: `TLS_OUT ?= secrets/tls`, `TLS_SAN ?=`, `TLS_DAYS ?= 825`.
  - Help text: `## Generate the lab CA (if missing) and an Orchestrator certificate (TLS_SAN=IP:10.0.0.5,DNS:name)`.
  - The recipe is POSIX `sh` (no process substitution). Steps in order:
  1. `TLS_SAN` empty → print `usage: make tls-certs TLS_SAN=IP:<addr>[,DNS:<name>]` and `exit 1`.
  2. `mkdir -p $(TLS_OUT)` and `umask 077` for the recipe shell.
  3. If exactly one of `ca.pem`/`ca.key` exists → print `$(TLS_OUT)/ca.key is missing: restore it to re-issue, or remove ca.pem to start a new CA (every Sentinel must then get the new ca.pem)` (or the symmetric message) and `exit 1`.
  4. Neither exists → `openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout ca.key -out ca.pem -days 3650 -subj "/CN=Aegis Lab CA" -addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign,cRLSign`.
  5. Server: `openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout server.key -out server.csr -subj "/CN=aegis-orchestrator" -addext "subjectAltName=$(TLS_SAN)" -addext extendedKeyUsage=serverAuth`. Then `openssl x509 -req -in server.csr -CA ca.pem -CAkey ca.key -set_serial 0x$$(openssl rand -hex 16) -days $(TLS_DAYS) -copy_extensions copyall -out server.pem`.
  6. `rm server.csr`. `chmod 600 ca.key`, `chmod 640 server.key`, `chmod 644 ca.pem server.pem`.
  7. Echo the next steps (which file goes where), and that `ca.key` should be moved offline.
- [ ] **Step 2: Verify the happy path and re-issue.**
  - Run `make tls-certs TLS_OUT=$SCRATCH/tls TLS_SAN=IP:10.0.0.5,DNS:aegis.lab.local`.
  - `openssl verify -CAfile $SCRATCH/tls/ca.pem $SCRATCH/tls/server.pem` → `OK`.
  - `openssl x509 -in $SCRATCH/tls/server.pem -noout -ext subjectAltName,extendedKeyUsage` lists both SANs and `TLS Web Server Authentication`.
  - Run it again with `TLS_SAN=IP:10.0.0.6`. The `ca.pem` checksum is unchanged, and the new `server.pem` verifies against it.
- [ ] **Step 3: Verify the guard (Review Focus 1).** `mv ca.key elsewhere` and rerun. The run exits non-zero with the "ca.key is missing" message, and `ca.pem` is unchanged. `make tls-certs` with no `TLS_SAN` exits with the usage line.
- [ ] **Step 4:** `git status` shows nothing under `secrets/` when run with the default `TLS_OUT`. Delete the generated dir afterwards.
- [ ] **Step 5:** Stop for review.

---

### Task 8: Docs, examples, VM opt-out, spec sync

**Files:**
- Modify: `.env.example`, `examples/sentinel.config.json`, `packaging/sentinel/sentinel.example.json`, `packaging/orchestrator/Dockerfile` (the env comment block only), `docs/setting-up-the-orchestrator.md`, `docs/setting-up-the-sentinels.md`, `e2e/vm/scripts/deploy.sh`, `e2e/vm/templates/sentinel.config.json`, the spec

- [ ] **Step 1: `.env.example`.** Add the three `AEGIS_TLS_*` vars with comments in the file's style: cert/key paths, `AEGIS_TLS_REQUIRED` defaulting to `true`, and that `false` sends tokens in plaintext.
- [ ] **Step 2: Example configs.** Change both JSON examples to `https://` and add `"tls_ca_path": "/etc/aegis/ca.pem"`. Keep the `allow_insecure` and `tls_server_name` keys out of the examples, since they are documented in the guide.
- [ ] **Step 3: Orchestrator guide.** Add a certificate step after the lab-key step:
  - `make tls-certs TLS_SAN=...` from a repo checkout, with the raw openssl commands from Task 7 for admins without the repo.
  - The file table (which file goes where), and keeping `ca.key` offline.
  - `sudo chown <uid of aegis in the image>:<gid> secrets/tls/server.key`. Find the uid with `docker run --rm --entrypoint id dougdomingos/aegis-orchestrator:0.2.0 aegis`.
  - Compose changes:
    - `AEGIS_TLS_CERT`/`AEGIS_TLS_KEY` env.
    - Two `:ro,Z` mounts.
    - Healthcheck `https://127.0.0.1:8080/health` with `--no-check-certificate`. It is a liveness probe only, and busybox wget cannot take a CA file.
    - Prometheus job gets `scheme: https`, `tls_config: {ca_file: /etc/prometheus/ca.pem, server_name: <a SAN>}`, plus a `ca.pem` mount on the prometheus service (Review Focus 2).
  - A "Re-issuing the certificate" note.
  - An opt-out note (`AEGIS_TLS_REQUIRED=false`, with a warning).
  - New troubleshooting rows: `AEGIS_TLS_CERT is required`, `invalid AEGIS_TLS_CERT` with `permission denied` (ownership), and `tls: private key does not match public key`.
- [ ] **Step 4: Sentinel guide.**
  - `https://` in the config example, plus `tls_ca_path`.
  - Copy `ca.pem` into the lab image.
  - `tls_server_name` for when the URL host is not in the SAN.
  - `allow_insecure` with a warning.
  - The curl check becomes `curl --cacert ca.pem https://...`.
  - Troubleshooting: `certificate signed by unknown authority`, `certificate is valid for ..., not ...`, `orchestrator_url must use https unless allow_insecure is true`.
- [ ] **Step 5: VM suite opt-out.** In `deploy.sh`, add `AEGIS_TLS_REQUIRED=false` to the env file it writes. In the template, add `"allow_insecure": "true"`.
- [ ] **Step 6: Spec sync.** Record in the spec:
  - The `internal/common/tlstest` package (Testing section).
  - The Prometheus/healthcheck changes (Ops section).
- [ ] **Step 7: Final verification.** Run:
  - `make tests`
  - `make coverage` (total ≥ 75%)
  - `golangci-lint run ./...`
  - `go build ./...`
  - `make e2e`

  Report the real output. Optionally `make vm-test` if the KVM lab is up, to confirm the opt-out keeps it green.
- [ ] **Step 8:** Stop for review. Commit or PR only when the developer asks.
