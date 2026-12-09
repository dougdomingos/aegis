package config_test

import (
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"log/slog"

	"dougdomingos.com/aegis/internal/common/tlstest"
	"dougdomingos.com/aegis/internal/sentinel/config"
	"dougdomingos.com/aegis/internal/sentinel/logging"
)

// validLabKey is a 32-byte key encoded as 64 uppercase hexadecimal
// characters, to pin that uppercase hex and a trailing newline are accepted.
const validLabKey = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"

// labKeyFile is the contents of a valid lab key file.
const labKeyFile = validLabKey + "\n"

// resolvConfFixture is the contents of the resolv.conf fixture that replaces the
// host file for the whole test run, keeping default upstream resolution hermetic.
const resolvConfFixture = "# fixture\nnameserver 10.0.0.1\nnameserver 10.0.0.2\n"

// TestMain points the default resolv.conf path at a fixture for the whole run so
// tests never depend on the host's DNS configuration.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "config-test")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create resolv.conf fixture directory: %v\n", err)
		os.Exit(1)
	}

	path := filepath.Join(dir, "resolv.conf")
	if err := os.WriteFile(path, []byte(resolvConfFixture), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "failed to write resolv.conf fixture: %v\n", err)
		os.RemoveAll(dir)
		os.Exit(1)
	}

	config.ResolvConfPath = path
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestConfig_Load_WithValidFile_ReturnsParsedConfig(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.OrchestratorURL.String() != "http://10.0.0.5:8080" {
		t.Errorf("cfg.OrchestratorURL = %q, want http://10.0.0.5:8080", cfg.OrchestratorURL.String())
	}

	if len(cfg.LabKey) != 32 {
		t.Fatalf("len(cfg.LabKey) = %d, want 32", len(cfg.LabKey))
	}

	expectedKey := decodeHex(t, validLabKey)
	if string(cfg.LabKey) != string(expectedKey) {
		t.Errorf("cfg.LabKey = %x, want %x", cfg.LabKey, expectedKey)
	}

	if cfg.RequestTimeout != 10*time.Second {
		t.Errorf("cfg.RequestTimeout = %v, want 10s", cfg.RequestTimeout)
	}

	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("cfg.LogLevel = %v, want info", cfg.LogLevel)
	}

	if cfg.LogFormat != logging.FormatText {
		t.Errorf("cfg.LogFormat = %q, want text", cfg.LogFormat)
	}
}

func TestConfig_Load_PropagationAddress_UnsetField_DefaultsToOrchestratorHostPort9090(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.PropagationAddress != "10.0.0.5:9090" {
		t.Errorf("cfg.PropagationAddress = %q, want %q", cfg.PropagationAddress, "10.0.0.5:9090")
	}
}

func TestConfig_Load_PropagationAddress_ValidValue_ReturnsConfiguredAddress(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `", "propagation_address": "172.30.0.10:9091"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.PropagationAddress != "172.30.0.10:9091" {
		t.Errorf("cfg.PropagationAddress = %q, want %q", cfg.PropagationAddress, "172.30.0.10:9091")
	}
}

func TestConfig_Load_PropagationAddress_InvalidValues_ReturnError(t *testing.T) {
	cases := map[string]struct {
		address string
	}{
		"no port":    {address: "10.0.0.5"},
		"bad port":   {address: "10.0.0.5:abc"},
		"empty host": {address: ":9090"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `", "propagation_address": "` + tc.address + `"}`

			if _, err := config.Load(writeTempConfig(t, document)); err == nil {
				t.Errorf("expected an error for propagation address %q, got nil", tc.address)
			}
		})
	}
}

func TestConfig_Load_RulesStatePath_UnsetField_DefaultsToVarLibAegis(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.RulesStatePath != "/var/lib/aegis/rules.json" {
		t.Errorf("cfg.RulesStatePath = %q, want %q", cfg.RulesStatePath, "/var/lib/aegis/rules.json")
	}
}

