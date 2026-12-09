//go:build e2e

package containers

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/common/tlstest"
	mobycontainer "github.com/moby/moby/api/types/container"
	mobynetwork "github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	tcnetwork "github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	// networkSubnet is the fixed IPv4 subnet of the fleet network. The
	// addresses inside it are planned, so the accepted-machines registry can
	// be rendered before any Sentinel starts.
	networkSubnet = "172.30.0.0/24"

	// orchestratorIP is the planned static address of the Orchestrator.
	orchestratorIP = "172.30.0.10"

	// orchestratorPort is the container port the Orchestrator listens on.
	orchestratorPort = "8080/tcp"

	// orchestratorGRPCPort is the container port of the Orchestrator's gRPC
	// propagation server.
	orchestratorGRPCPort = "9090/tcp"

	// rulesStatePath is the in-container path of the Sentinel propagation
	// state file. It lives under /tmp because the distroless nonroot runtime
	// user cannot write /var/lib/aegis without a mounted volume.
	rulesStatePath = "/tmp/aegis-rules.json"

	// validLabKeyHex is a 32-byte lab key in lowercase hexadecimal shared by
	// the Orchestrator and the fleet in the happy-path scenarios.
	validLabKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	// wrongLabKeyHex is a different 32-byte lab key used to invalidate the
	// Sentinel signature on purpose.
	wrongLabKeyHex = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	// sessionSecret is the HMAC signing secret given to the Orchestrator.
	sessionSecret = "e2e-session-secret"

	// adminPasswordPath is the in-container path of the admin password file.
	adminPasswordPath = "/etc/aegis/admin.password"

	// adminPassword is the admin password the harness logs in with.
	adminPassword = "e2e-admin-password"

	// labKeyPath is the in-container path of the shared lab key file.
	labKeyPath = "/etc/aegis/lab.key"

	// sentinelConfigPath is the in-container path of the Sentinel JSON config.
	sentinelConfigPath = "/etc/aegis/sentinel.json"

	// tlsCertPath, tlsKeyPath and tlsCAPath are the in-container paths of the
	// Orchestrator certificate, its private key and the CA the Sentinel trusts.
	tlsCertPath = "/etc/aegis/tls/server.pem"
	tlsKeyPath  = "/etc/aegis/tls/server.key"
	tlsCAPath   = "/etc/aegis/tls/ca.pem"

	// readyTimeout caps how long a fleet member may take to reach its expected
	// state.
	readyTimeout = 60 * time.Second

	// imageRepo and imageTag name the image built once per suite run.
	imageRepo = "aegis-e2e"
	imageTag  = "test"
)

// resolvableDomains are network aliases of the Orchestrator. Docker's embedded
// DNS answers them with the Orchestrator address, giving the filtering
// scenarios real names to resolve without reaching the internet.
var resolvableDomains = []string{"allowed.test", "blocked.test"}

// dockerEmbeddedDNS is the resolver Docker serves inside user-defined
// networks. It is the Sentinel's explicit DNS upstream, since the default
// derivation skips loopback nameservers.
const dockerEmbeddedDNS = "127.0.0.11"

// e2eImage is the reference (repo:tag) of the image built by TestMain.
var e2eImage string

// labTLS is the certificate bundle the Orchestrator serves and the Sentinels
// trust. otherTLS shares its SAN but has a different CA, so a Sentinel
// trusting it must reject the Orchestrator.
var labTLS, otherTLS *tlstest.Bundle

// hostHTTPClient is the test host's HTTPS client. It trusts the lab CA and
// verifies against the Orchestrator IP SAN while dialing a mapped port.
var hostHTTPClient *http.Client

// TestMain builds the single Aegis image once and runs the suite.
func TestMain(m *testing.M) {
	provider, err := testcontainers.NewDockerProvider()
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: failed to create the docker provider: %v\n", err)
		os.Exit(1)
	}
	defer provider.Close()

	ref, err := provider.BuildImage(context.Background(), &testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    "../..",
			Dockerfile: "e2e/containers/Dockerfile",
			Repo:       imageRepo,
			Tag:        imageTag,
			KeepImage:  true,
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: failed to build the aegis image: %v\n", err)
		os.Exit(1)
	}

	e2eImage = ref

	if labTLS, err = tlstest.New(orchestratorIP); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: failed to generate the lab TLS bundle: %v\n", err)
		os.Exit(1)
	}

	if otherTLS, err = tlstest.New(orchestratorIP); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: failed to generate the untrusted TLS bundle: %v\n", err)
		os.Exit(1)
	}

	hostHTTPClient = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    labTLS.CertPool(),
		ServerName: orchestratorIP,
	}}}

	os.Exit(m.Run())
}

