//go:build docker

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const testRunnerImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

// TestDockerRunnerShell runs a non-interactive command through runner
// shell's real path: pull, setup, exec as the sandbox user, sweep.
func TestDockerRunnerShell(t *testing.T) {
	dir := initFactory(t, nil)
	runner := `description: test
setupCommands:
  - echo setup-ran > /fctl/state/setup.txt
platform:
  os: linux
  linux:
    dockerImage: ` + testRunnerImage + "\n"
	if err := os.WriteFile(filepath.Join(dir, "runners/linux.yaml"), []byte(runner), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs := runIn(t, "", "--factory", dir, "--state-dir", t.TempDir(), "runner", "shell", "linux", "--no-clone", "--",
		"sh", "-c", `cat /fctl/state/setup.txt; id -u; echo "$HOME"; exit 4`)
	if code != 4 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	if out != "setup-ran\n1000\n/fctl/home\n" {
		t.Fatalf("stdout %q\nstderr %s", out, errs)
	}
	m := regexp.MustCompile(`sandbox ([0-9a-z]{7}):`).FindStringSubmatch(errs)
	if m == nil {
		t.Fatalf("no sandbox id in %q", errs)
	}
	vols, err := exec.Command("docker", "volume", "ls", "-q", "--filter", "name=fctl-"+m[1]).Output()
	if err != nil {
		t.Fatal(err)
	}
	ctrs, err := exec.Command("docker", "ps", "-a", "--filter", "label=fctl.role=shell", "--format", `{{.Label "fctl.run"}}`).Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(vols)) != "" || strings.Contains(string(ctrs), m[1]) {
		t.Fatalf("left behind: volumes %q containers %q", vols, ctrs)
	}
}
