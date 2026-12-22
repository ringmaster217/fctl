package main

import (
	"errors"
	"fmt"
	"io"
)

// Exit codes.
const (
	exitOK             = 0
	exitInvalidFactory = 1
	exitUsage          = 2
)

// errInvalidFactory marks an error as "the factory failed validation".
// Only errors wrapping it exit 1; every other error exits 2, so an
// unclassified failure is never mistaken for an invalid factory.
var errInvalidFactory = errors.New("invalid factory")

// invalidFactory wraps err so that run maps it to exit code 1.
func invalidFactory(err error) error {
	return fmt.Errorf("%w: %w", errInvalidFactory, err)
}

// errReported marks an error whose details are already written to stdout;
// run prints nothing more for it.
var errReported = errors.New("already reported")

// invalidFactoryReported returns an error that exits 1 and prints nothing.
func invalidFactoryReported() error {
	return fmt.Errorf("%w (%w)", errInvalidFactory, errReported)
}

// failure is an error that exits 1 and prints only its own message, without
// the "invalid factory:" prefix: the command cannot do what was asked with
// this factory (fctl graph on a factory without a blueprint, or one it refuses
// to draw).
type failure struct{ err error }

func (f failure) Error() string   { return f.err.Error() }
func (f failure) Unwrap() []error { return []error{f.err, errInvalidFactory} }

// failed wraps err so that run prints it as is and exits 1. failed(errReported)
// exits 1 and prints nothing.
func failed(err error) error { return failure{err} }

// exitStatus makes run exit with that code and print nothing: the exit code
// of a command fctl ran for the user, such as runner shell's.
type exitStatus int

func (e exitStatus) Error() string        { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitStatus) Is(target error) bool { return target == errReported }

// exitCode maps the error returned by command execution to a process exit code.
func exitCode(err error) int {
	var es exitStatus
	switch {
	case errors.As(err, &es):
		return int(es)
	case err == nil:
		return exitOK
	case errors.Is(err, errInvalidFactory):
		return exitInvalidFactory
	default:
		return exitUsage
	}
}

// printError writes err to w once, in a single line.
func printError(w io.Writer, err error) {
	_, _ = fmt.Fprintf(w, "fctl: %v\n", err) // nothing useful to do if stderr is closed
}
