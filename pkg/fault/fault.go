// Package fault gives errors the three-part shape fctl prints: what failed,
// the cause in one line, and a hint that ends in a link to the matching
// section of docs/troubleshooting.md.
//
// Environment errors are classified where they happen (the Docker backend,
// the GitHub client, the store, factory discovery) into an *Error with a
// Code and a Hint. Run failures carry the engine's Reason instead, and the
// engine supplies a hint for each; an *Error in a run's error chain
// overrides it with something more precise.
package fault

import (
	"errors"
	"regexp"
	"strings"
)

// Error is an error with a troubleshooting code and a hint.
type Error struct {
	Code string // the section of docs/troubleshooting.md
	Hint string // what to do next, as a sentence
	Err  error  // the cause
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// New wraps err with a code and a hint. A nil err stays nil.
func New(code, hint string, err error) error {
	if err == nil {
		return nil
	}
	return &Error{Code: code, Hint: hint, Err: err}
}

// Of returns the outermost *Error in err's chain.
func Of(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// DocsPage is the troubleshooting page, relative to the repository root.
const DocsPage = "docs/troubleshooting.md"

// Docs returns the link for a code or a run failure reason.
func Docs(code string) string {
	if code == "" {
		return ""
	}
	return DocsPage + "#" + code
}

// The environment error codes. Each has a section in docs/troubleshooting.md.
const (
	DockerUnreachable  = "docker-unreachable"
	DockerPermission   = "docker-permission"
	ImageNotFound      = "image-not-found"
	ImageUnauthorized  = "image-pull-unauthorized"
	PlatformMismatch   = "platform-mismatch"
	DiskFull           = "disk-full"
	GitHubTokenMissing = "github-token-missing"
	GitHubTokenInvalid = "github-token-invalid"
	GitHubForbidden    = "github-forbidden"
	GitHubNotFound     = "github-not-found"
	BranchProtected    = "branch-protected"
	StateLocked        = "state-locked"
	FactoryNotFound    = "factory-not-found"
	EgressDenied       = "egress-denied"
)

// Codes lists every environment error code.
func Codes() []string {
	return []string{
		DockerUnreachable, DockerPermission, ImageNotFound, ImageUnauthorized, PlatformMismatch, DiskFull,
		GitHubTokenMissing, GitHubTokenInvalid, GitHubForbidden, GitHubNotFound, BranchProtected,
		StateLocked, FactoryNotFound, EgressDenied,
	}
}

// goisms are fragments of Go error text that mean nothing to a user.
var goisms = strings.NewReplacer(
	"context canceled", "cancelled",
	"context deadline exceeded", "timed out",
)

// prefixRE matches the package-name prefixes Go code puts on errors
// ("docker: ", "store: "), at the start or after another error's colon.
var prefixRE = regexp.MustCompile(`(^|: )(?:docker|store|sqlite|claudecode|harness|workspace|forge|engine|deliver|sandbox|auth|secrets|usage): `)

// Clean removes Go-isms from an error message meant for a person.
func Clean(msg string) string {
	msg = goisms.Replace(msg)
	return prefixRE.ReplaceAllString(msg, "$1")
}
