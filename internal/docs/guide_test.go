package docs

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// marker comes before each block of getting-started.md that needs no
// tokens or Docker; TestGettingStarted runs those blocks as written.
const marker = "<!-- docs-test -->"

// testedBlocks returns the sh blocks that follow the marker.
func testedBlocks(t *testing.T, md string) []string {
	t.Helper()
	var out []string
	rest := md
	for {
		i := strings.Index(rest, marker)
		if i < 0 {
			return out
		}
		rest = strings.TrimLeft(rest[i+len(marker):], "\n")
		if !strings.HasPrefix(rest, "```sh\n") {
			t.Fatalf("%s is not followed by a ```sh block", marker)
		}
		rest = rest[len("```sh\n"):]
		end := strings.Index(rest, "\n```\n")
		if end < 0 {
			t.Fatal("unterminated block after " + marker)
		}
		out = append(out, rest[:end+1])
		rest = rest[end:]
	}
}

// TestGettingStarted runs the token-free commands of
// docs/getting-started.md (init, validate, validate --explain, graph) in
// order, in an empty directory, with the fctl built from this tree.
func TestGettingStarted(t *testing.T) {
	if testing.Short() {
		t.Skip("builds fctl")
	}
	b, err := os.ReadFile(filepath.Join(root, "docs", "getting-started.md"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := testedBlocks(t, string(b))
	script := strings.Join(blocks, "")
	for _, want := range []string{"fctl init ", "fctl validate\n", "fctl validate --explain", "fctl graph"} {
		if !strings.Contains(script, want) {
			t.Errorf("the tested blocks no longer run %q", strings.TrimSpace(want))
		}
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "fctl"), "./cmd/fctl")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	work := filepath.Join(tmp, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "set -eux\n"+script)
	cmd.Dir = work
	cmd.Env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + filepath.Join(tmp, "home"),
		"FCTL_STATE_DIR=" + filepath.Join(tmp, "state"),
		"GIT_CONFIG_NOSYSTEM=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the getting-started commands failed: %v\n%s", err, out)
	}
	for _, want := range []string{"valid: 0 errors, 0 warnings", "flowchart TD", "worker foreman", "review<br/>child run: reviewer"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
