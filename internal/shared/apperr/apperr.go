package apperr

import "fmt"

// Exit codes defined in docs/design/02_data_modeling.md §5.
const (
	ExitOK            = 0
	ExitInvalidArgs   = 1
	ExitNotFound      = 2
	ExitSliceTooLarge = 3
	ExitLockTimeout   = 4
	ExitIOFailure     = 5
)

// Code identifies a structured application error.
type Code string

const (
	CodeInvalidArgs   Code = "E_INVALID_ARGS"
	CodeNotFound      Code = "E_NOT_FOUND"
	CodeSliceTooLarge Code = "E_SLICE_TOO_LARGE"
	CodeLockTimeout   Code = "E_LOCK_TIMEOUT"
	CodeIOFailure     Code = "E_IO_FAILURE"
)

// AppError represents a structured CLI error with a stable code and exit status.
type AppError struct {
	Code    Code
	Message string
	Err     error
}

// New creates a new AppError without an underlying cause.
func New(code Code, message string) *AppError {
	return &AppError{
		Code:    code,
		Message: message,
	}
}

// Wrap creates a new AppError wrapping an underlying error.
func Wrap(code Code, message string, err error) *AppError {
	return &AppError{
		Code:    code,
		Message: message,
		Err:     err,
	}
}

func InvalidArgs(message string) *AppError {
	return New(CodeInvalidArgs, message)
}

func NotFound(message string) *AppError {
	return New(CodeNotFound, message)
}

func SliceTooLarge(message string) *AppError {
	return New(CodeSliceTooLarge, message)
}

func LockTimeout(message string) *AppError {
	return New(CodeLockTimeout, message)
}

func IOFailure(message string, err error) *AppError {
	return Wrap(CodeIOFailure, message, err)
}

// Error formats the error as "<CODE>: <message>".
func (e *AppError) Error() string {
	if e == nil {
		return ""
	}
	msg := e.Message
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	} else if msg != "" && e.Err != nil {
		msg = fmt.Sprintf("%s: %v", msg, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, msg)
}

// Unwrap returns the underlying error for errors.Is / errors.As.
func (e *AppError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ExitCode maps the error code to the CLI exit status.
func (e *AppError) ExitCode() int {
	if e == nil {
		return ExitOK
	}
	return ExitCodeFor(e.Code)
}

// ExitCodeFor returns the process exit code corresponding to code.
func ExitCodeFor(code Code) int {
	switch code {
	case CodeInvalidArgs:
		return ExitInvalidArgs
	case CodeNotFound:
		return ExitNotFound
	case CodeSliceTooLarge:
		return ExitSliceTooLarge
	case CodeLockTimeout:
		return ExitLockTimeout
	case CodeIOFailure:
		return ExitIOFailure
	default:
		return ExitIOFailure
	}
}
