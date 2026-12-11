package domain

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Code is a stable, client facing error code.
type Code string

const (
	CodeInvalidArgument    Code = "INVALID_ARGUMENT"
	CodeUnauthenticated    Code = "UNAUTHENTICATED"
	CodeNotFound           Code = "NOT_FOUND"
	CodeGone               Code = "GONE"
	CodePayloadTooLarge    Code = "PAYLOAD_TOO_LARGE"
	CodeUnprocessableAudio Code = "UNPROCESSABLE_AUDIO"
	CodeTooManyRequests    Code = "TOO_MANY_REQUESTS"
	CodeModelUnavailable   Code = "MODEL_UNAVAILABLE"
	CodeQueueFull          Code = "QUEUE_FULL"
	CodeInternal           Code = "INTERNAL"
)

// Item level codes reported inside jobs[].items[].error_code.
const (
	ItemErrorTimeout       = "TIMEOUT"
	ItemErrorModel         = "MODEL_ERROR"
	ItemErrorOutputInvalid = "OUTPUT_INVALID"
	ItemErrorInternal      = "INTERNAL"
)

// Error is the single error type crossing service boundaries. Transport layers
// map Code to HTTP status and never leak Cause.
type Error struct {
	Code       Code
	Message    string
	Cause      error
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Cause }

// NewError builds a domain error.
func NewError(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// WrapError attaches a cause to a domain error.
func WrapError(code Code, cause error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Cause: cause}
}

// WithRetryAfter returns a copy carrying a retry hint.
func (e *Error) WithRetryAfter(d time.Duration) *Error {
	cp := *e
	cp.RetryAfter = d
	return &cp
}

// CodeOf extracts the stable code of err, defaulting to INTERNAL.
func CodeOf(err error) Code {
	var de *Error
	if errors.As(err, &de) {
		return de.Code
	}
	return CodeInternal
}

// IsCode reports whether err carries the given stable code.
func IsCode(err error, code Code) bool {
	var de *Error
	if errors.As(err, &de) {
		return de.Code == code
	}
	return false
}

// RetryAfterOf returns the retry hint of err, if any.
func RetryAfterOf(err error) time.Duration {
	var de *Error
	if errors.As(err, &de) {
		return de.RetryAfter
	}
	return 0
}

// HTTPStatus maps stable codes to HTTP status codes.
func HTTPStatus(code Code) int {
	switch code {
	case CodeInvalidArgument:
		return http.StatusBadRequest
	case CodeUnauthenticated:
		return http.StatusUnauthorized
	case CodeNotFound:
		return http.StatusNotFound
	case CodeGone:
		return http.StatusGone
	case CodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeUnprocessableAudio:
		return http.StatusUnprocessableEntity
	case CodeTooManyRequests:
		return http.StatusTooManyRequests
	case CodeModelUnavailable, CodeQueueFull:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}
