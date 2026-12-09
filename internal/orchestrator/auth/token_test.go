package auth_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	commonauth "dougdomingos.com/aegis/internal/common/auth"
	aegiserrors "dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/orchestrator/auth"
)

// testSecret is the signing secret shared by the token tests.
const testSecret = "token-test-secret"

func TestToken_SignThenParse_ReturnsSubject(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	token, expiresAt, err := auth.SignToken("admin", testSecret, time.Hour, now)
	if err != nil {
		t.Fatalf("SignToken() error = %v, want nil", err)
	}

	subject, err := auth.ParseToken(token, testSecret, now.Add(30*time.Minute))

	if err != nil {
		t.Fatalf("ParseToken() error = %v, want nil", err)
	}
	if subject != "admin" {
		t.Errorf("subject = %q, want admin", subject)
	}
	if !expiresAt.Equal(now.Add(time.Hour)) {
		t.Errorf("expiresAt = %v, want %v", expiresAt, now.Add(time.Hour))
	}
}

func TestToken_Parse_InvalidTokens_ReturnErrAdminTokenInvalid(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	valid, _, err := auth.SignToken("admin", testSecret, time.Hour, now)
	if err != nil {
		t.Fatalf("SignToken() error = %v, want nil", err)
	}
	sessionToken, _, err := commonauth.SignSessionToken(7, testSecret, time.Hour, now)
	if err != nil {
		t.Fatalf("SignSessionToken() error = %v, want nil", err)
	}
	payload := strings.Split(valid, ".")[1]

	cases := map[string]struct {
		token  string
		secret string
		now    time.Time
	}{
		"wrong secret": {token: valid, secret: "other-secret", now: now},
		"expired":      {token: valid, secret: testSecret, now: now.Add(time.Hour)},
		"alg none": {
			token:  encodeSegment(`{"alg":"none","typ":"JWT"}`) + "." + payload + ".",
			secret: testSecret, now: now,
		},
		"alg HS512": {
			token:  resign(t, encodeSegment(`{"alg":"HS512","typ":"JWT"}`)+"."+payload),
			secret: testSecret, now: now,
		},
		"wrong issuer": {
			token: resign(t, encodeSegment(`{"alg":"HS256","typ":"JWT"}`)+"."+
				encodeSegment(`{"sub":"admin","iss":"someone-else","iat":1700000000,"exp":1700003600}`)),
			secret: testSecret, now: now,
		},
		"missing expiry": {
			token: resign(t, encodeSegment(`{"alg":"HS256","typ":"JWT"}`)+"."+
				encodeSegment(`{"sub":"admin","iss":"aegis-orchestrator","iat":1700000000}`)),
			secret: testSecret, now: now,
		},
		"two segments":       {token: "abc.def", secret: testSecret, now: now},
		"non-base64 segment": {token: "!!!." + payload + ".sig", secret: testSecret, now: now},
		"sentinel session":   {token: sessionToken, secret: testSecret, now: now},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := auth.ParseToken(tc.token, tc.secret, tc.now)

			if !errors.Is(err, aegiserrors.ErrAdminTokenInvalid) {
				t.Errorf("ParseToken() error = %v, want ErrAdminTokenInvalid", err)
			}
		})
	}
}

func TestToken_AdminTokenAsSessionToken_IsRejected(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	token, _, err := auth.SignToken("admin", testSecret, time.Hour, now)
	if err != nil {
		t.Fatalf("SignToken() error = %v, want nil", err)
	}

	_, err = commonauth.ParseSessionToken(token, testSecret, now)

	if err == nil {
		t.Errorf("ParseSessionToken() error = nil, want an error for an admin token")
	}
}

// encodeSegment base64url-encodes a JSON segment without padding.
func encodeSegment(value string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

// resign appends a valid HS256 signature over signingInput using testSecret,
// so a test can reach the header and claim checks behind the signature check.
func resign(t *testing.T, signingInput string) string {
	t.Helper()

	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(signingInput))

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
