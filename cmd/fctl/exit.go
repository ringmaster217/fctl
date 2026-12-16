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

// exitCode maps the error returned by command execution to a process exit code.
func exitCode(err error) int {
	switch {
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
