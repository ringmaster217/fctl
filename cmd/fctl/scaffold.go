package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"text/template"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Defaults written by fctl init. docs/init.md explains each choice, and the
// generated files repeat the reason in comments; change them together (the
// goldens in testdata/init/ will flag the diff).
const (
	// initSchemaVersion is the spec version fctl init writes.
	// TestInitDefaults checks it is one schemas.Versions() supports.
	initSchemaVersion = "0.2.0"
	// initModel is the default model: Claude Sonnet 5.5.
	initModel     = "claude-sonnet-5-5"
	initModelName = "Claude Sonnet 5.5"
	// initStrongerModel is named in the comment as the choice for harder work.
	initStrongerModel     = "claude-opus-5-5"
	initStrongerModelName = "Claude Opus 5.5"
	// initDockerImage is the default runner image.
	initDockerImage = "node:24-trixie"
	initRunner      = "linux"   // runners/linux.yaml
	initForeman     = "foreman" // workers/foreman/worker.md
	initCodeForge   = "github"
)

//go:embed templates/init/*.tmpl
var initFS embed.FS

// initTemplates holds the scaffold templates. It is text/template, not
// html/template, which would escape quotes.
var initTemplates = template.Must(template.New("init").
	Funcs(template.FuncMap{"yaml": yamlScalar}).
	Option("missingkey=error").
	ParseFS(initFS, "templates/init/*.tmpl"))

// initData is what the templates read.
type initData struct {
	SchemaVersion, Name, Owner, Repo, CodeForge string
	Harness, Model, ModelName, StrongerModel    string
	StrongerModelName, Runner, DockerImage      string
	Delivery                                    string // string(spec.DefaultDeliveryMode)
	OtherModes                                  string // the other configurable modes, ", "-joined
}

// initOutFile is one generated file.
type initOutFile struct {
	Path    string // slash-separated, relative to the factory directory
	Content []byte
	// Keep marks a file that belongs to the user once it exists: init never
	// overwrites it, and it is not a conflict.
	Keep bool
}

// yamlScalar renders s as a single-line YAML scalar, quoted only when YAML
// would otherwise read it as something else (123, true, null, "a: b").
func yamlScalar(s string) (string, error) {
	b, err := yaml.Marshal(s)
	if err != nil {
		return "", err
	}
	out := strings.TrimSuffix(string(b), "\n")
	if strings.Contains(out, "\n") {
		return "", fmt.Errorf("%q does not fit on one YAML line", s)
	}
	return out, nil
}

var (
	ownerRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$`)
	repoRE  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// parseRepo splits a --repo value into owner and name, using GitHub's rules
// (a little lenient: consecutive hyphens in the owner are accepted).
func parseRepo(s string) (owner, name string, err error) {
	bad := func(hint string) error {
		return fmt.Errorf("invalid --repo %q: want owner/name of a GitHub repository, for example --repo acme/widgets%s", s, hint)
	}
	if strings.Contains(s, "://") || strings.HasPrefix(s, "github.com/") {
		return "", "", bad("; pass only owner/name, not a URL")
	}
	owner, name, ok := strings.Cut(s, "/")
	if !ok || strings.Contains(name, "/") {
		return "", "", bad("")
	}
	if strings.HasSuffix(strings.ToLower(name), ".git") {
		return "", "", bad("; drop the .git suffix")
	}
	if len(owner) > 39 || !ownerRE.MatchString(owner) ||
		len(name) > 100 || !repoRE.MatchString(name) || name == "." || name == ".." {
		return "", "", bad("")
	}
	return owner, name, nil
}

// initName returns the factory name: the trimmed --name, or "<repo> factory".
func initName(name, repo string, given bool) (string, error) {
	if !given {
		return repo + " factory", nil
	}
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", errors.New("invalid --name: must not be blank")
	case utf8.RuneCountInString(name) > 100:
		return "", errors.New("invalid --name: must be at most 100 characters")
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", errors.New("invalid --name: must be a single line without control characters")
	}
	return name, nil
}

// renderInit renders the scaffold files in display order.
func renderInit(owner, repo, name string) ([]initOutFile, error) {
	var other []string
	for _, m := range spec.ConfigurableDeliveryModes() {
		if m != spec.DefaultDeliveryMode {
			other = append(other, string(m))
		}
	}
	data := initData{
		SchemaVersion: initSchemaVersion, Name: name, Owner: owner, Repo: repo,
		CodeForge: initCodeForge, Harness: harness.ClaudeCode,
		Model: initModel, ModelName: initModelName,
		StrongerModel: initStrongerModel, StrongerModelName: initStrongerModelName,
		Runner: initRunner, DockerImage: initDockerImage,
		Delivery:   string(spec.DefaultDeliveryMode),
		OtherModes: strings.Join(other, ", "),
	}
	specs := []struct {
		tmpl, path string
		keep       bool
	}{
		{"factory.yaml.tmpl", factoryFile, false},
		{"worker.md.tmpl", path.Join("workers", initForeman, "worker.md"), false},
		{"runner.yaml.tmpl", path.Join("runners", initRunner+".yaml"), false},
		{"AGENTS.md.tmpl", "AGENTS.md", true},
		{"CLAUDE.md.tmpl", "CLAUDE.md", true},
	}
	files := make([]initOutFile, 0, len(specs))
	for _, s := range specs {
		var b bytes.Buffer
		if err := initTemplates.ExecuteTemplate(&b, s.tmpl, data); err != nil {
			return nil, fmt.Errorf("rendering %s: %w", s.path, err)
		}
		files = append(files, initOutFile{Path: s.path, Content: b.Bytes(), Keep: s.keep})
	}
	return files, nil
}
