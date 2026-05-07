package errors

import "fmt"

// ─────────────────────────────────────────────
// ERROR CODES
// ─────────────────────────────────────────────

type ErrorCode string

const (
	CodeInvalidInput  ErrorCode = "INVALID_INPUT"
	CodeNotFound      ErrorCode = "NOT_FOUND"
	CodeUnauthorized  ErrorCode = "UNAUTHORIZED"
	CodeForbidden     ErrorCode = "FORBIDDEN"
	CodeConflict      ErrorCode = "CONFLICT"
	CodeStorageError  ErrorCode = "STORAGE_ERROR"
	CodeInternalError ErrorCode = "INTERNAL_ERROR"
	CodeRateLimited   ErrorCode = "RATE_LIMITED"
)

// ─────────────────────────────────────────────
// APP ERROR
// ─────────────────────────────────────────────

type AppError struct {
	Code    ErrorCode
	Message string
	Cause   error
}

func (e *AppError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("[%s] %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

func (e *AppError) Unwrap() error {
	return e.Cause
}

// ─────────────────────────────────────────────
// CONSTRUCTORS
// ─────────────────────────────────────────────

func New(code ErrorCode, msg string) error {
	return &AppError{Code: code, Message: msg}
}

func Wrap(err error, code ErrorCode, msg string) error {
	return &AppError{Code: code, Message: msg, Cause: err}
}

func Errorf(code ErrorCode, format string, args ...interface{}) error {
	return &AppError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// ─────────────────────────────────────────────
// INSPECTION
// ─────────────────────────────────────────────

func GetCode(err error) ErrorCode {
	var appErr *AppError
	if As(err, &appErr) {
		return appErr.Code
	}
	return CodeInternalError
}

func IsCode(err error, code ErrorCode) bool {
	return GetCode(err) == code
}

func As(err error, target **AppError) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(*AppError); ok {
		*target = e
		return true
	}
	type unwrapper interface{ Unwrap() error }
	if u, ok := err.(unwrapper); ok {
		return As(u.Unwrap(), target)
	}
	return false
}
