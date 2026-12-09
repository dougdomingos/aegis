package config_test

import (
	"bytes"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/common/tlstest"
	"dougdomingos.com/aegis/internal/orchestrator/config"
)

// validLabKey is a 32-byte key encoded as 64 hexadecimal characters.
const validLabKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// labKeyFile is the contents of a valid lab key file.
const labKeyFile = validLabKey + "\n"

// adminPassword is the admin password TestMain writes for every test.
const adminPassword = "correct-horse-battery"

// TestMain keeps the tests on plaintext by turning TLS off for the whole
// package, and clears any ambient certificate paths so the environment of the
// machine cannot leak into the tests. The TLS tests override them with t.Setenv.
// It also points AEGIS_ADMIN_PASSWORD_FILE at a valid password file, which the
// admin tests override the same way.
func TestMain(m *testing.M) {
	os.Setenv("AEGIS_TLS_REQUIRED", "false")
	os.Unsetenv("AEGIS_TLS_CERT")
	os.Unsetenv("AEGIS_TLS_KEY")
	os.Unsetenv("AEGIS_ADMIN_USERNAME")

	passwordFile, err := os.CreateTemp("", "admin-password")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create the admin password file: %v\n", err)
		os.Exit(1)
	}

	_, err = passwordFile.WriteString(adminPassword + "\n")
	passwordFile.Close()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to write the admin password file: %v\n", err)
		os.Remove(passwordFile.Name())
		os.Exit(1)
	}

	os.Setenv("AEGIS_ADMIN_PASSWORD_FILE", passwordFile.Name())
	code := m.Run()
	os.Remove(passwordFile.Name())
	os.Exit(code)
}

func TestConfig_Load_WithValidEnv_ReturnsParsedConfig(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	wantKey, _ := hex.DecodeString(validLabKey)
	if !bytes.Equal(cfg.LabKey, wantKey) {
		t.Errorf("expected lab key %x, got %x", wantKey, cfg.LabKey)
	}

	if cfg.SessionSecret != "sign-secret" {
		t.Errorf("expected session secret %q, got %q", "sign-secret", cfg.SessionSecret)
	}

	if cfg.SessionTTL != 24*time.Hour {
		t.Errorf("expected default TTL %v, got %v", 24*time.Hour, cfg.SessionTTL)
	}
}

func TestConfig_Load_WithCustomTTL_ReturnsConfiguredTTL(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_SESSION_TTL", "1h")

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.SessionTTL != time.Hour {
		t.Errorf("expected TTL %v, got %v", time.Hour, cfg.SessionTTL)
	}
}

func TestConfig_Load_WithUnsetGrace_DefaultsToNinetySeconds(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.StalenessGrace != 90*time.Second {
		t.Errorf("expected default grace %v, got %v", 90*time.Second, cfg.StalenessGrace)
	}
}

func TestConfig_Load_WithCustomGrace_ReturnsConfiguredGrace(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_STALENESS_GRACE", "10s")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.StalenessGrace != 10*time.Second {
		t.Errorf("expected grace %v, got %v", 10*time.Second, cfg.StalenessGrace)
	}
}

func TestConfig_Load_WithInvalidGrace_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		grace string
	}{
		"malformed": {grace: "soon"},
		"zero":      {grace: "0s"},
		"negative":  {grace: "-5s"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
			t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
			t.Setenv("AEGIS_STALENESS_GRACE", tc.grace)

			if _, err := config.Load(); err == nil {
				t.Errorf("expected an error for grace %q, got nil", tc.grace)
			} else if !strings.Contains(err.Error(), "AEGIS_STALENESS_GRACE") {
				t.Errorf("expected error to mention AEGIS_STALENESS_GRACE, got: %v", err)
			}
		})
	}
}

func TestConfig_Load_WithoutDiscoveryEnv_UsesDefaults(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if !cfg.DiscoveryEnabled {
		t.Error("expected discovery to be enabled by default")
	}

	if cfg.DiscoveryRefresh != 24*time.Hour {
		t.Errorf("expected refresh %v, got %v", 24*time.Hour, cfg.DiscoveryRefresh)
	}

	if cfg.DiscoveryTick != 15*time.Minute {
		t.Errorf("expected tick %v, got %v", 15*time.Minute, cfg.DiscoveryTick)
	}

	if cfg.DiscoveryRetry != time.Hour {
		t.Errorf("expected retry %v, got %v", time.Hour, cfg.DiscoveryRetry)
	}

	if cfg.DiscoveryChromePath != "" {
		t.Errorf("expected empty chrome path, got %q", cfg.DiscoveryChromePath)
	}

	if cfg.DiscoveryAllowPrivate {
		t.Error("expected private addresses to be disallowed by default")
	}
}