// sentinelIP returns the planned static IP of the sentinel container at index.
func sentinelIP(index int) string {
	return fmt.Sprintf("172.30.0.%d", 11+index)
}

// machineName returns the registry name assigned to the machine at index.
func machineName(index int) string {
	return fmt.Sprintf("lcc1-%03d", index+1)
}

// fleet is a per-test Aegis network on the fixed subnet plus its Orchestrator.
// The accepted-machines registry is rendered from the planned IPs and imported
// right after the Orchestrator starts, before any Sentinel boots.
type fleet struct {
	t            *testing.T
	network      *testcontainers.DockerNetwork
	machineCount int
	orchestrator testcontainers.Container
}

// newFleet creates the fleet network with the fixed IPAM subnet and registers
// its cleanup.
func newFleet(t *testing.T, machineCount int) *fleet {
	t.Helper()

	nw, err := tcnetwork.New(context.Background(),
		tcnetwork.WithDriver("bridge"),
		tcnetwork.WithIPAM(&mobynetwork.IPAM{
			Driver: "default",
			Config: []mobynetwork.IPAMConfig{{Subnet: netip.MustParsePrefix(networkSubnet)}},
		}),
	)
	if err != nil {
		t.Fatalf("failed to create the fleet network: %v", err)
	}

	testcontainers.CleanupNetwork(t, nw)

	return &fleet{t: t, network: nw, machineCount: machineCount}
}

// orchestratorOptions carries per-test overrides for the Orchestrator boot.
type orchestratorOptions struct {
	// env holds extra environment variables merged over the defaults.
	env map[string]string
}

// startOrchestrator boots the real Orchestrator container on the fleet network
// with the planned static IP, the injected lab key and its API port published
// to the host, waits for it to serve /health, then imports the machines
// registry with no labs so each test links its own groups.
func (f *fleet) startOrchestrator(t *testing.T, opts ...orchestratorOptions) testcontainers.Container {
	t.Helper()

	env := map[string]string{
		"AEGIS_LAB_KEY":             labKeyPath,
		"AEGIS_SESSION_SECRET":      sessionSecret,
		"AEGIS_DB":                  "/home/nonroot/aegis.db",
		"AEGIS_GRPC_ADDR":           ":9090",
		"AEGIS_TLS_CERT":            tlsCertPath,
		"AEGIS_TLS_KEY":             tlsKeyPath,
		"AEGIS_ADMIN_PASSWORD_FILE": adminPasswordPath,
		// Discovery is off by default, so no test but the discovery one
		// starts Chromium; that test turns it back on.
		"AEGIS_DISCOVERY_ENABLED": "false",
	}
	for _, opt := range opts {
		for key, value := range opt.env {
			env[key] = value
		}
	}

	c, err := testcontainers.Run(context.Background(), e2eImage,
		testcontainers.WithEnv(env),
		testcontainers.WithFiles(
			injectedFile(labKeyPath, validLabKeyHex+"\n"),
			injectedFile(tlsCertPath, string(labTLS.CertPEM)),
			injectedFile(tlsKeyPath, string(labTLS.KeyPEM)),
			injectedFile(adminPasswordPath, adminPassword+"\n"),
		),
		testcontainers.WithExposedPorts(orchestratorPort, orchestratorGRPCPort),
		testcontainers.WithWaitStrategyAndDeadline(readyTimeout,
			wait.ForHTTP("/health").WithPort(orchestratorPort).
				WithTLS(true, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: labTLS.CertPool(), ServerName: orchestratorIP})),
		tcnetwork.WithNetwork(resolvableDomains, f.network),
		withStaticIP(f.network.Name, orchestratorIP),
	)
	if err != nil {
		t.Fatalf("failed to start the orchestrator: %v", err)
	}

	t.Cleanup(func() {
		if err := c.Terminate(context.Background()); err != nil {
			t.Errorf("failed to terminate the orchestrator: %v", err)
		}
	})

	f.orchestrator = c
	f.importRegistry(t)

	return c
}

