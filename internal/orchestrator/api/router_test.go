package api_test

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/common/auth"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/api"
	"dougdomingos.com/aegis/internal/orchestrator/config"
	"dougdomingos.com/aegis/internal/orchestrator/infra/migrations"
	_ "modernc.org/sqlite"
)

// labKey is the 32-byte shared lab key used across the router tests.
var labKey = []byte("0123456789abcdef0123456789abcdef")

// adminPassword is the admin password configured in the router tests.
const adminPassword = "correct-horse-battery"

func TestNewRouter_WithImportedMachines_ListsMachines(t *testing.T) {
	router := arrangeRouterTest(t)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/machines", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}

	var machines []schemas.MachineOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&machines); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}

	if len(machines) != 1 {
		t.Fatalf("expected 1 machine, got %d", len(machines))
	}

	if machines[0].Name != "lcc1-011" {
		t.Errorf("expected machine name %q, got %q", "lcc1-011", machines[0].Name)
	}
}

func TestNewRouter_WithImportedMachine_AuthenticatesMachine(t *testing.T) {
	router := arrangeRouterTest(t)

	nonce := initiateChallenge(t, router, "10.0.1.11")

	rec := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]any{"ip": "10.0.1.11", "signature": signChallenge(t, "10.0.1.11", nonce)})
	req := httptest.NewRequest(http.MethodPost, "/machines/authenticate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}

	var result schemas.AuthenticateOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&result); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}

	if result.SessionToken == "" {
		t.Error("expected a session token to be issued")
	}

	if result.Machine.Status != "CONNECTED" {
		t.Errorf("expected status %q, got %q", "CONNECTED", result.Machine.Status)
	}
}

func TestNewRouter_WithLinkedMachine_ListsGroupMachines(t *testing.T) {
	router := arrangeRouterTest(t)

	machinesRec := serveJSON(router, http.MethodGet, "/machines", nil)
	var machines []schemas.MachineOutputSchema
	if err := json.NewDecoder(machinesRec.Body).Decode(&machines); err != nil || len(machines) != 1 {
		t.Fatalf("failed to read seeded machine: %v (%d machines)", err, len(machines))
	}

	if rec := serveJSON(router, http.MethodPost, "/groups", map[string]any{"name": "lab1"}); rec.Code != http.StatusCreated {
		t.Fatalf("expected status code %d creating group, got %d", http.StatusCreated, rec.Code)
	}

	if rec := serveJSON(router, http.MethodPost, "/groups/lab1/machines", map[string]any{"machine_id": machines[0].ID}); rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d linking machine, got %d", http.StatusOK, rec.Code)
	}

	rec := serveJSON(router, http.MethodGet, "/groups/lab1/machines", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}

	var listed []schemas.MachineOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&listed); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != machines[0].ID {
		t.Errorf("expected only machine %d, got %+v", machines[0].ID, listed)
	}
	if listed[0].Propagation.Status != "PENDING" {
		t.Errorf("expected propagation status %q, got %q", "PENDING", listed[0].Propagation.Status)
	}
}

func TestNewRouter_WithLabColumn_LinksImportedMachinesToGroup(t *testing.T) {
	router := arrangeRouterTest(t)

	if rec := importMachines(router, "ip,name,lab\n10.0.1.11,lcc1-011,lcc1\n10.0.1.12,lcc1-012,lcc1\n"); rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d importing machines, got %d", http.StatusOK, rec.Code)
	}

	rec := serveJSON(router, http.MethodGet, "/groups/lcc1/machines", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}

	var listed []schemas.MachineOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&listed); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}
	if len(listed) != 2 {
		t.Errorf("expected 2 machines linked to %q, got %d", "lcc1", len(listed))
	}
}

func TestNewRouter_WithInexistentGroup_ListGroupMachinesReturnsStatus404(t *testing.T) {
	router := arrangeRouterTest(t)

	rec := serveJSON(router, http.MethodGet, "/groups/ghost/machines", nil)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected status code %d, got %d", http.StatusNotFound, rec.Code)
	}
}

