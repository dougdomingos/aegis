// Package config loads server configuration from environment variables,
// including the shared lab key and the session settings.
package config

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"dougdomingos.com/aegis/internal/common/auth"
)

const (
	// defaultSessionTTL is the default lifetime of an issued session token.
	defaultSessionTTL = "24h"

	// envLabKey is the environment variable holding the path to the file
	// containing the shared lab key.
	envLabKey = "AEGIS_LAB_KEY"

	// envSessionSecret is the environment variable holding the HMAC signing
	// secret used for session tokens.
	envSessionSecret = "AEGIS_SESSION_SECRET"

	// envSessionTTL is the environment variable overriding the default session
	// token lifetime.
	envSessionTTL = "AEGIS_SESSION_TTL"

	// envStalenessGrace is the environment variable overriding the default
	// machine staleness grace window.
	envStalenessGrace = "AEGIS_STALENESS_GRACE"

	// envGRPCAddr is the environment variable holding the address the gRPC
	// propagation server binds to.
	envGRPCAddr = "AEGIS_GRPC_ADDR"

	// defaultGRPCAddr is the address the gRPC propagation server binds to when
	// the environment does not override it.
	defaultGRPCAddr = ":9090"

	// envTLSCert is the environment variable holding the path to the PEM
	// certificate (chain) served by the HTTP and gRPC servers.
	envTLSCert = "AEGIS_TLS_CERT"

	// envTLSKey is the environment variable holding the path to the PEM private
	// key matching the certificate.
	envTLSKey = "AEGIS_TLS_KEY"

	// envTLSRequired is the environment variable toggling mandatory TLS. It
	// defaults to true.
	envTLSRequired = "AEGIS_TLS_REQUIRED"

	// envAdminUsername is the environment variable holding the username of the
	// admin account that may log in to the admin API.
	envAdminUsername = "AEGIS_ADMIN_USERNAME"

	// envAdminPasswordFile is the environment variable holding the path to the
	// file containing the admin account's password.
	envAdminPasswordFile = "AEGIS_ADMIN_PASSWORD_FILE"

	// defaultAdminUsername is the admin username used when the environment
	// does not override it.
	defaultAdminUsername = "admin"

	// defaultStalenessGrace is the default duration a machine remains displayed
	// as CONNECTED after its last heartbeat, covering three consecutive beats of
	// the default Sentinel heartbeat interval.
	defaultStalenessGrace = "90s"

	// envDiscoveryEnabled is the environment variable toggling whitelist
	// resource discovery.
	envDiscoveryEnabled = "AEGIS_DISCOVERY_ENABLED"

	// envDiscoveryRefresh is the environment variable overriding the age after
	// which a successful discovery is run again.
	envDiscoveryRefresh = "AEGIS_DISCOVERY_REFRESH"

	// envDiscoveryTick is the environment variable overriding the interval
	// between scans for stale discoveries.
	envDiscoveryTick = "AEGIS_DISCOVERY_TICK"

	// envDiscoveryRetry is the environment variable overriding the age after
	// which a failed discovery is run again.
	envDiscoveryRetry = "AEGIS_DISCOVERY_RETRY"

	// envDiscoveryChromePath is the environment variable holding the Chromium
	// executable path used by discovery.
	envDiscoveryChromePath = "AEGIS_DISCOVERY_CHROME_PATH"

	// envDiscoveryAllowPrivate is the environment variable that lets discovery
	// reach private addresses. It exists for the end-to-end suite only.
	envDiscoveryAllowPrivate = "AEGIS_DISCOVERY_ALLOW_PRIVATE"

	// defaultDiscoveryRefresh is the default age after which a successful
	// discovery is run again.
	defaultDiscoveryRefresh = "24h"

	// defaultDiscoveryTick is the default interval between scans for stale
	// discoveries.
	defaultDiscoveryTick = "15m"

	// defaultDiscoveryRetry is the default age after which a failed discovery
	// is run again.
	defaultDiscoveryRetry = "1h"
)