// importRegistry posts the accepted-machines registry, rendered from the
// planned Sentinel IPs with an empty lab column, to POST /machines/import.
func (f *fleet) importRegistry(t *testing.T) {
	t.Helper()

	registry := "ip,name,lab\n"
	for i := 0; i < f.machineCount; i++ {
		registry += fmt.Sprintf("%s,%s,\n", sentinelIP(i), machineName(i))
	}

	resp := f.adminRequest(t, http.MethodPost, "/machines/import", "text/csv", strings.NewReader(registry))
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import machines status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

// machines lists the current machine registry keyed by IP via GET /machines on
// the host-mapped port of the running Orchestrator.
func (f *fleet) machines(t *testing.T) map[string]schemas.MachineOutputSchema {
	t.Helper()

	resp := f.adminRequest(t, http.MethodGet, "/machines", "", nil)
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list machines status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	var list []schemas.MachineOutputSchema
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("failed to decode the machines payload: %v", err)
	}

	byIP := make(map[string]schemas.MachineOutputSchema, len(list))
	for _, machine := range list {
		byIP[machine.IP] = machine
	}

	return byIP
}

// injectedFile declares an in-memory file copied into the container before it
// starts. The mode is world-readable because the distroless runtime user is
// nonroot and the containers are ephemeral.
func injectedFile(containerPath, content string) testcontainers.ContainerFile {
	return testcontainers.ContainerFile{
		Reader:            strings.NewReader(content),
		ContainerFilePath: containerPath,
		FileMode:          0o644,
	}
}

// withStaticIP pins the container's address inside the named network, so the
// IP detected by the Sentinel matches the planned entry in the registry.
func withStaticIP(networkName, ip string) testcontainers.CustomizeRequestOption {
	addr := netip.MustParseAddr(ip)

	return testcontainers.WithEndpointSettingsModifier(
		func(settings map[string]*mobynetwork.EndpointSettings) {
			if settings[networkName] == nil {
				settings[networkName] = &mobynetwork.EndpointSettings{}
			}
			settings[networkName].IPAMConfig = &mobynetwork.EndpointIPAMConfig{IPv4Address: addr}
		},
	)
}

// gracefulStopTimeout bounds how long Docker waits for a SIGTERM graceful exit
// before escalating to SIGKILL.
const gracefulStopTimeout = 10 * time.Second

// exitGraceTimeout bounds how long an exited container may take to be observed
// as stopped after its process ends.
const exitGraceTimeout = 30 * time.Second

// sentinelHandle is a running Sentinel container under test.
type sentinelHandle struct {
	container testcontainers.Container
	ip        string
	name      string
}

// sentinelOptions carries per-test overrides for the Sentinel boot.
type sentinelOptions struct {
	// heartbeatInterval is injected as the Sentinel heartbeat_interval field
	// when non-empty.
	heartbeatInterval string

	// caPEM is the CA the Sentinel trusts, injected at tlsCAPath. Empty means
	// the lab CA.
	caPEM []byte
}