func TestConfig_Load_RulesStatePath_ValidValue_ReturnsConfiguredPath(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `", "rules_state_path": "/tmp/aegis-rules.json"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.RulesStatePath != "/tmp/aegis-rules.json" {
		t.Errorf("cfg.RulesStatePath = %q, want %q", cfg.RulesStatePath, "/tmp/aegis-rules.json")
	}
}

func TestConfig_Load_WithOptionalFields_ReturnsConfiguredValues(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{
		"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
		"lab_key_path": "` + keyPath + `",
		"request_timeout": "5s",
		"log_level": "debug",
		"log_format": "json"
	}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.RequestTimeout != 5*time.Second {
		t.Errorf("cfg.RequestTimeout = %v, want 5s", cfg.RequestTimeout)
	}

	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("cfg.LogLevel = %v, want debug", cfg.LogLevel)
	}

	if cfg.LogFormat != logging.FormatJSON {
		t.Errorf("cfg.LogFormat = %q, want json", cfg.LogFormat)
	}
}

func TestConfig_Load_WithMissingFile_ReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")

	if _, err := config.Load(path); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_WithMalformedJSON_ReturnsError(t *testing.T) {
	if _, err := config.Load(writeTempConfig(t, "{")); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_WithUnknownField_ReturnsError(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `", "unknown_field": true}`

	if _, err := config.Load(writeTempConfig(t, document)); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_WithInvalidOrchestratorURL_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		url string
	}{
		"empty":              {url: ""},
		"malformed":          {url: "://bad"},
		"unsupported scheme": {url: "ftp://10.0.0.5"},
		"missing host":       {url: "http://"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{"orchestrator_url": "` + tc.url + `", "lab_key_path": "` + keyPath + `"}`

			if _, err := config.Load(writeTempConfig(t, document)); err == nil {
				t.Errorf("config.Load() error = nil, want error")
			}
		})
	}
}

func TestConfig_Load_WithInvalidLabKey_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		keyPath string
	}{
		"empty path":   {keyPath: ""},
		"missing file": {keyPath: filepath.Join(t.TempDir(), "missing.key")},
		"non-hex":      {keyPath: writeTempFile(t, "not-hex")},
		"wrong size":   {keyPath: writeTempFile(t, "0123456789abcdef")},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + tc.keyPath + `"}`

			if _, err := config.Load(writeTempConfig(t, document)); err == nil {
				t.Errorf("config.Load() error = nil, want error")
			}
		})
	}
}

func TestConfig_Load_WithInvalidRequestTimeout_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		timeout string
	}{
		"malformed": {timeout: "soon"},
		"zero":      {timeout: "0s"},
		"negative":  {timeout: "-1s"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{
				"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
				"lab_key_path": "` + keyPath + `",
				"request_timeout": "` + tc.timeout + `"
			}`

			if _, err := config.Load(writeTempConfig(t, document)); err == nil {
				t.Errorf("config.Load() error = nil, want error")
			}
		})
	}
}

func TestConfig_Load_WithInvalidLogLevel_ReturnsError(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{
		"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
		"lab_key_path": "` + keyPath + `",
		"log_level": "verbose"
	}`

	if _, err := config.Load(writeTempConfig(t, document)); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_WithInvalidLogFormat_ReturnsError(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{
		"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
		"lab_key_path": "` + keyPath + `",
		"log_format": "xml"
	}`

	if _, err := config.Load(writeTempConfig(t, document)); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_HeartbeatInterval_UnsetField_DefaultsTo30Seconds(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{
		"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
		"lab_key_path": "` + keyPath + `"
	}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.HeartbeatInterval != 30*time.Second {
		t.Errorf("cfg.HeartbeatInterval = %v, want 30s", cfg.HeartbeatInterval)
	}
}

func TestConfig_Load_HeartbeatInterval_ValidValue_ReturnsParsedDuration(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{
		"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
		"lab_key_path": "` + keyPath + `",
		"heartbeat_interval": "5s"
	}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.HeartbeatInterval != 5*time.Second {
		t.Errorf("cfg.HeartbeatInterval = %v, want 5s", cfg.HeartbeatInterval)
	}
}

func TestConfig_Load_HeartbeatInterval_InvalidValues_ReturnError(t *testing.T) {
	cases := map[string]struct {
		interval string
	}{
		"malformed":                {interval: "soon"},
		"zero":                     {interval: "0s"},
		"negative":                 {interval: "-5s"},
		"exceeds staleness grace":  {interval: "2m"},
		"equal to staleness grace": {interval: "90s"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{
				"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
				"lab_key_path": "` + keyPath + `",
				"heartbeat_interval": "` + tc.interval + `"
			}`

			_, err := config.Load(writeTempConfig(t, document))
			if err == nil {
				t.Fatalf("config.Load() error = nil, want error")
			}

			if !strings.Contains(err.Error(), "heartbeat_interval") {
				t.Errorf("config.Load() error = %v, want mention of heartbeat_interval", err)
			}
		})
	}
}

