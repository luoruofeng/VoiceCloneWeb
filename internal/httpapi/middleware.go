package httpapi

import (
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/observability"
	"github.com/luoruofeng/voice-clone-web/internal/ratelimit"
	"github.com/luoruofeng/voice-clone-web/internal/security"
)

const sessionCookieName = "vc_session"

type middleware struct {
	logger          *slog.Logger
	auth            security.TokenValidator
	sessionSigner   *security.SessionSigner
	allowSession    bool
	corsOrigins     []string
	enableCOOPCOEP  bool
	limiter         ratelimit.Limiter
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

// cors adds configurable Cross-Origin Resource Sharing headers and handles
// preflight OPTIONS requests for browser clients.
func (m *middleware) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && m.isAllowedOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Api-Key, X-Request-Id, X-Session-Token")
			w.Header().Set("Access-Control-Expose-Headers", "Retry-After, X-Request-Id, X-RateLimit-Limit, X-RateLimit-Remaining, Content-Disposition")
			if r.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Max-Age", "86400")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (m *middleware) isAllowedOrigin(origin string) bool {
	for _, allowed := range m.corsOrigins {
		if allowed == "*" || allowed == origin {
			return true
		}
	}
	return false
}

// coopCoep sets Cross-Origin Isolation headers required for SharedArrayBuffer
// (multi-threaded WASM & high-performance Worker media pipelines).
func (m *middleware) coopCoep(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.enableCOOPCOEP {
			w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
			w.Header().Set("Cross-Origin-Embedder-Policy", "require-corp")
		}
		next.ServeHTTP(w, r)
	})
}

// authenticate accepts X-Api-Key (or Bearer token) for programmatic callers,
// and an HMAC-signed anonymous browser session cookie/header when enabled.
func (m *middleware) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Api-Key")
		if token == "" {
			token = bearerOf(r.Header.Get("Authorization"))
		}
		if token != "" {
			if err := m.auth.Validate(r.Context(), token); err != nil {
				writeError(w, r, m.logger, domain.NewError(domain.CodeUnauthenticated, "invalid api key"))
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if m.allowSession && m.sessionSigner != nil {
			sessionToken := r.Header.Get("X-Session-Token")
			if sessionToken == "" {
				if c, err := r.Cookie(sessionCookieName); err == nil {
					sessionToken = c.Value
				}
			}
			if sessionToken == "" {
				sessionToken = r.URL.Query().Get("session_token")
			}
			if sessionToken != "" {
				if _, err := m.sessionSigner.Verify(sessionToken); err == nil {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		writeError(w, r, m.logger, domain.NewError(domain.CodeUnauthenticated, "missing api key"))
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
			key := route + ":" + clientIP(r)
			allowed, remaining, err := m.limiter.Allow(r.Context(), key, limit, window)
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

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if first, _, _ := strings.Cut(xff, ","); strings.TrimSpace(first) != "" {
			return strings.TrimSpace(first)
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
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