// startSentinel boots the real Sentinel container with the planned static IP
// at index, its lab key and JSON configuration injected in-memory, pointing at
// the Orchestrator's planned address. No wait strategy runs: the process may
// exit on purpose.
func (f *fleet) startSentinel(t *testing.T, index int, labKeyHex string, opts ...sentinelOptions) *sentinelHandle {
	t.Helper()

	interval := ""
	caPEM := labTLS.CAPEM
	for _, opt := range opts {
		if len(opt.caPEM) > 0 {
			caPEM = opt.caPEM
		}
		if opt.heartbeatInterval != "" {
			interval = fmt.Sprintf(", \"heartbeat_interval\": %q", opt.heartbeatInterval)
		}
	}

	config := fmt.Sprintf(
		`{"orchestrator_url": "https://%s:8080", "tls_ca_path": %q, "lab_key_path": %q, "propagation_address": "%s:9090", "rules_state_path": %q, "dns_upstream_servers": [%q]%s}`,
		orchestratorIP, tlsCAPath, labKeyPath, orchestratorIP, rulesStatePath, dockerEmbeddedDNS, interval)

	c, err := testcontainers.Run(context.Background(), e2eImage,
		testcontainers.WithEntrypoint("/usr/local/bin/aegis-sentinel", "--config", sentinelConfigPath),
		testcontainers.WithFiles(
			injectedFile(labKeyPath, labKeyHex+"\n"),
			injectedFile(tlsCAPath, string(caPEM)),
			injectedFile(sentinelConfigPath, config),
		),
		testcontainers.WithHostConfigModifier(func(hc *mobycontainer.HostConfig) {
			hc.CapAdd = append(hc.CapAdd, "NET_ADMIN")
		}),
		tcnetwork.WithNetwork(nil, f.network),
		withStaticIP(f.network.Name, sentinelIP(index)),
	)
	if err != nil {
		t.Fatalf("failed to start the sentinel at %s: %v", sentinelIP(index), err)
	}

	t.Cleanup(func() {
		if err := c.Terminate(context.Background()); err != nil {
			t.Errorf("failed to terminate the sentinel at %s: %v", sentinelIP(index), err)
		}
	})

	return &sentinelHandle{container: c, ip: sentinelIP(index), name: machineName(index)}
}

// logs returns the full captured output of the Sentinel container, while it
// runs and after it exits.
func (h *sentinelHandle) logs(t *testing.T) string {
	t.Helper()

	reader, err := h.container.Logs(context.Background())
	if err != nil {
		t.Fatalf("failed to read the logs of the sentinel at %s: %v", h.ip, err)
	}
	defer reader.Close()

	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("failed to read the logs of the sentinel at %s: %v", h.ip, err)
	}

	return string(out)
}

// restart starts a previously stopped Sentinel container again, reusing its
// filesystem, so persisted state survives the restart exactly as it would on a
// physical machine reboot.
func (h *sentinelHandle) restart(t *testing.T) {
	t.Helper()

	if err := h.container.Start(context.Background()); err != nil {
		t.Fatalf("failed to restart the sentinel at %s: %v", h.ip, err)
	}
}

// readContainerFile returns the full contents of one file inside the Sentinel
// container, used to inspect the persisted propagation state.
func (h *sentinelHandle) readContainerFile(t *testing.T, path string) string {
	t.Helper()

	reader, err := h.container.CopyFileFromContainer(context.Background(), path)
	if err != nil {
		t.Fatalf("failed to copy %q from the sentinel at %s: %v", path, h.ip, err)
	}
	defer reader.Close()

	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("failed to read %q from the sentinel at %s: %v", path, h.ip, err)
	}

	return string(out)
}

// waitForLog blocks until the Sentinel emits a record containing the provided
// text, failing the test when it does not within the timeout.
func (h *sentinelHandle) waitForLog(t *testing.T, needle string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(h.logs(t), needle) {
			return
		}

		time.Sleep(100 * time.Millisecond)
	}

	t.Fatalf("the sentinel at %s did not log %q within %v;\nlogs:\n%s",
		h.ip, needle, timeout, h.logs(t))
}

// stopAndExitCode stops the Sentinel the way Docker does — SIGTERM, escalating
// to SIGKILL after the graceful timeout — and returns its exit code.
func (h *sentinelHandle) stopAndExitCode(t *testing.T) int {
	t.Helper()

	timeout := gracefulStopTimeout
	if err := h.container.Stop(context.Background(), &timeout); err != nil {
		t.Fatalf("failed to stop the sentinel at %s: %v", h.ip, err)
	}

	return h.exitCode(t)
}

