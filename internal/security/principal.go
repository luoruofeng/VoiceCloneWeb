// Package security holds request authentication. The service never issues
// tokens: a single shared API key is enough for a single-tenant deployment.
package security

import (
	"context"
	"crypto/subtle"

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