func TestNewRouter_WithHealthRequest_ReturnsOkBody(t *testing.T) {
	router := arrangeRouterTest(t)

	rec := serveJSON(router, http.MethodGet, "/health", nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}

	var body map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}
	if len(body) != 1 || body["status"] != "ok" {
		t.Errorf("expected body %v, got %v", map[string]string{"status": "ok"}, body)
	}
}

func TestNewRouter_WithMetricsRequest_ReturnsStatus200(t *testing.T) {
	router := arrangeRouterTest(t)

	rec := serveJSON(router, http.MethodGet, "/metrics", nil)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}
}

func TestNewRouter_AdminRouteWithoutToken_Returns401(t *testing.T) {
	router := arrangeUnauthenticatedRouterTest(t)

	rec := serveJSON(router, http.MethodGet, "/machines", nil)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected status code %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestNewRouter_HeartbeatWithoutAdminToken_IsNotBlocked(t *testing.T) {
	router := arrangeUnauthenticatedRouterTest(t)
	token, _, err := auth.SignSessionToken(1, "sign-secret", time.Hour, time.Now())
	if err != nil {
		t.Fatalf("failed to sign a session token: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/machines/heartbeat", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code == http.StatusUnauthorized && strings.Contains(rec.Body.String(), "authentication required") {
		t.Errorf("expected the heartbeat to bypass the admin token check, got: %s", rec.Body.String())
	}
}

func TestNewRouter_LoginThenAdminRoute_Returns200(t *testing.T) {
	router := arrangeUnauthenticatedRouterTest(t)
	token := loginAsAdmin(t, router)

	req := httptest.NewRequest(http.MethodGet, "/machines", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}
}

// initiateChallenge starts an authentication challenge for the provided IP and
// returns the issued nonce.
func initiateChallenge(t *testing.T, router http.Handler, ip string) string {
	t.Helper()

	body, _ := json.Marshal(map[string]any{"ip": ip})
	req := httptest.NewRequest(http.MethodPost, "/machines/authenticate/init", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}

	var out schemas.InitiateOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}

	return out.Nonce
}

// signChallenge returns the hex-encoded signature over the canonical payload
// for the provided IP and nonce using the shared lab key.
func signChallenge(t *testing.T, ip, nonce string) string {
	t.Helper()

	signature := auth.Sign(labKey, auth.CanonicalPayload(ip, nonce))

	return hex.EncodeToString(signature)
}

func TestNewRuntime_WithDiscoveryEnabledAndNoChrome_StartsWithoutDiscovery(t *testing.T) {
	cfg := arrangeConfig()
	cfg.DiscoveryEnabled = true
	cfg.DiscoveryChromePath = "/nonexistent/chromium"
	runtime, ruleEndpoint := arrangeDiscoveryRuntimeTest(t, cfg)

	rec := serveJSON(runtime.HTTP, http.MethodPost, ruleEndpoint+"/discover", nil)

	if runtime.Discovery != nil {
		t.Error("expected discovery to be unavailable when Chromium is missing")
	}

	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("expected status code %d, got %d", http.StatusServiceUnavailable, rec.Code)
	}
}

func TestNewRuntime_WithDiscoveryDisabled_ListDerivedReturns200(t *testing.T) {
	cfg := arrangeConfig()
	cfg.DiscoveryEnabled = false
	runtime, ruleEndpoint := arrangeDiscoveryRuntimeTest(t, cfg)

	rec := serveJSON(runtime.HTTP, http.MethodGet, ruleEndpoint+"/derived", nil)

	if runtime.Discovery != nil {
		t.Error("expected no discovery service when disabled")
	}

	if rec.Code != http.StatusOK {
		t.Errorf("expected status code %d, got %d", http.StatusOK, rec.Code)
	}
}

// arrangeRouterTest builds a router over a migrated in-memory database seeded
// with the single unlinked machine lcc1-011 through the import route. Every
// request it serves without an Authorization header carries an admin token.
func arrangeRouterTest(t *testing.T) http.Handler {
	t.Helper()

	return withAdminToken(t, arrangeUnauthenticatedRouterTest(t))
}

// arrangeUnauthenticatedRouterTest builds the same router as
// arrangeRouterTest without adding an admin token to its requests.
func arrangeUnauthenticatedRouterTest(t *testing.T) http.Handler {
	t.Helper()

	db, err := sql.Open("sqlite", "file::memory:?mode=memory&cache=shared&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatalf("failed to open in-memory database: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if err := migrations.ApplyMigrations(db); err != nil {
		t.Fatalf("failed to apply migrations: %v", err)
	}

	cfg := &config.Config{
		LabKey:         labKey,
		SessionSecret:  "sign-secret",
		SessionTTL:     24 * time.Hour,
		StalenessGrace: 90 * time.Second,
		AdminUsername:  "admin",
		AdminPassword:  []byte(adminPassword),
	}

	router, err := api.NewRouter(db, cfg)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if rec := importMachines(withAdminToken(t, router), "ip,name,lab\n10.0.1.11,lcc1-011,\n"); rec.Code != http.StatusOK {
		t.Fatalf("failed to seed machines: status code %d", rec.Code)
	}

	return router
}

// importMachines posts the provided CSV document to the machine import route
// and returns the recorded response.
func importMachines(router http.Handler, document string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/machines/import", strings.NewReader(document))
	req.Header.Set("Content-Type", "text/csv")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return rec
}

// serveJSON sends a request with an optional JSON payload to the router and
// returns the recorded response.
func serveJSON(router http.Handler, method, endpoint string, payload any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(method, endpoint, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return rec
}

// arrangeConfig returns a configuration with discovery turned off.
func arrangeConfig() *config.Config {
	return &config.Config{
		LabKey:         labKey,
		SessionSecret:  "sign-secret",
		SessionTTL:     24 * time.Hour,
		StalenessGrace: 90 * time.Second,
		AdminUsername:  "admin",
		AdminPassword:  []byte(adminPassword),
	}
}

// arrangeDiscoveryRuntimeTest builds a runtime over an in-memory database with
// the provided configuration, seeds a WHITELIST policy holding a DOMAIN rule
// through the API, and returns the runtime with the rule's endpoint.
func arrangeDiscoveryRuntimeTest(t *testing.T, cfg *config.Config) (*api.Runtime, string) {
	t.Helper()

	db, err := sql.Open("sqlite", "file:discovery?mode=memory&cache=shared&_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatalf("failed to open in-memory database: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if err := migrations.ApplyMigrations(db); err != nil {
		t.Fatalf("failed to apply migrations: %v", err)
	}

	runtime, err := api.NewRuntime(db, cfg, nil)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	runtime.HTTP = withAdminToken(t, runtime.HTTP)

	rec := serveJSON(runtime.HTTP, http.MethodPost, "/policies", map[string]any{"name": "lab", "type": "WHITELIST"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("failed to seed policy: status code %d: %s", rec.Code, rec.Body.String())
	}

	var policy schemas.PolicyOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&policy); err != nil {
		t.Fatalf("failed to decode policy: %v", err)
	}

	rulesEndpoint := fmt.Sprintf("/policies/%d/rules", policy.ID)
	rec = serveJSON(runtime.HTTP, http.MethodPost, rulesEndpoint, map[string]any{"rule_type": "DOMAIN", "value": "example.com"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("failed to seed rule: status code %d: %s", rec.Code, rec.Body.String())
	}

	var rule schemas.RuleOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&rule); err != nil {
		t.Fatalf("failed to decode rule: %v", err)
	}

	return runtime, fmt.Sprintf("%s/%d", rulesEndpoint, rule.ID)
}

// loginAsAdmin logs in through the router with the configured admin
// credentials and returns the issued bearer token.
func loginAsAdmin(t *testing.T, router http.Handler) string {
	t.Helper()

	rec := serveJSON(router, http.MethodPost, "/auth/login", schemas.LoginSchema{Username: "admin", Password: adminPassword})
	if rec.Code != http.StatusOK {
		t.Fatalf("failed to log in: status code %d: %s", rec.Code, rec.Body.String())
	}

	var out schemas.LoginOutputSchema
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("failed to decode login response: %v", err)
	}

	return out.Token
}

// withAdminToken logs in as the admin once and wraps router so every request
// without an Authorization header carries the admin token.
func withAdminToken(t *testing.T, router http.Handler) http.Handler {
	t.Helper()

	token := loginAsAdmin(t, router)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}

		router.ServeHTTP(w, r)
	})
}