// exitCode blocks until the container is observed as stopped and returns the
// exit code reported by the runtime, independent of the process state on the
// host.
func (h *sentinelHandle) exitCode(t *testing.T) int {
	t.Helper()

	ctx := context.Background()
	deadline := time.Now().Add(exitGraceTimeout)
	for time.Now().Before(deadline) {
		state, err := h.container.State(ctx)
		if err != nil {
			t.Fatalf("failed to inspect the sentinel at %s: %v", h.ip, err)
		}

		if !state.Running {
			info, err := h.container.Inspect(ctx)
			if err != nil {
				t.Fatalf("failed to inspect the sentinel at %s: %v", h.ip, err)
			}

			return info.State.ExitCode
		}

		time.Sleep(100 * time.Millisecond)
	}

	t.Fatalf("the sentinel at %s did not stop within %v;\nlogs:\n%s",
		h.ip, exitGraceTimeout, h.logs(t))

	return 0
}

// waitForConnected blocks until every provided machine IP reports CONNECTED in
// the registry, reporting the full status map on timeout.
func (f *fleet) waitForConnected(t *testing.T, ips []string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		statuses := f.statuses(t)

		connected := true
		for _, ip := range ips {
			if statuses[ip] != "CONNECTED" {
				connected = false
			}
		}

		if connected {
			return
		}

		time.Sleep(500 * time.Millisecond)
	}

	t.Fatalf("the fleet did not reach CONNECTED within %v; statuses: %v", timeout, f.statuses(t))
}

// waitForDisconnected blocks until the provided machine IP reports
// DISCONNECTED in the registry, reporting the full status map on timeout.
func (f *fleet) waitForDisconnected(t *testing.T, ip string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if f.statuses(t)[ip] == "DISCONNECTED" {
			return
		}

		time.Sleep(500 * time.Millisecond)
	}

	t.Fatalf("the machine %s did not reach DISCONNECTED within %v; statuses: %v",
		ip, timeout, f.statuses(t))
}

// postHeartbeat sends a host-side heartbeat request with the provided bearer
// token to the running Orchestrator and returns the response status code.
func (f *fleet) postHeartbeat(t *testing.T, token string) int {
	t.Helper()

	ctx := context.Background()

	endpoint, err := f.orchestrator.PortEndpoint(ctx, orchestratorPort, "https")
	if err != nil {
		t.Fatalf("failed to resolve the orchestrator endpoint: %v", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/machines/heartbeat", nil)
	if err != nil {
		t.Fatalf("failed to build the heartbeat request: %v", err)
	}

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := hostHTTPClient.Do(req)
	if err != nil {
		t.Fatalf("heartbeat request failed: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode
}

// statuses maps every registry machine IP to its current status string.
func (f *fleet) statuses(t *testing.T) map[string]string {
	t.Helper()

	got := f.machines(t)

	statuses := make(map[string]string, len(got))
	for ip, machine := range got {
		statuses[ip] = machine.Status
	}

	return statuses
}

// secretNeedles are the secret materials that must never reach any log output.
var secretNeedles = []string{validLabKeyHex, wrongLabKeyHex, sessionSecret}

// secretHits returns the needles present in the provided output.
func secretHits(output string) []string {
	var hits []string

	for _, needle := range secretNeedles {
		if strings.Contains(output, needle) {
			hits = append(hits, needle)
		}
	}

	return hits
}

// assertNoSecrets fails the test when any secret material appears in the
// provided output. The reported message names only the hit count, so the
// assertion failure itself never leaks a secret.
func assertNoSecrets(t *testing.T, output string) {
	t.Helper()

	if hits := secretHits(output); len(hits) > 0 {
		t.Errorf("secret material leaked into the provided output: %d hit(s)", len(hits))
	}
}

// waitForExitCode blocks until the container is observed as stopped by the
// runtime on its own and asserts the exit code it reported.
func (h *sentinelHandle) waitForExitCode(t *testing.T, want int, timeout time.Duration) {
	t.Helper()

	ctx := context.Background()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		state, err := h.container.State(ctx)
		if err != nil {
			t.Fatalf("failed to inspect the sentinel at %s: %v", h.ip, err)
		}

		if !state.Running {
			info, err := h.container.Inspect(ctx)
			if err != nil {
				t.Fatalf("failed to inspect the sentinel at %s: %v", h.ip, err)
			}

			if info.State.ExitCode != want {
				t.Fatalf("the sentinel at %s exited with code %d, want %d;\nlogs:\n%s",
					h.ip, info.State.ExitCode, want, h.logs(t))
			}

			return
		}

		time.Sleep(100 * time.Millisecond)
	}

	t.Fatalf("the sentinel at %s did not exit within %v;\nlogs:\n%s", h.ip, timeout, h.logs(t))
}

// ============================================================================
// Orchestrator REST helpers
// ============================================================================

// orchestratorEndpoint returns the base URL of the running Orchestrator as
// reachable from the test host.
func (f *fleet) orchestratorEndpoint(t *testing.T) string {
	t.Helper()

	endpoint, err := f.orchestrator.PortEndpoint(context.Background(), orchestratorPort, "https")
	if err != nil {
		t.Fatalf("failed to resolve the orchestrator endpoint: %v", err)
	}

	return endpoint
}

// doJSON performs one request against the Orchestrator API, failing the test
// when the response is not 2xx, and decodes the body into out when provided.
func (f *fleet) doJSON(t *testing.T, method, path string, body any, out any) {
	t.Helper()

	var payload []byte
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("failed to encode the %s %s payload: %v", method, path, err)
		}

		payload = encoded
	}

	response := f.adminRequest(t, method, path, "application/json", bytes.NewReader(payload))
	defer response.Body.Close()

	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("failed to read the %s %s response: %v", method, path, err)
	}

	if response.StatusCode < 200 || response.StatusCode > 299 {
		t.Fatalf("%s %s status = %d, want 2xx; body: %s", method, path, response.StatusCode, string(raw))
	}

	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("failed to decode the %s %s response: %v; body: %s", method, path, err, string(raw))
		}
	}
}

