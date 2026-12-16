package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("schemaVersion: 0.2.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveFactoryDir(t *testing.T) {
	root := t.TempDir()
	// Resolve symlinks in the temp dir path (e.g. /tmp → /private/tmp on macOS).
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("factory.yaml in cwd", func(t *testing.T) {
		dir := filepath.Join(root, "a")
		writeFile(t, filepath.Join(dir, "factory.yaml"))
		got, err := resolveFactoryDir("", dir)
		if err != nil || got != dir {
			t.Fatalf("got %q, %v; want %q", got, err, dir)
		}
	})

	t.Run("walks up to grandparent", func(t *testing.T) {
		dir := filepath.Join(root, "b")
		writeFile(t, filepath.Join(dir, "factory.yaml"))
		deep := filepath.Join(dir, "workers", "foreman")
		if err := os.MkdirAll(deep, 0o755); err != nil {
			t.Fatal(err)
		}
		got, err := resolveFactoryDir("", deep)
		if err != nil || got != dir {
			t.Fatalf("got %q, %v; want %q", got, err, dir)
		}
	})

	t.Run("not found", func(t *testing.T) {
		dir := filepath.Join(root, "c", "d")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// Guard against a stray factory.yaml above the temp dir on the host.
		if _, err := resolveFactoryDir("", dir); err == nil {
			t.Skip("a factory.yaml exists above the temp dir on this machine")
		} else if !strings.Contains(err.Error(), "no factory.yaml found") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("relative flag becomes absolute and skips the walk", func(t *testing.T) {
		got, err := resolveFactoryDir("some/dir", root)
		want := filepath.Join(root, "some", "dir")
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	})

	t.Run("absolute flag is cleaned", func(t *testing.T) {
		got, err := resolveFactoryDir(root+"/x/../y", "/elsewhere")
		want := filepath.Join(root, "y")
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	})

	t.Run("symlinked factory.yaml is not accepted", func(t *testing.T) {
		dir := filepath.Join(root, "e")
		target := filepath.Join(root, "elsewhere", "factory.yaml")
		writeFile(t, target)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "factory.yaml")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		got, err := resolveFactoryDir("", dir)
		if err == nil && got == dir {
			t.Fatalf("accepted symlinked factory.yaml in %s", dir)
		}
	})
}