// Config holds the machine-related server configuration.
type Config struct {
	// LabKey is the shared HMAC key used to verify machine authentication
	// challenges.
	LabKey []byte

	// SessionSecret is the HMAC signing secret used for session tokens.
	SessionSecret string

	// SessionTTL is the lifetime of an issued session token.
	SessionTTL time.Duration

	// StalenessGrace is the duration a machine remains displayed as CONNECTED
	// after its last heartbeat.
	StalenessGrace time.Duration

	// GRPCAddr is the address the gRPC propagation server binds to.
	GRPCAddr string

	// DiscoveryEnabled toggles whitelist resource discovery.
	DiscoveryEnabled bool

	// DiscoveryRefresh is the age after which a successful discovery is run
	// again.
	DiscoveryRefresh time.Duration

	// DiscoveryTick is the interval between scans for stale discoveries.
	DiscoveryTick time.Duration

	// DiscoveryRetry is the age after which a failed discovery is run again.
	DiscoveryRetry time.Duration

	// DiscoveryChromePath is the Chromium executable path. Empty means
	// auto-detect.
	DiscoveryChromePath string

	// DiscoveryAllowPrivate lets discovery reach private addresses. It is meant
	// for the end-to-end suite only.
	DiscoveryAllowPrivate bool

	// TLS is the server TLS configuration shared by the HTTP and gRPC servers.
	// It is nil when TLS is off.
	TLS *tls.Config

	// AdminUsername is the username of the admin account that may log in to
	// the admin API.
	AdminUsername string

	// AdminPassword is the password of the admin account.
	AdminPassword []byte
}

// Load reads the machine-related configuration from environment variables and
// returns a validated Config instance.
func Load() (*Config, error) {
	labKey, err := parseLabKey(os.Getenv(envLabKey))
	if err != nil {
		return nil, err
	}

	sessionSecret := strings.TrimSpace(os.Getenv(envSessionSecret))
	if sessionSecret == "" {
		return nil, fmt.Errorf("%s is required", envSessionSecret)
	}

	sessionTTL, err := parseSessionTTL(os.Getenv(envSessionTTL))
	if err != nil {
		return nil, err
	}

	stalenessGrace, err := parseStalenessGrace(os.Getenv(envStalenessGrace))
	if err != nil {
		return nil, err
	}

	grpcAddr, err := parseGRPCAddr(os.Getenv(envGRPCAddr))
	if err != nil {
		return nil, err
	}

	tlsRequired, err := parseBool(envTLSRequired, os.Getenv(envTLSRequired), true)
	if err != nil {
		return nil, err
	}

	tlsConfig, err := parseTLS(tlsRequired, os.Getenv(envTLSCert), os.Getenv(envTLSKey))
	if err != nil {
		return nil, err
	}

	adminPassword, err := parseAdminPassword(os.Getenv(envAdminPasswordFile))
	if err != nil {
		return nil, err
	}

	adminUsername := strings.TrimSpace(os.Getenv(envAdminUsername))
	if adminUsername == "" {
		adminUsername = defaultAdminUsername
	}

	discoveryEnabled, err := parseBool(envDiscoveryEnabled, os.Getenv(envDiscoveryEnabled), true)
	if err != nil {
		return nil, err
	}

	discoveryRefresh, err := parsePositiveDuration(envDiscoveryRefresh, os.Getenv(envDiscoveryRefresh), defaultDiscoveryRefresh)
	if err != nil {
		return nil, err
	}

	discoveryTick, err := parsePositiveDuration(envDiscoveryTick, os.Getenv(envDiscoveryTick), defaultDiscoveryTick)
	if err != nil {
		return nil, err
	}

	discoveryRetry, err := parsePositiveDuration(envDiscoveryRetry, os.Getenv(envDiscoveryRetry), defaultDiscoveryRetry)
	if err != nil {
		return nil, err
	}

	discoveryAllowPrivate, err := parseBool(envDiscoveryAllowPrivate, os.Getenv(envDiscoveryAllowPrivate), false)
	if err != nil {
		return nil, err
	}

	return &Config{
		LabKey:                labKey,
		SessionSecret:         sessionSecret,
		SessionTTL:            sessionTTL,
		StalenessGrace:        stalenessGrace,
		GRPCAddr:              grpcAddr,
		DiscoveryEnabled:      discoveryEnabled,
		DiscoveryRefresh:      discoveryRefresh,
		DiscoveryTick:         discoveryTick,
		DiscoveryRetry:        discoveryRetry,
		DiscoveryChromePath:   strings.TrimSpace(os.Getenv(envDiscoveryChromePath)),
		DiscoveryAllowPrivate: discoveryAllowPrivate,
		TLS:                   tlsConfig,
		AdminUsername:         adminUsername,
		AdminPassword:         adminPassword,
	}, nil
}

