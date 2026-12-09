// Package auth issues and verifies the bearer tokens that protect the
// Orchestrator's admin API.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dougdomingos.com/aegis/internal/common/errors"
)

// tokenIssuer is the iss claim of every admin token.
const tokenIssuer = "aegis-orchestrator"

// tokenHeader is the JOSE header of every admin token.
type tokenHeader struct {
	// Alg is the signing algorithm; only HS256 is accepted.
	Alg string `json:"alg"`

	// Typ is the token type.
	Typ string `json:"typ"`
}

// tokenClaims is the JWT claim set of an admin token.
type tokenClaims struct {
	// Subject is the admin username.
	Subject string `json:"sub"`

	// Issuer identifies the Orchestrator as the token's issuer.
	Issuer string `json:"iss"`

	// IssuedAt is the Unix time the token was issued.
	IssuedAt int64 `json:"iat"`

	// ExpiresAt is the Unix time after which the token is rejected.
	ExpiresAt int64 `json:"exp"`
}

// SignToken builds an HS256 JWT for subject, signed with secret and valid for
// ttl from now, and returns it with its expiry.
func SignToken(subject, secret string, ttl time.Duration, now time.Time) (string, time.Time, error) {
	expiresAt := now.Add(ttl)

	header, err := json.Marshal(tokenHeader{Alg: "HS256", Typ: "JWT"})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("failed to encode token header: %w", err)
	}

	claims, err := json.Marshal(tokenClaims{
		Subject:   subject,
		Issuer:    tokenIssuer,
		IssuedAt:  now.Unix(),
		ExpiresAt: expiresAt.Unix(),
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("failed to encode token claims: %w", err)
	}

	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(claims)

	return signingInput + "." + signature(signingInput, secret), expiresAt, nil
}

// ParseToken verifies an admin token against secret and the current time and
// returns its subject. Every failure wraps errors.ErrAdminTokenInvalid.
func ParseToken(token, secret string, now time.Time) (string, error) {
	invalid := func(reason string) (string, error) {
		return "", fmt.Errorf("%w: %s", errors.ErrAdminTokenInvalid, reason)
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return invalid("token must have exactly three segments")
	}

	signingInput := parts[0] + "." + parts[1]
	if !hmac.Equal([]byte(signature(signingInput, secret)), []byte(parts[2])) {
		return invalid("signature does not match")
	}

	var header tokenHeader
	if err := decodeSegment(parts[0], &header); err != nil {
		return invalid("header is malformed")
	}

	if header.Alg != "HS256" || header.Typ != "JWT" {
		return invalid("unsupported token header")
	}

	var claims tokenClaims
	if err := decodeSegment(parts[1], &claims); err != nil {
		return invalid("claims are malformed")
	}

	if claims.Issuer != tokenIssuer {
		return invalid("unexpected issuer")
	}

	if claims.ExpiresAt == 0 || !now.Before(time.Unix(claims.ExpiresAt, 0)) {
		return invalid("token has expired")
	}

	if claims.Subject == "" {
		return invalid("token has no subject")
	}

	return claims.Subject, nil
}

// signature returns the base64url HMAC-SHA256 of signingInput under secret.
func signature(signingInput, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signingInput))

	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// decodeSegment base64url-decodes a token segment and unmarshals its JSON
// into dst.
func decodeSegment(segment string, dst any) error {
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return err
	}

	return json.Unmarshal(raw, dst)
}
