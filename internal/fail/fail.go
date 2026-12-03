// Package fail is how a command fails: an error with a kind a program can
// act on, and the exit code that kind has.
package fail

import (
	"errors"
	"fmt"
)

// The kinds of failure, each with its own exit code.
const (
	Usage       = "usage"
	Auth        = "auth"
	Forbidden   = "forbidden"
	NotFound    = "not_found"
	Conflict    = "conflict"
	Invalid     = "invalid"
	RateLimited = "rate_limited"
	Network     = "network"
	Other       = "error"
)

// Exit codes. They are part of the CLI's interface: scripts and agents
// branch on them.
const (
	ExitOK          = 0
	ExitOther       = 1
	ExitUsage       = 2
	ExitAuth        = 3
	ExitForbidden   = 4
	ExitNotFound    = 5
	ExitConflict    = 6
	ExitInvalid     = 7
	ExitRateLimited = 8
	ExitNetwork     = 9
)

// Error is a failure a command reports.
type Error struct {
	Kind    string
	Message string
	// Status is the HTTP status the server answered, when it was one.
	Status int
	// Retryable says the same command may succeed if simply run again.
	Retryable bool
	// Hint says what to do about it.
	Hint string
	// Detail is the server's own detail when it is more than a sentence.
	Detail any
}

func (e *Error) Error() string { return e.Message }

// New is an error of a kind.
func New(kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Usagef is a command that was not written as it must be.
func Usagef(format string, args ...any) *Error { return New(Usage, format, args...) }

// Invalidf is content that cannot be sent as it is.
func Invalidf(format string, args ...any) *Error { return New(Invalid, format, args...) }

// NotFoundf is something that was named and is not there.
func NotFoundf(format string, args ...any) *Error { return New(NotFound, format, args...) }

// WithHint adds what to do about an error.
func (e *Error) WithHint(format string, args ...any) *Error {
	e.Hint = fmt.Sprintf(format, args...)
	return e
}

// From is an error as an *Error: itself when it is one, and a plain
// failure otherwise.
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Kind: Other, Message: err.Error()}
}

// ExitCode is the exit code of an error's kind.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	switch From(err).Kind {
	case Usage:
		return ExitUsage
	case Auth:
		return ExitAuth
	case Forbidden:
		return ExitForbidden
	case NotFound:
		return ExitNotFound
	case Conflict:
		return ExitConflict
	case Invalid:
		return ExitInvalid
	case RateLimited:
		return ExitRateLimited
	case Network:
		return ExitNetwork
	}
	return ExitOther
}

// KindOfStatus is the kind of failure an HTTP status is.
func KindOfStatus(status int) string {
	switch {
	case status == 401:
		return Auth
	case status == 403:
		return Forbidden
	case status == 404:
		return NotFound
	case status == 409 || status == 412:
		return Conflict
	case status == 400 || status == 422 || status == 413 || status == 415:
		return Invalid
	case status == 429:
		return RateLimited
	case status >= 500:
		return Network
	}
	return Other
}
