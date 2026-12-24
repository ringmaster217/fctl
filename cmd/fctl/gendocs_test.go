package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/docs"
)

// TestCLIDocsCurrent fails when docs/cli no longer matches the commands'
// help. Regenerate it with: go run ./cmd/fctl gen-docs
func TestCLIDocsCurrent(t *testing.T) {
	root, _ := newRootCmd(strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	dir := filepath.Join("..", "..", cliDocsDir)
	want := docs.CLI(root)
	have, err := filepath.Glob(filepath.Join(dir, "fctl*.md"))
	if err != nil {
		t.Fatal(err)
	}
	stale := false
	for _, p := range have {
		if _, ok := want[filepath.Base(p)]; !ok {
			t.Errorf("%s documents a command that no longer exists", p)
			stale = true
		}
	}
	for name, b := range want {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(got, b) {
			t.Errorf("%s is missing or stale", filepath.Join(cliDocsDir, name))
			stale = true
		}
	}
	if stale {
		t.Log("regenerate the CLI reference with: go run ./cmd/fctl gen-docs")
	}
	// Hidden commands stay out of the reference.
	if _, ok := want["fctl_gen-docs.md"]; ok {
		t.Error("the hidden gen-docs command is documented")
	}
}
