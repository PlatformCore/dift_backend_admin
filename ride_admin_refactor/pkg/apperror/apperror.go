package apperror

import "fmt"

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Cause   error  `json:"-"`
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}
func New(code, message string) *Error { return &Error{Code: code, Message: message} }
func Wrap(code, message string, err error) *Error {
	return &Error{Code: code, Message: message, Cause: err}
}
