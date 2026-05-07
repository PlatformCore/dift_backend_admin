// pkg/errors/errors.go
// Domain-level error taxonomy — typed, structured, HTTP-mappable.
package errors

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrorCode is a machine-readable error identifier.
type ErrorCode string

const (
	ErrNotFound           ErrorCode = "NOT_FOUND"
	ErrAlreadyExists      ErrorCode = "ALREADY_EXISTS"
	ErrValidation         ErrorCode = "VALIDATION_ERROR"
	ErrPermissionDenied   ErrorCode = "PERMISSION_DENIED"
	ErrUnauthenticated    ErrorCode = "UNAUTHENTICATED"
	ErrConflict           ErrorCode = "CONFLICT"
	ErrPreconditionFailed ErrorCode = "PRECONDITION_FAILED"
	ErrInternal           ErrorCode = "INTERNAL_ERROR"
	ErrServiceUnavailable ErrorCode = "SERVICE_UNAVAILABLE"
	ErrRateLimited        ErrorCode = "RATE_LIMITED"
	ErrInvalidState       ErrorCode = "INVALID_STATE"
)

// DomainError is the base structured error for all domain errors.
type DomainError struct {
	Code    ErrorCode
	Message string
	Details map[string]any
	Cause   error
}

func (e *DomainError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("[%s] %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

func (e *DomainError) Unwrap() error { return e.Cause }

func (e *DomainError) HTTPStatus() int {
	switch e.Code {
	case ErrNotFound:
		return http.StatusNotFound
	case ErrAlreadyExists, ErrConflict:
		return http.StatusConflict
	case ErrValidation, ErrPreconditionFailed:
		return http.StatusUnprocessableEntity
	case ErrPermissionDenied:
		return http.StatusForbidden
	case ErrUnauthenticated:
		return http.StatusUnauthorized
	case ErrRateLimited:
		return http.StatusTooManyRequests
	case ErrServiceUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// Constructor helpers
func New(code ErrorCode, message string) *DomainError {
	return &DomainError{Code: code, Message: message}
}

func Wrap(code ErrorCode, message string, cause error) *DomainError {
	return &DomainError{Code: code, Message: message, Cause: cause}
}

func WithDetails(code ErrorCode, message string, details map[string]any) *DomainError {
	return &DomainError{Code: code, Message: message, Details: details}
}

func NotFound(resource, id string) *DomainError {
	return &DomainError{
		Code:    ErrNotFound,
		Message: fmt.Sprintf("%s with id=%s not found", resource, id),
		Details: map[string]any{"resource": resource, "id": id},
	}
}

func ValidationError(field, reason string) *DomainError {
	return &DomainError{
		Code:    ErrValidation,
		Message: fmt.Sprintf("validation failed on field '%s': %s", field, reason),
		Details: map[string]any{"field": field, "reason": reason},
	}
}

func PermissionDenied(action, resource string) *DomainError {
	return &DomainError{
		Code:    ErrPermissionDenied,
		Message: fmt.Sprintf("not allowed to perform '%s' on '%s'", action, resource),
	}
}

func InvalidState(current, expected string) *DomainError {
	return &DomainError{
		Code:    ErrInvalidState,
		Message: fmt.Sprintf("invalid state transition: current=%s, expected=%s", current, expected),
		Details: map[string]any{"current": current, "expected": expected},
	}
}

func IsDomainError(err error) (*DomainError, bool) {
	var de *DomainError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}
