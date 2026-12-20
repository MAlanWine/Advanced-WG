package ctl

import (
	"errors"
	"fmt"
)

// Code classifies an error. It travels over IPC and maps to a process exit code.
type Code string

const (
	CodeGeneral    Code = "general"
	CodeUsage      Code = "usage"
	CodeNotFound   Code = "not_found"
	CodeAuth       Code = "auth"
	CodeNetwork    Code = "network"
	CodeNotRunning Code = "not_running" // the service is not running
	CodePermission Code = "permission"
	CodeConflict   Code = "conflict" // duplicate name, port or interface
)

// Exit codes of the command line.
const (
	ExitOK         = 0
	ExitGeneral    = 1
	ExitUsage      = 2
	ExitNotFound   = 3
	ExitAuth       = 4
	ExitNetwork    = 5
	ExitNotRunning = 6
	ExitPermission = 7
	ExitConflict   = 8
)

// Error is an error with a classification code.
type Error struct {
	Code Code
	Msg  string
	Err  error // optional wrapped error
}

func (e *Error) Error() string {
	if e.Msg == "" && e.Err != nil {
		return e.Err.Error()
	}
	return e.Msg
}

func (e *Error) Unwrap() error { return e.Err }

// Errorf returns a classified error.
func Errorf(code Code, format string, a ...any) error {
	err := fmt.Errorf(format, a...)
	return &Error{Code: code, Msg: err.Error(), Err: errors.Unwrap(err)}
}

// New returns a classified error with a fixed message.
func New(code Code, msg string) error { return &Error{Code: code, Msg: msg} }

// Wrap classifies err (nil stays nil; an already classified error keeps its code).
func Wrap(code Code, err error) error {
	if err == nil {
		return nil
	}
	var ce *Error
	if errors.As(err, &ce) {
		return err
	}
	return &Error{Code: code, Msg: err.Error(), Err: err}
}

// CodeOf returns the classification of err (CodeGeneral if unclassified).
func CodeOf(err error) Code {
	var ce *Error
	if errors.As(err, &ce) && ce.Code != "" {
		return ce.Code
	}
	return CodeGeneral
}

// ExitCode maps an error to the process exit code.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	switch CodeOf(err) {
	case CodeUsage:
		return ExitUsage
	case CodeNotFound:
		return ExitNotFound
	case CodeAuth:
		return ExitAuth
	case CodeNetwork:
		return ExitNetwork
	case CodeNotRunning:
		return ExitNotRunning
	case CodePermission:
		return ExitPermission
	case CodeConflict:
		return ExitConflict
	}
	return ExitGeneral
}