func TestConfig_Load_WithDiscoveryOverrides_ParsesThem(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_DISCOVERY_ENABLED", "false")
	t.Setenv("AEGIS_DISCOVERY_REFRESH", "2h")
	t.Setenv("AEGIS_DISCOVERY_TICK", "30s")
	t.Setenv("AEGIS_DISCOVERY_RETRY", "10m")
	t.Setenv("AEGIS_DISCOVERY_CHROME_PATH", "/usr/bin/chromium")
	t.Setenv("AEGIS_DISCOVERY_ALLOW_PRIVATE", "true")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.DiscoveryEnabled {
		t.Error("expected discovery to be disabled")
	}

	if cfg.DiscoveryRefresh != 2*time.Hour {
		t.Errorf("expected refresh %v, got %v", 2*time.Hour, cfg.DiscoveryRefresh)
	}

	if cfg.DiscoveryTick != 30*time.Second {
		t.Errorf("expected tick %v, got %v", 30*time.Second, cfg.DiscoveryTick)
	}

	if cfg.DiscoveryRetry != 10*time.Minute {
		t.Errorf("expected retry %v, got %v", 10*time.Minute, cfg.DiscoveryRetry)
	}

	if cfg.DiscoveryChromePath != "/usr/bin/chromium" {
		t.Errorf("expected chrome path %q, got %q", "/usr/bin/chromium", cfg.DiscoveryChromePath)
	}

	if !cfg.DiscoveryAllowPrivate {
		t.Error("expected private addresses to be allowed")
	}
}

func TestConfig_Load_WithInvalidDiscoveryDurations_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		variable string
		value    string
	}{
		"refresh malformed": {variable: "AEGIS_DISCOVERY_REFRESH", value: "soon"},
		"refresh negative":  {variable: "AEGIS_DISCOVERY_REFRESH", value: "-1h"},
		"tick malformed":    {variable: "AEGIS_DISCOVERY_TICK", value: "soon"},
		"tick negative":     {variable: "AEGIS_DISCOVERY_TICK", value: "-1h"},
		"retry malformed":   {variable: "AEGIS_DISCOVERY_RETRY", value: "soon"},
		"retry negative":    {variable: "AEGIS_DISCOVERY_RETRY", value: "-1h"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
			t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
			t.Setenv(tc.variable, tc.value)

			if _, err := config.Load(); err == nil {
				t.Errorf("expected an error for %s=%q, got nil", tc.variable, tc.value)
			} else if !strings.Contains(err.Error(), tc.variable) {
				t.Errorf("expected error to mention %s, got: %v", tc.variable, err)
			}
		})
	}
}

func TestConfig_Load_WithInvalidDiscoveryEnabled_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_DISCOVERY_ENABLED", "maybe")

	_, err := config.Load()

	if err == nil {
		t.Fatal("expected an error for an invalid AEGIS_DISCOVERY_ENABLED, got nil")
	}

	if !strings.Contains(err.Error(), "AEGIS_DISCOVERY_ENABLED") {
		t.Errorf("expected error to mention AEGIS_DISCOVERY_ENABLED, got: %v", err)
	}
}

func TestConfig_Load_WithoutLabKey_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	_, err := config.Load()

	if err == nil {
		t.Error("expected an error for missing lab key, got nil")
	}
}

func TestConfig_Load_WithMissingLabKeyFile_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", filepath.Join(t.TempDir(), "does-not-exist.key"))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	_, err := config.Load()

	if err == nil {
		t.Error("expected an error for a missing lab key file, got nil")
	}
}

func TestConfig_Load_WithNonHexLabKeyFile_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, "not-hex\n"))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	_, err := config.Load()

	if err == nil {
		t.Error("expected an error for a non-hex lab key file, got nil")
	}
}

func TestConfig_Load_WithWrongSizeLabKeyFile_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, "0123456789abcdef\n"))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	_, err := config.Load()

	if err == nil {
		t.Error("expected an error for a lab key file that is not 32 bytes, got nil")
	}
}