func TestConfig_Load_WithFilteringDefaults_AppliesDefaults(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if !cfg.FilteringEnabled {
		t.Errorf("cfg.FilteringEnabled = false, want true")
	}

	if cfg.DNSListenAddress != "127.0.0.1:53" {
		t.Errorf("cfg.DNSListenAddress = %q, want %q", cfg.DNSListenAddress, "127.0.0.1:53")
	}

	expectedUpstreams := []string{"10.0.0.1", "10.0.0.2"}
	if fmt.Sprint(cfg.DNSUpstreamServers) != fmt.Sprint(expectedUpstreams) {
		t.Errorf("cfg.DNSUpstreamServers = %v, want %v", cfg.DNSUpstreamServers, expectedUpstreams)
	}

	if cfg.NftBinaryPath != "nft" {
		t.Errorf("cfg.NftBinaryPath = %q, want %q", cfg.NftBinaryPath, "nft")
	}
}

func TestConfig_Load_WithFilteringOverrides_AppliesProvidedValues(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{
		"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
		"lab_key_path": "` + keyPath + `",
		"filtering_enabled": "false",
		"dns_listen_address": "10.0.0.5:5353",
		"dns_upstream_servers": ["1.1.1.1", "8.8.8.8"],
		"nft_binary_path": "/usr/sbin/nft"
	}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.FilteringEnabled {
		t.Errorf("cfg.FilteringEnabled = true, want false")
	}

	if cfg.DNSListenAddress != "10.0.0.5:5353" {
		t.Errorf("cfg.DNSListenAddress = %q, want %q", cfg.DNSListenAddress, "10.0.0.5:5353")
	}

	expectedUpstreams := []string{"1.1.1.1", "8.8.8.8"}
	if fmt.Sprint(cfg.DNSUpstreamServers) != fmt.Sprint(expectedUpstreams) {
		t.Errorf("cfg.DNSUpstreamServers = %v, want %v", cfg.DNSUpstreamServers, expectedUpstreams)
	}

	if cfg.NftBinaryPath != "/usr/sbin/nft" {
		t.Errorf("cfg.NftBinaryPath = %q, want %q", cfg.NftBinaryPath, "/usr/sbin/nft")
	}
}

func TestConfig_Load_WithInvalidDNSListenAddress_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		address string
	}{
		"no port":  {address: "127.0.0.1"},
		"bad port": {address: "127.0.0.1:abc"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{
				"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
				"lab_key_path": "` + keyPath + `",
				"dns_listen_address": "` + tc.address + `",
				"dns_upstream_servers": ["1.1.1.1"]
			}`

			if _, err := config.Load(writeTempConfig(t, document)); err == nil {
				t.Errorf("config.Load() error = nil, want error")
			}
		})
	}
}

func TestConfig_Load_WithInvalidDNSUpstream_ReturnsError(t *testing.T) {
	cases := map[string]struct {
		upstream string
	}{
		"hostname":  {upstream: "dns.example.com"},
		"host:port": {upstream: "1.1.1.1:53"},
		"empty":     {upstream: ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{
				"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true",
				"lab_key_path": "` + keyPath + `",
				"dns_listen_address": "127.0.0.1:53",
				"dns_upstream_servers": ["` + tc.upstream + `"]
			}`

			if _, err := config.Load(writeTempConfig(t, document)); err == nil {
				t.Errorf("config.Load() error = nil, want error")
			}
		})
	}
}