// createPolicy registers a new policy and returns its output schema.
func (f *fleet) createPolicy(t *testing.T, name, policyType string) schemas.PolicyOutputSchema {
	t.Helper()

	var policy schemas.PolicyOutputSchema
	f.doJSON(t, http.MethodPost, "/policies", map[string]string{"name": name, "type": policyType}, &policy)

	return policy
}

// listRules returns every rule currently stored in the policy.
func (f *fleet) listRules(t *testing.T, policyID int64) []schemas.RuleOutputSchema {
	t.Helper()

	var rules []schemas.RuleOutputSchema
	f.doJSON(t, http.MethodGet, fmt.Sprintf("/policies/%d/rules", policyID), nil, &rules)

	return rules
}

// getPolicy returns the current stored representation of the policy, whose
// version bumps on every rule change and rename.
func (f *fleet) getPolicy(t *testing.T, policyID int64) schemas.PolicyOutputSchema {
	t.Helper()

	var policy schemas.PolicyOutputSchema
	f.doJSON(t, http.MethodGet, fmt.Sprintf("/policies/%d", policyID), nil, &policy)

	return policy
}

// createRule registers a new DOMAIN-valued rule within the policy.
func (f *fleet) createRule(t *testing.T, policyID int64, value string) schemas.RuleOutputSchema {
	t.Helper()

	var rule schemas.RuleOutputSchema
	f.doJSON(t, http.MethodPost, fmt.Sprintf("/policies/%d/rules", policyID),
		map[string]string{"rule_type": "DOMAIN", "value": value}, &rule)

	return rule
}

// updateRule applies a new value to an existing rule.
func (f *fleet) updateRule(t *testing.T, policyID int64, ruleID int, value string) {
	t.Helper()

	f.doJSON(t, http.MethodPatch, fmt.Sprintf("/policies/%d/rules/%d", policyID, ruleID),
		map[string]string{"value": value}, nil)
}

// createGroup registers a new logical group.
func (f *fleet) createGroup(t *testing.T, name string) schemas.GroupOutputSchema {
	t.Helper()

	var group schemas.GroupOutputSchema
	f.doJSON(t, http.MethodPost, "/groups", map[string]string{"name": name}, &group)

	return group
}

// linkMachine associates the machine with the group.
func (f *fleet) linkMachine(t *testing.T, groupName string, machineID int64) {
	t.Helper()

	f.doJSON(t, http.MethodPost, fmt.Sprintf("/groups/%s/machines", groupName),
		map[string]int64{"machine_id": machineID}, nil)
}

