package secrets

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/ringmaster217/fctl/internal/fsperm"
)

// EnvPrefix starts the environment variable that holds a secret.
const EnvPrefix = "FCTL_SECRET_"

// EnvName returns the environment variable the env provider reads for name:
// EnvPrefix followed by name in upper case, with every character other than
// a letter, digit or underscore replaced by an underscore. So "github_pat"
// and "fctl.github-token" read FCTL_SECRET_GITHUB_PAT and
// FCTL_SECRET_FCTL_GITHUB_TOKEN.
func EnvName(name string) string {
	return EnvPrefix + strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			return r
		}
		return '_'
	}, name)
}

// EnvProvider reads secrets from FCTL_SECRET_<NAME> variables. The prefix
// keeps the host's ordinary environment from leaking into sandboxes.
type EnvProvider struct {
	// LookupEnv and Environ default to the os functions; tests replace them.
	LookupEnv func(string) (string, bool)
	Environ   func() []string
}

// Get implements Provider. An empty variable counts as unset.
func (p EnvProvider) Get(name string) (Secret, bool, error) {
	look := p.LookupEnv
	if look == nil {
		look = os.LookupEnv
	}
	v, ok := look(EnvName(name))
	if !ok || v == "" {
		return Secret{}, false, nil
	}
	return Secret{Name: name, Value: v, Source: "env " + EnvName(name)}, true, nil
}

// List implements Lister. Names are the variable suffixes, since the mapping
// from names to variables is not reversible.
func (p EnvProvider) List() ([]Secret, error) {
	env := p.Environ
	if env == nil {
		env = os.Environ
	}
	var out []Secret
	for _, kv := range env() {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(k, EnvPrefix) || len(k) == len(EnvPrefix) || v == "" {
			continue
		}
		out = append(out, Secret{Name: k[len(EnvPrefix):], Value: v, Source: "env " + k})
	}
	sortSecrets(out)
	return out, nil
}

// FileProvider reads and writes a YAML file of secrets, mode 0600:
//
//	secrets:
//	  NAME:
//	    value: "..."
//	    storedAt: 2026-12-21T10:00:00Z
//
// It refuses to read a file that group or others can read or write.
type FileProvider struct {
	Path string
	// Now stamps storedAt; nil means time.Now.
	Now func() time.Time
}

type fileEntry struct {
	Value    string    `yaml:"value"`
	StoredAt time.Time `yaml:"storedAt,omitempty"`
}

type fileDoc struct {
	Secrets map[string]fileEntry `yaml:"secrets"`
}

// ErrInsecureFile is returned (wrapped) when the secrets file is readable or
// writable by group or others and fctl cannot make it owner-only.
var ErrInsecureFile = errors.New("secrets file is accessible by other users")

func (p FileProvider) load() (fileDoc, error) {
	var doc fileDoc
	fi, err := os.Stat(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return doc, nil
	}
	if err != nil {
		return doc, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		// Repair it with a warning (docs/security.md); refuse only when
		// that fails, such as for a file another user owns.
		if err := fsperm.Fix(p.Path); err != nil {
			return doc, fmt.Errorf("%w: %s has mode %04o; run `chmod 600 %s`", ErrInsecureFile, p.Path, fi.Mode().Perm(), p.Path)
		}
	}
	b, err := os.ReadFile(p.Path)
	if err != nil {
		return doc, err
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return doc, fmt.Errorf("reading %s: %w", p.Path, err)
	}
	return doc, nil
}

func (p FileProvider) source() string { return "file " + p.Path }

// Get implements Provider.
func (p FileProvider) Get(name string) (Secret, bool, error) {
	doc, err := p.load()
	if err != nil {
		return Secret{}, false, err
	}
	e, ok := doc.Secrets[name]
	if !ok || e.Value == "" {
		return Secret{}, false, nil
	}
	return Secret{Name: name, Value: e.Value, Source: p.source(), StoredAt: e.StoredAt}, true, nil
}

// List implements Lister.
func (p FileProvider) List() ([]Secret, error) {
	doc, err := p.load()
	if err != nil {
		return nil, err
	}
	var out []Secret
	for n, e := range doc.Secrets {
		out = append(out, Secret{Name: n, Value: e.Value, Source: p.source(), StoredAt: e.StoredAt})
	}
	sortSecrets(out)
	return out, nil
}

// Set stores value under name with the current time, creating the file (mode
// 0600) and its directory (mode 0700) when needed.
func (p FileProvider) Set(name, value string) error {
	if value == "" {
		return fmt.Errorf("refusing to store an empty value for %s", name)
	}
	doc, err := p.load()
	if err != nil {
		return err
	}
	if doc.Secrets == nil {
		doc.Secrets = map[string]fileEntry{}
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	doc.Secrets[name] = fileEntry{Value: value, StoredAt: now().UTC().Truncate(time.Second)}
	return p.save(doc)
}

// Remove deletes name and reports whether it was there.
func (p FileProvider) Remove(name string) (bool, error) {
	doc, err := p.load()
	if err != nil {
		return false, err
	}
	if _, ok := doc.Secrets[name]; !ok {
		return false, nil
	}
	delete(doc.Secrets, name)
	return true, p.save(doc)
}

func (p FileProvider) save(doc fileDoc) error {
	dir := filepath.Dir(p.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".secrets-*.yaml")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // no-op after a successful rename
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, p.Path)
}

func sortSecrets(s []Secret) {
	slices.SortFunc(s, func(a, b Secret) int { return cmp.Compare(a.Name, b.Name) })
}
