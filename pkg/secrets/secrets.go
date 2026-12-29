// Package secrets reads secret values from providers (the environment and a
// local file in v1) and masks them in everything fctl writes.
//
// Values are injected into sandboxes as environment variables and never
// written to disk by fctl, except by the file provider itself. Every writer
// of logs, transcripts and events goes through a Redactor built from the
// values a run injected.
package secrets

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Internal secret names. Factories cannot declare them: a name starting with
// InternalPrefix is never a valid environment variable name, and
// policy.secret-name-not-env rejects it.
const (
	InternalPrefix  = "fctl."
	ClaudeCodeToken = "fctl.claude-code-token" // stored by fctl auth login, with StoredAt
	CopilotToken    = "fctl.copilot-token"     // stored by fctl auth login --harness copilot
	GitHubToken     = "fctl.github-token"      // stored by fctl auth github
)

// Secret is one secret value and where it came from.
type Secret struct {
	Name     string
	Value    string
	Source   string    // human-readable, such as "env FCTL_SECRET_X" or "file ~/.fctl/secrets.yaml"
	StoredAt time.Time // when the file provider stored it; zero when unknown
}

// Provider looks secrets up by name.
type Provider interface {
	// Get returns the secret named name. found is false, with a nil error,
	// when the provider has no such secret.
	Get(name string) (s Secret, found bool, err error)
}

// Lister is a provider that can enumerate its secrets.
type Lister interface {
	// List returns every secret the provider holds, sorted by name.
	List() ([]Secret, error)
}

// Chain asks each provider in order and returns the first hit, so earlier
// providers win. fctl's default chain is the environment, then the file.
type Chain []Provider

// Get implements Provider.
func (c Chain) Get(name string) (Secret, bool, error) {
	for _, p := range c {
		s, ok, err := p.Get(name)
		if err != nil {
			return Secret{}, false, err
		}
		if ok {
			return s, true, nil
		}
	}
	return Secret{}, false, nil
}

// List returns every secret any listing provider holds. When two providers
// hold the same name, the earlier one (the one Get would use) is returned.
func (c Chain) List() ([]Secret, error) {
	seen := map[string]bool{}
	var out []Secret
	for _, p := range c {
		l, ok := p.(Lister)
		if !ok {
			continue
		}
		ss, err := l.List()
		if err != nil {
			return nil, err
		}
		for _, s := range ss {
			if !seen[s.Name] {
				seen[s.Name] = true
				out = append(out, s)
			}
		}
	}
	sortSecrets(out)
	return out, nil
}

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidEnvName reports whether name can be injected as an environment
// variable: ^[A-Za-z_][A-Za-z0-9_]*$.
func ValidEnvName(name string) bool { return envNameRE.MatchString(name) }

// IsInternal reports whether name is reserved for fctl.
func IsInternal(name string) bool { return strings.HasPrefix(name, InternalPrefix) }

// ErrMissing is returned (wrapped) by Require for secrets no provider has.
var ErrMissing = errors.New("secret has no value")

// Require looks up every name and returns them in order, or an error naming
// every missing secret.
func Require(p Provider, names []string) ([]Secret, error) {
	var out []Secret
	var missing []string
	for _, n := range names {
		s, ok, err := p.Get(n)
		if err != nil {
			return nil, err
		}
		if !ok {
			missing = append(missing, n)
			continue
		}
		out = append(out, s)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: %s (set each with `fctl secrets set <name>` or the environment variable %s<NAME>)",
			ErrMissing, strings.Join(missing, ", "), EnvPrefix)
	}
	return out, nil
}

// WithParts returns s and, for a "username:token" value such as a registry
// credential, the token alone: an error can quote the token without the
// user name, and the masker hides only whole values.
func WithParts(s Secret) []Secret {
	out := []Secret{s}
	if _, tok, ok := strings.Cut(s.Value, ":"); ok && len(tok) >= MinMaskLen {
		out = append(out, Secret{Name: s.Name, Value: tok, Source: s.Source})
	}
	return out
}