// linkPolicy associates the named policy with the group.
func (f *fleet) linkPolicy(t *testing.T, groupName, policyName string) {
	t.Helper()

	f.doJSON(t, http.MethodPost, fmt.Sprintf("/groups/%s/policy", groupName),
		map[string]string{"policy_name": policyName}, nil)
}

// unlinkPolicy clears the policy association of the group.
func (f *fleet) unlinkPolicy(t *testing.T, groupName string) {
	t.Helper()

	f.doJSON(t, http.MethodDelete, fmt.Sprintf("/groups/%s/policy", groupName), nil, nil)
}

// renamePolicy applies a new name to the policy.
func (f *fleet) renamePolicy(t *testing.T, policyID int64, newName string) {
	t.Helper()

	f.doJSON(t, http.MethodPatch, fmt.Sprintf("/policies/%d", policyID), map[string]string{"name": newName}, nil)
}

// deletePolicy removes the policy from the Orchestrator.
func (f *fleet) deletePolicy(t *testing.T, policyID int64) {
	t.Helper()

	f.doJSON(t, http.MethodDelete, fmt.Sprintf("/policies/%d", policyID), nil, nil)
}

// deleteGroup removes the group from the Orchestrator.
func (f *fleet) deleteGroup(t *testing.T, groupName string) {
	t.Helper()

	f.doJSON(t, http.MethodDelete, fmt.Sprintf("/groups/%s", groupName), nil, nil)
}

// machineByIP returns the registry entry of the provided machine IP.
func (f *fleet) machineByIP(t *testing.T, ip string) schemas.MachineOutputSchema {
	t.Helper()

	machine, exists := f.machines(t)[ip]
	if !exists {
		t.Fatalf("machine %s not found in the registry", ip)
	}

	return machine
}

// propagationOf reads the latest propagation state of the machine through the
// single-machine endpoint.
func (f *fleet) propagationOf(t *testing.T, machineID int64) schemas.PropagationOutputSchema {
	t.Helper()

	var propagation schemas.PropagationOutputSchema
	f.doJSON(t, http.MethodGet, fmt.Sprintf("/machines/%d/propagation", machineID), nil, &propagation)

	return propagation
}

// waitForPropagation polls the machine list until the provided condition holds
// over its latest propagation state, failing the test on timeout.
func (f *fleet) waitForPropagation(t *testing.T, ip string, want string, condition func(schemas.PropagationOutputSchema) bool) schemas.PropagationOutputSchema {
	t.Helper()

	deadline := time.Now().Add(readyTimeout)
	for {
		propagation := f.machineByIP(t, ip).Propagation
		if condition(propagation) {
			return propagation
		}

		if time.Now().After(deadline) {
			encoded, _ := json.Marshal(propagation)
			t.Fatalf("propagation of %s never reached %s within %v; latest: %s",
				ip, want, readyTimeout, string(encoded))
		}

		time.Sleep(250 * time.Millisecond)
	}
}

// login exchanges the harness admin credentials for a bearer token through
// POST /auth/login on the running Orchestrator.
func (f *fleet) login(t *testing.T) string {
	t.Helper()

	body, err := json.Marshal(schemas.LoginSchema{Username: "admin", Password: adminPassword})
	if err != nil {
		t.Fatalf("failed to encode the login payload: %v", err)
	}

	resp, err := hostHTTPClient.Post(f.orchestratorEndpoint(t)+"/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("the login request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	var out schemas.LoginOutputSchema
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("failed to decode the login response: %v", err)
	}

	return out.Token
}

// adminRequest sends one admin API request with a fresh admin token and
// returns the response for the caller to close. It logs in on every call
// because some tests shorten the session TTL, which the admin token shares.
func (f *fleet) adminRequest(t *testing.T, method, path, contentType string, body io.Reader) *http.Response {
	t.Helper()

	request, err := http.NewRequestWithContext(context.Background(), method, f.orchestratorEndpoint(t)+path, body)
	if err != nil {
		t.Fatalf("failed to build the %s %s request: %v", method, path, err)
	}

	request.Header.Set("Authorization", "Bearer "+f.login(t))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}

	response, err := hostHTTPClient.Do(request)
	if err != nil {
		t.Fatalf("the %s %s request failed: %v", method, path, err)
	}

	return response
}