func TestConfig_Load_WithLoopbackOnlyResolvConf_ReturnsError(t *testing.T) {
	useResolvConfPath(t, writeTempFile(t, "nameserver 127.0.0.53\nnameserver ::1\n"))
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	if _, err := config.Load(writeTempConfig(t, document)); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_WithMixedResolvConf_KeepsOnlyNonLoopbackNameservers(t *testing.T) {
	useResolvConfPath(t, writeTempFile(t, "nameserver 127.0.0.53\nnameserver 192.168.1.1\nnameserver ::1\n"))
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	expectedUpstreams := []string{"192.168.1.1"}
	if fmt.Sprint(cfg.DNSUpstreamServers) != fmt.Sprint(expectedUpstreams) {
		t.Errorf("cfg.DNSUpstreamServers = %v, want %v", cfg.DNSUpstreamServers, expectedUpstreams)
	}
}

func TestConfig_Load_WithMissingResolvConf_ReturnsError(t *testing.T) {
	useResolvConfPath(t, filepath.Join(t.TempDir(), "missing.conf"))
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	if _, err := config.Load(writeTempConfig(t, document)); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_WithResolvConfWithoutNameservers_ReturnsError(t *testing.T) {
	useResolvConfPath(t, writeTempFile(t, "# no servers\nsearch example.com\n"))
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"}`

	if _, err := config.Load(writeTempConfig(t, document)); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

func TestConfig_Load_WithFilteringDisabledAndMissingResolvConf_SkipsResolvConf(t *testing.T) {
	useResolvConfPath(t, filepath.Join(t.TempDir(), "missing.conf"))
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `", "filtering_enabled": "false"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.DNSUpstreamServers != nil {
		t.Errorf("cfg.DNSUpstreamServers = %v, want nil", cfg.DNSUpstreamServers)
	}
}

func TestConfig_Load_WithExplicitLoopbackUpstream_KeepsValue(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `", "dns_upstream_servers": ["127.0.0.1"]}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	expectedUpstreams := []string{"127.0.0.1"}
	if fmt.Sprint(cfg.DNSUpstreamServers) != fmt.Sprint(expectedUpstreams) {
		t.Errorf("cfg.DNSUpstreamServers = %v, want %v", cfg.DNSUpstreamServers, expectedUpstreams)
	}
}

func TestConfig_Load_WithHTTPSAndCA_ReturnsTLSConfig(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	caPath := writeCA(t)
	document := `{"orchestrator_url": "https://10.0.0.5:8443", "lab_key_path": "` + keyPath + `", "tls_ca_path": "` + caPath + `"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.TLS == nil {
		t.Fatalf("cfg.TLS = nil, want a TLS configuration")
	}

	if cfg.TLS.RootCAs == nil {
		t.Errorf("cfg.TLS.RootCAs = nil, want the configured CA pool")
	}

	if cfg.TLS.ServerName != "" {
		t.Errorf("cfg.TLS.ServerName = %q, want empty", cfg.TLS.ServerName)
	}

	if cfg.TLS.MinVersion != tls.VersionTLS12 {
		t.Errorf("cfg.TLS.MinVersion = %d, want %d", cfg.TLS.MinVersion, tls.VersionTLS12)
	}
}

func TestConfig_Load_WithTLSServerName_SetsServerName(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	caPath := writeCA(t)
	document := `{"orchestrator_url": "https://10.0.0.5:8443", "lab_key_path": "` + keyPath + `", "tls_ca_path": "` + caPath + `", "tls_server_name": "aegis.lab.local"}`

	cfg, err := config.Load(writeTempConfig(t, document))
	if err != nil {
		t.Fatalf("config.Load() error = %v, want nil", err)
	}

	if cfg.TLS == nil {
		t.Fatalf("cfg.TLS = nil, want a TLS configuration")
	}

	if cfg.TLS.ServerName != "aegis.lab.local" {
		t.Errorf("cfg.TLS.ServerName = %q, want aegis.lab.local", cfg.TLS.ServerName)
	}
}

func TestConfig_Load_WithHTTPWithoutAllowInsecure_ReturnsError(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "lab_key_path": "` + keyPath + `"}`

	_, err := config.Load(writeTempConfig(t, document))
	if err == nil {
		t.Fatalf("config.Load() error = nil, want error")
	}

	want := "orchestrator_url must use https unless allow_insecure is true"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("config.Load() error = %q, want it to contain %q", err.Error(), want)
	}
}

func TestConfig_Load_WithHTTPAndAllowInsecure_ReturnsNilTLS(t *testing.T) {
	caPath := writeCA(t)
	cases := map[string]struct {
		extra string
	}{
		"without CA": {extra: ``},
		"with CA":    {extra: `, "tls_ca_path": "` + caPath + `"`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "true", "lab_key_path": "` + keyPath + `"` + tc.extra + `}`

			cfg, err := config.Load(writeTempConfig(t, document))
			if err != nil {
				t.Fatalf("config.Load() error = %v, want nil", err)
			}

			if cfg.TLS != nil {
				t.Errorf("cfg.TLS = %v, want nil", cfg.TLS)
			}
		})
	}
}

func TestConfig_Load_WithInvalidTLSCA_ReturnError(t *testing.T) {
	cases := map[string]struct {
		caPath  func(t *testing.T) string
		wantErr string
	}{
		"https without CA": {
			caPath:  func(t *testing.T) string { return "" },
			wantErr: "tls_ca_path is required",
		},
		"missing CA file": {
			caPath:  func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing.pem") },
			wantErr: "invalid tls_ca_path",
		},
		"CA file without PEM": {
			caPath:  func(t *testing.T) string { return writeTempFile(t, "not a cert") },
			wantErr: "invalid tls_ca_path",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			keyPath := writeTempFile(t, labKeyFile)
			document := `{"orchestrator_url": "https://10.0.0.5:8443", "lab_key_path": "` + keyPath + `", "tls_ca_path": "` + tc.caPath(t) + `"}`

			_, err := config.Load(writeTempConfig(t, document))
			if err == nil {
				t.Fatalf("config.Load() error = nil, want error")
			}

			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("config.Load() error = %q, want it to contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestConfig_Load_WithInvalidAllowInsecure_ReturnsError(t *testing.T) {
	keyPath := writeTempFile(t, labKeyFile)
	document := `{"orchestrator_url": "http://10.0.0.5:8080", "allow_insecure": "yes please", "lab_key_path": "` + keyPath + `"}`

	if _, err := config.Load(writeTempConfig(t, document)); err == nil {
		t.Errorf("config.Load() error = nil, want error")
	}
}

// decodeHex decodes the provided hexadecimal string, failing the test on a
// malformed value.
func decodeHex(t *testing.T, value string) []byte {
	t.Helper()

	key, err := hex.DecodeString(value)
	if err != nil {
		t.Fatalf("failed to decode hexadecimal value: %v", err)
	}

	return key
}

// writeTempFile writes the provided contents to a file in a temporary
// directory and returns its path.
func writeTempFile(t *testing.T, contents string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "lab.key")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("failed to write temporary file: %v", err)
	}

	return path
}

// writeTempConfig writes the provided JSON document to a file in a temporary
// directory and returns its path.
func writeTempConfig(t *testing.T, document string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "sentinel.json")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatalf("failed to write temporary configuration: %v", err)
	}

	return path
}

// useResolvConfPath points config.ResolvConfPath at the provided path and
// restores the previous path when the test ends.
func useResolvConfPath(t *testing.T, path string) {
	t.Helper()

	previous := config.ResolvConfPath
	t.Cleanup(func() { config.ResolvConfPath = previous })

	config.ResolvConfPath = path
}

// writeCA writes a freshly generated CA certificate to a temporary directory
// and returns its path.
func writeCA(t *testing.T) string {
	t.Helper()

	bundle, err := tlstest.New("10.0.0.5")
	if err != nil {
		t.Fatalf("failed to generate TLS bundle: %v", err)
	}

	if err := bundle.WriteFiles(t.TempDir()); err != nil {
		t.Fatalf("failed to write TLS bundle: %v", err)
	}

	return bundle.CAPath
}
