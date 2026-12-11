package httpapi

import (
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/observability"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
)

type middleware struct {
	logger  *slog.Logger
	auth    security.TokenValidator
	limiter ratelimit.Limiter
}

// statusWriter records the status code for access logs.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Flush keeps streaming responses working through the wrapper.
func (w *statusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (m *middleware) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !validRequestID(id) {
			id = domain.NewShortToken()
		}
		w.Header().Set("X-Request-Id", id)
		ctx := observability.WithRequestID(r.Context(), id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func validRequestID(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, ch := range id {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '-', ch == '_':
		default:
			return false
		}
	}
	return true
}

func (m *middleware) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				m.logger.Error("panic", "error", rec, "path", r.URL.Path, "stack", string(debug.Stack()))
				writeError(w, r, m.logger, domain.NewError(domain.CodeInternal, "internal error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (m *middleware) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		m.logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"elapsed_ms", time.Since(start).Milliseconds(),
			"request_id", observability.RequestIDFrom(r.Context()),
		)
	})
}

// authenticate accepts X-Api-Key (or a bearer token) and rejects anonymous
// callers before they can consume GPU time.
func (m *middleware) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Api-Key")
		if token == "" {
			token = bearerOf(r.Header.Get("Authorization"))
		}
		if token == "" {
			writeError(w, r, m.logger, domain.NewError(domain.CodeUnauthenticated, "missing api key"))
			return
		}
		if err := m.auth.Validate(r.Context(), token); err != nil {
			writeError(w, r, m.logger, domain.NewError(domain.CodeUnauthenticated, "invalid api key"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearerOf(header string) string {
	const prefix = "Bearer "
	if len(header) > len(prefix) && header[:len(prefix)] == prefix {
		return header[len(prefix):]
	}
	return ""
}

func (m *middleware) rateLimit(limit int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			route := chi.RouteContext(r.Context()).RoutePattern()
			allowed, remaining, err := m.limiter.Allow(r.Context(), route, limit, window)
			if err != nil {
				// Fail open: a broken limiter must not take the API down.
				m.logger.Warn("rate limiter unavailable", "error", err)
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
			if !allowed {
				writeError(w, r, m.logger, domain.NewError(domain.CodeTooManyRequests, "rate limit exceeded").
					WithRetryAfter(window))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// bodyLimit rejects oversized bodies before they are read and caps the reader so
// a streaming upload cannot grow without bound. It runs after auth and rate
// limiting, so unauthenticated callers never get to send a body.
func (m *middleware) bodyLimit(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limit > 0 {
				if r.ContentLength > limit {
					writeError(w, r, m.logger, domain.NewError(domain.CodePayloadTooLarge,
						"request body exceeds %d bytes", limit))
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