// parseBool parses a boolean environment variable, falling back to the
// provided default when it is unset.
func parseBool(name, raw string, fallback bool) (bool, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return fallback, nil
	}

	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("invalid %s value %q: %w", name, value, err)
	}

	return parsed, nil
}

// parsePositiveDuration parses a duration environment variable, falling back
// to the provided default when it is unset. The duration must be positive.
func parsePositiveDuration(name, raw, fallback string) (time.Duration, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = fallback
	}

	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid %s value %q: %w", name, value, err)
	}

	if duration <= 0 {
		return 0, fmt.Errorf("invalid %s value %q: must be positive", name, value)
	}

	return duration, nil
}

// parseLabKey reads the shared lab key from the file at the provided path,
// requiring a hex-encoded value that decodes to exactly auth.LabKeyLength
// bytes.
func parseLabKey(path string) ([]byte, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("%s is required", envLabKey)
	}

	key, err := auth.ReadLabKey(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", envLabKey, err)
	}

	return key, nil
}

// parseAdminPassword reads the admin password from the file at the provided
// path, trimming one trailing line ending.
func parseAdminPassword(path string) ([]byte, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("%s is required", envAdminPasswordFile)
	}

	raw, err := os.ReadFile(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", envAdminPasswordFile, err)
	}

	password := bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r"))
	if len(password) == 0 {
		return nil, fmt.Errorf("invalid %s: the file is empty", envAdminPasswordFile)
	}

	return password, nil
}

// parseSessionTTL parses the session TTL environment variable, falling back to
// the default when it is unset.
func parseSessionTTL(raw string) (time.Duration, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = defaultSessionTTL
	}

	ttl, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid %s value %q: %w", envSessionTTL, value, err)
	}

	if ttl <= 0 {
		return 0, fmt.Errorf("invalid %s value %q: must be positive", envSessionTTL, value)
	}

	return ttl, nil
}

// parseStalenessGrace parses the staleness grace environment variable, falling
// back to the default when it is unset.
func parseStalenessGrace(raw string) (time.Duration, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = defaultStalenessGrace
	}

	grace, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid %s value %q: %w", envStalenessGrace, value, err)
	}

	if grace <= 0 {
		return 0, fmt.Errorf("invalid %s value %q: must be positive", envStalenessGrace, value)
	}

	return grace, nil
}

// parseGRPCAddr parses the gRPC bind address environment variable, falling
// back to the default when it is unset. The address must be a valid host:port
// pair with a non-empty port within [1, 65535].
func parseGRPCAddr(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return defaultGRPCAddr, nil
	}

	_, port, err := net.SplitHostPort(value)
	if err != nil {
		return "", fmt.Errorf("invalid %s value %q: %w", envGRPCAddr, value, err)
	}

	if port == "" {
		return "", fmt.Errorf("invalid %s value %q: port must not be empty", envGRPCAddr, value)
	}

	number, err := strconv.Atoi(port)
	if err != nil {
		return "", fmt.Errorf("invalid %s value %q: port must be a number", envGRPCAddr, value)
	}

	if number < 1 || number > 65535 {
		return "", fmt.Errorf("invalid %s value %q: port must be between 1 and 65535", envGRPCAddr, value)
	}

	return value, nil
}

// parseTLS builds the server TLS configuration from the certificate and key
// paths. It returns nil when TLS is not required and no path is set.
func parseTLS(required bool, certPath, keyPath string) (*tls.Config, error) {
	certPath = strings.TrimSpace(certPath)
	keyPath = strings.TrimSpace(keyPath)

	if certPath == "" && keyPath == "" && !required {
		return nil, nil
	}

	if certPath == "" {
		return nil, fmt.Errorf("%s is required", envTLSCert)
	}

	if keyPath == "" {
		return nil, fmt.Errorf("%s is required", envTLSKey)
	}

	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("invalid %s value %q: %w", envTLSCert, certPath, err)
	}

	return &tls.Config{
		Certificates: []tls.Certificate{pair},
		MinVersion:   tls.VersionTLS12,
	}, nil
}
