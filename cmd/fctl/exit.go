package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	"github.com/ringmaster217/fctl/pkg/store"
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

// printError writes err to w once: what failed and why on one line, then,
// for an error classified with a hint, what to do, ending in its
// troubleshooting link. Nothing useful can be done if stderr is closed, so
// write errors are ignored.
func printError(w io.Writer, err error) {
	_, _ = fmt.Fprintf(w, "fctl: %s\n", fault.Clean(err.Error()))
	if f, ok := fault.Of(err); ok && f.Hint != "" {
		_, _ = fmt.Fprintf(w, "fctl: hint: %s\n", hintLine(f.Hint, fault.Docs(f.Code)))
	}
}

// errorJSON is how a command's error is printed under --output json.
type errorJSON struct {
	Error  string `json:"error"`
	Reason string `json:"reason,omitempty"` // the troubleshooting code, when classified
	Hint   string `json:"hint,omitempty"`
	Docs   string `json:"docs,omitempty"`
}

// printErrorJSON writes err to w as one JSON object.
func printErrorJSON(w io.Writer, err error) {
	e := errorJSON{Error: fault.Clean(err.Error())}
	if f, ok := fault.Of(err); ok {
		e.Reason, e.Hint, e.Docs = f.Code, f.Hint, fault.Docs(f.Code)
	}
	b, _ := json.Marshal(e)
	_, _ = fmt.Fprintf(w, "%s\n", b)
}

// hintLine ends a hint with its docs link.
func hintLine(hint, docs string) string {
	switch {
	case docs == "":
		return hint
	case hint == "":
		return "See " + docs + "."
	}
	return strings.TrimRight(hint, " ") + " See " + docs + "."
}

// fillHint gives a failed or cancelled run written before runs carried
// hints the hint for its reason.
func fillHint(rec *store.Run) {
	if rec.Hint != "" || rec.Docs != "" || rec.Reason == "" {
		return
	}
	if rec.Status == store.StatusFailed || rec.Status == store.StatusCancelled {
		rec.Hint, rec.Docs = engine.RunHint(rec, nil)
	}
}

// runHintLine is the hint line of a failed or cancelled run.
func runHintLine(rec *store.Run) string {
	fillHint(rec)
	return hintLine(rec.Hint, rec.Docs)
}

// dockerErr is the error of a Docker client that could not be made,
// classified so that it carries a hint.
func dockerErr(err error) error {
	if !strings.HasPrefix(err.Error(), "connecting to Docker") {
		err = fmt.Errorf("connecting to Docker: %w", err)
	}
	return docker.Classify(err)
}
