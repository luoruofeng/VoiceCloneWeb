// Package httpapi exposes the four public endpoints: upload a voice sample,
// submit a batch of texts, poll the batch, download one rendered file.
package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/luoruofeng/voice-clone-web/internal/domain"
	"github.com/luoruofeng/voice-clone-web/internal/observability"
)

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// writeError maps a domain error to a stable code, a status and a message. The
// cause never reaches the client.
func writeError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	code := domain.CodeOf(err)
	status := domain.HTTPStatus(code)
	message := "internal error"
	var de *domain.Error
	if errors.As(err, &de) {
		message = de.Message
	}
	if status >= http.StatusInternalServerError && logger != nil {
		logger.Error("request failed", "code", string(code), "error", err, "path", r.URL.Path)
	}
	if retryAfter := domain.RetryAfterOf(err); retryAfter > 0 {
		seconds := int(retryAfter.Seconds() + 0.5)
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
	}
	writeJSON(w, status, errorBody{Error: errorDetail{
		Code: string(code), Message: message, RequestID: observability.RequestIDFrom(r.Context()),
	}})
}

// decodeJSON enforces a body limit and rejects unknown fields so a typo in the
// client cannot silently change behaviour.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return domain.NewError(domain.CodePayloadTooLarge, "request body exceeds %d bytes", maxBytes)
		}
		return domain.WrapError(domain.CodeInvalidArgument, err, "invalid JSON body")
	}
	if dec.More() {
		return domain.NewError(domain.CodeInvalidArgument, "unexpected data after JSON body")
	}
	return nil
}