func TestConfig_Load_WithoutSessionSecret_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))

	_, err := config.Load()

	if err == nil {
		t.Error("expected an error for missing session secret, got nil")
	}
}

func TestConfig_Load_WithInvalidTTL_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_SESSION_TTL", "soon")

	_, err := config.Load()

	if err == nil {
		t.Error("expected an error for invalid TTL, got nil")
	}
}

func TestConfig_Load_WithoutGRPCAddr_DefaultsToPort9090(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.GRPCAddr != ":9090" {
		t.Errorf("expected default gRPC address %q, got %q", ":9090", cfg.GRPCAddr)
	}
}

func TestConfig_Load_WithGRPCAddr_ReturnsConfiguredAddress(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_GRPC_ADDR", "10.0.0.5:9091")

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.GRPCAddr != "10.0.0.5:9091" {
		t.Errorf("expected gRPC address %q, got %q", "10.0.0.5:9091", cfg.GRPCAddr)
	}
}

func TestConfig_Load_WithInvalidGRPCAddr_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		addr string
	}{
		"no colon":     {addr: "9090"},
		"empty host":   {addr: ":abc"},
		"port too big": {addr: ":70000"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
			t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
			t.Setenv("AEGIS_GRPC_ADDR", tc.addr)

			if _, err := config.Load(); err == nil {
				t.Errorf("expected an error for gRPC address %q, got nil", tc.addr)
			}
		})
	}
}

func TestConfig_Load_WithTLSCertAndKey_ReturnsTLSConfig(t *testing.T) {
	bundle := writeTLSBundle(t)
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_TLS_REQUIRED", "true")
	t.Setenv("AEGIS_TLS_CERT", bundle.CertPath)
	t.Setenv("AEGIS_TLS_KEY", bundle.KeyPath)

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.TLS == nil {
		t.Fatalf("expected a TLS config, got nil")
	}

	if len(cfg.TLS.Certificates) != 1 {
		t.Errorf("expected 1 certificate, got %d", len(cfg.TLS.Certificates))
	}

	if cfg.TLS.MinVersion != tls.VersionTLS12 {
		t.Errorf("expected min version TLS 1.2, got %#x", cfg.TLS.MinVersion)
	}
}

func TestConfig_Load_TLSRequiredWithoutFiles_ReturnsError(t *testing.T) {
	bundle := writeTLSBundle(t)

	cases := map[string]struct {
		cert    string
		key     string
		wantErr string
	}{
		"no cert": {key: bundle.KeyPath, wantErr: "AEGIS_TLS_CERT is required"},
		"no key":  {cert: bundle.CertPath, wantErr: "AEGIS_TLS_KEY is required"},
		"neither": {wantErr: "AEGIS_TLS_CERT is required"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
			t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
			t.Setenv("AEGIS_TLS_REQUIRED", "true")
			t.Setenv("AEGIS_TLS_CERT", tc.cert)
			t.Setenv("AEGIS_TLS_KEY", tc.key)

			_, err := config.Load()

			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}

func TestConfig_Load_WithInvalidTLSFiles_ReturnsError(t *testing.T) {
	bundleA := writeTLSBundle(t)
	bundleB := writeTLSBundle(t)
	garbageKey := writeTempFile(t, "not a pem key")

	cases := map[string]struct {
		cert string
		key  string
	}{
		"missing cert file": {cert: filepath.Join(t.TempDir(), "missing.pem"), key: bundleA.KeyPath},
		"mismatched pair":   {cert: bundleA.CertPath, key: bundleB.KeyPath},
		"garbage key":       {cert: bundleA.CertPath, key: garbageKey},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
			t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
			t.Setenv("AEGIS_TLS_REQUIRED", "true")
			t.Setenv("AEGIS_TLS_CERT", tc.cert)
			t.Setenv("AEGIS_TLS_KEY", tc.key)

			_, err := config.Load()

			if err == nil || !strings.Contains(err.Error(), "invalid AEGIS_TLS_CERT") {
				t.Errorf("expected error containing %q, got: %v", "invalid AEGIS_TLS_CERT", err)
			}
		})
	}
}

func TestConfig_Load_TLSOptionalWithoutFiles_ReturnsNilTLS(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_TLS_REQUIRED", "false")

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.TLS != nil {
		t.Errorf("expected nil TLS config, got %v", cfg.TLS)
	}
}

