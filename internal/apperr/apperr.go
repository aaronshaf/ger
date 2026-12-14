// Package apperr defines the structured error type shared across ger packages
// and maps errors to process exit codes.
package apperr

import (
	"context"
	"errors"
	"fmt"
)

// Exit codes used by ger.
const (
	ExitOK          = 0
	ExitError       = 1
	ExitConfig      = 2
	ExitAuth        = 3
	ExitNetwork     = 4
	ExitNotFound    = 5
	ExitUsage       = 64
	ExitInternal    = 70
	ExitIO          = 74
	ExitInterrupted = 130
)

// Kind classifies an Error.
type Kind int

const (
	KindInternal Kind = iota
	KindConfig
	KindAuth
	KindNetwork
	KindNotFound
	KindUsage
	KindValidation
	KindGit
)

// Error is the structured error type returned by ger packages.
type Error struct {
	Kind         Kind
	Message      string
	URL          string
	StatusCode   int
	ExitOverride int  // optional explicit exit code (e.g. build-status exit codes)
	Silent       bool // when true, Execute does not print the error again
	Err          error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Err }

// New builds an Error with the given Kind and formatted message.
func New(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Wrap builds an Error wrapping cause with the given Kind.
func Wrap(kind Kind, cause error, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...), Err: cause}
}

// WrapPreserve wraps cause while preserving its Kind, StatusCode, and URL if
// cause is already an *Error; otherwise it uses defaultKind.
func WrapPreserve(defaultKind Kind, cause error, format string, args ...any) *Error {
	e := &Error{
		Kind:    defaultKind,
		Message: fmt.Sprintf(format, args...),
		Err:     cause,
	}
	if ae, ok := As(cause); ok {
		e.Kind = ae.Kind
		e.StatusCode = ae.StatusCode
		e.URL = ae.URL
	}
	return e
}

// ExitWith returns an Error that exits with a specific exit code.
func ExitWith(code int, msg string, silent bool) *Error {
	return &Error{
		Kind:         KindInternal,
		Message:      msg,
		ExitOverride: code,
		Silent:       silent,
	}
}

// As returns err as an *Error if it is one.
func As(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// ExitCode maps an error to a process exit code.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	if errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}
	e, ok := As(err)
	if !ok {
		return ExitError
	}
	if e.ExitOverride != 0 {
		return e.ExitOverride
	}
	switch e.Kind {
	case KindConfig:
		return ExitConfig
	case KindAuth:
		return ExitAuth
	case KindNetwork:
		return ExitNetwork
	case KindNotFound:
		return ExitNotFound
	case KindUsage, KindValidation:
		return ExitUsage
	case KindGit:
		return ExitError
	default:
		return ExitInternal
	}
}
