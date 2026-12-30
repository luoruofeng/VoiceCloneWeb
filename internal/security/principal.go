// Package security holds request authentication: a shared API key for
// programmatic callers and HMAC-signed anonymous browser sessions for the web UI.
package security

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
)

// TokenValidator checks the caller supplied credential.
type TokenValidator interface {
	Validate(ctx context.Context, token string) error
}

// APIKeyValidator compares the request key with the configured one in constant
// time. An empty configured key disables authentication and is only reachable
// in development, where Validate reports success.
type APIKeyValidator struct {
	key string
}

// NewAPIKeyValidator builds a validator.
func NewAPIKeyValidator(key string) *APIKeyValidator {
	return &APIKeyValidator{key: key}
}

// Validate implements TokenValidator.
func (v *APIKeyValidator) Validate(_ context.Context, token string) error {
	if v.key == "" {
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(v.key)) != 1 {
		return domain.NewError(domain.CodeUnauthenticated, "invalid api key")
	}
	return nil
}

// ErrInvalidSession is returned when a browser session token is invalid or expired.
var ErrInvalidSession = errors.New("invalid browser session")

// SessionSigner issues and verifies HMAC-SHA256 signed anonymous browser sessions.
type SessionSigner struct {
	secret []byte
	now    func() time.Time
}

// NewSessionSigner creates a signer from a secret (typically derived from the API key).
func NewSessionSigner(secret []byte) *SessionSigner {
	s := sha256.Sum256(append([]byte("vc-session:"), secret...))
	return &SessionSigner{
		secret: s[:],
		now:    time.Now,
	}
}

// SetClock overrides the clock for tests.
func (s *SessionSigner) SetClock(now func() time.Time) { s.now = now }

// Issue creates a new signed session token and returns (sessionID, token, expiresAt).
func (s *SessionSigner) Issue(ttl time.Duration) (string, string, time.Time) {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	sid := "s_" + hex.EncodeToString(raw[:])
	exp := s.now().UTC().Add(ttl)
	payload := fmt.Sprintf("%s|%d", sid, exp.Unix())
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	token := base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return sid, token, exp
}

// Verify checks signature and expiration, returning the session ID on success.
func (s *SessionSigner) Verify(token string) (string, error) {
	enc, sig, ok := strings.Cut(token, ".")
	if !ok {
		return "", ErrInvalidSession
	}
	payload, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return "", ErrInvalidSession
	}
	wantSig, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return "", ErrInvalidSession
	}
	mac := hmac.New(sha256.New, s.secret)
	mac.Write(payload)
	if !hmac.Equal(mac.Sum(nil), wantSig) {
		return "", ErrInvalidSession
	}
	sid, expStr, ok := strings.Cut(string(payload), "|")
	if !ok || sid == "" {
		return "", ErrInvalidSession
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || s.now().UTC().Unix() > exp {
		return "", ErrInvalidSession
	}
	return sid, nil
}