func TestConfig_Load_TLSOptionalWithFiles_ReturnsTLSConfig(t *testing.T) {
	bundle := writeTLSBundle(t)
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_TLS_REQUIRED", "false")
	t.Setenv("AEGIS_TLS_CERT", bundle.CertPath)
	t.Setenv("AEGIS_TLS_KEY", bundle.KeyPath)

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if cfg.TLS == nil {
		t.Errorf("expected a TLS config, got nil")
	}
}

func TestConfig_Load_TLSOptionalWithOnlyOnePath_ReturnsError(t *testing.T) {
	bundle := writeTLSBundle(t)
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_TLS_REQUIRED", "false")
	t.Setenv("AEGIS_TLS_CERT", bundle.CertPath)

	_, err := config.Load()

	if err == nil || !strings.Contains(err.Error(), "AEGIS_TLS_KEY is required") {
		t.Errorf("expected error containing %q, got: %v", "AEGIS_TLS_KEY is required", err)
	}
}

func TestConfig_Load_WithInvalidTLSRequired_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_TLS_REQUIRED", "maybe")

	if _, err := config.Load(); err == nil {
		t.Errorf("expected an error for AEGIS_TLS_REQUIRED=maybe, got nil")
	}
}

func TestConfig_Load_WithoutAdminUsername_DefaultsToAdmin(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if cfg.AdminUsername != "admin" {
		t.Errorf("expected admin username %q, got %q", "admin", cfg.AdminUsername)
	}
	if string(cfg.AdminPassword) != adminPassword {
		t.Errorf("expected the admin password from the file, got %q", cfg.AdminPassword)
	}
}

func TestConfig_Load_WithAdminUsername_ReturnsConfiguredUsername(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_ADMIN_USERNAME", "  lab-admin ")

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if cfg.AdminUsername != "lab-admin" {
		t.Errorf("expected admin username %q, got %q", "lab-admin", cfg.AdminUsername)
	}
}

func TestConfig_Load_WithoutAdminPasswordFile_ReturnsError(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_ADMIN_PASSWORD_FILE", "")

	_, err := config.Load()

	if err == nil || !strings.Contains(err.Error(), "AEGIS_ADMIN_PASSWORD_FILE is required") {
		t.Errorf("expected an AEGIS_ADMIN_PASSWORD_FILE is required error, got: %v", err)
	}
}

func TestConfig_Load_WithInvalidAdminPasswordFile_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		path func(t *testing.T) string
	}{
		"missing file": {path: func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") }},
		"only newline": {path: func(t *testing.T) string { return writeTempFile(t, "\n") }},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
			t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
			t.Setenv("AEGIS_ADMIN_PASSWORD_FILE", tc.path(t))

			_, err := config.Load()

			if err == nil || !strings.Contains(err.Error(), "AEGIS_ADMIN_PASSWORD_FILE") {
				t.Errorf("expected an error naming AEGIS_ADMIN_PASSWORD_FILE, got: %v", err)
			}
		})
	}
}

func TestConfig_Load_WithCRLFPasswordFile_TrimsLineEnding(t *testing.T) {
	t.Setenv("AEGIS_LAB_KEY", writeTempFile(t, labKeyFile))
	t.Setenv("AEGIS_SESSION_SECRET", "sign-secret")
	t.Setenv("AEGIS_ADMIN_PASSWORD_FILE", writeTempFile(t, "s3cret-pass\r\n"))

	cfg, err := config.Load()

	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if string(cfg.AdminPassword) != "s3cret-pass" {
		t.Errorf("expected admin password %q, got %q", "s3cret-pass", cfg.AdminPassword)
	}
}

// writeTLSBundle generates a certificate bundle and writes its files to a
// temporary directory.
func writeTLSBundle(t *testing.T) *tlstest.Bundle {
	t.Helper()

	bundle, err := tlstest.New("127.0.0.1")
	if err != nil {
		t.Fatalf("failed to create TLS bundle: %v", err)
	}

	if err := bundle.WriteFiles(t.TempDir()); err != nil {
		t.Fatalf("failed to write TLS bundle: %v", err)
	}

	return bundle
}

// writeTempFile writes content to a temporary file and returns its path.
func writeTempFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("failed to write temp file: %v", err)
	}

	return path
}
