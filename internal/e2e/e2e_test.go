//go:build e2e

package e2e

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/leaktest"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

const (
	factoryDir = "../../testdata/e2e/factory"
	targetDir  = "../../testdata/e2e/target"
	githubAPI  = "https://api.github.com"
	runTimeout = "30m"
)

// env is one end-to-end run's setup.
type env struct {
	bin      string // the fctl binary under test
	state    string // --state-dir
	factory  string
	repo     string // owner/name
	claude   string // Claude Code token
	copilot  string // Copilot token; only the tests that use Copilot set it
	github   string // GitHub token
	childEnv []string
	runs     []string // run IDs, for the leftover check
	// canary is a worker secret every e2e factory's workers get and every
	// setup prints, so the scans check worker-secret masking too.
	canary  string
	outputs []string // everything fctl printed, for the canary scans
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

func setup(t *testing.T) *env {
	t.Helper()
	return setupWith(t, factoryDir)
}

// setupWith builds fctl and copies the factory at src, which is written
// for defaultRepo. For another FCTL_E2E_REPO, fctl init's factory is
// generated for it, and any other factory has its repository rewritten.
func setupWith(t *testing.T, src string) *env {
	t.Helper()
	e := newEnv(t)
	e.claude = claudeToken()
	if e.claude == "" || e.github == "" {
		t.Fatal("make e2e needs a Claude Code setup-token (FCTL_E2E_CLAUDE_TOKEN or CLAUDE_CODE_OAUTH_TOKEN) " +
			"and a GitHub token for the target repository (FCTL_E2E_GITHUB_TOKEN, GH_TOKEN or GITHUB_TOKEN); see testdata/e2e/README.md")
	}
	e.build(t)
	e.factory = e.copyFactory(t, src)
	return e
}

func claudeToken() string { return firstEnv("FCTL_E2E_CLAUDE_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN") }

func copilotToken() string { return firstEnv("FCTL_E2E_COPILOT_TOKEN", "COPILOT_GITHUB_TOKEN") }

// newEnv is a run's setup without any harness token.
func newEnv(t *testing.T) *env {
	t.Helper()
	return &env{
		repo:   firstEnv("FCTL_E2E_REPO"),
		github: firstEnv("FCTL_E2E_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"),
		state:  t.TempDir(),
	}
}

// build builds the binary under test and its environment.
func (e *env) build(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("make e2e needs the docker CLI and a running Docker daemon")
	}

	// Build the binary under test.
	e.bin = filepath.Join(t.TempDir(), "fctl")
	if out, err := exec.Command("go", "build", "-o", e.bin, "../../cmd/fctl").CombinedOutput(); err != nil {
		t.Fatalf("building fctl: %v\n%s", err, out)
	}

	// The child sees no host tokens or secrets: it gets them only through
	// fctl auth login and fctl auth github, into its own state directory.
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "CLAUDE_CODE_OAUTH_TOKEN", k == "COPILOT_GITHUB_TOKEN", k == "GH_TOKEN", k == "GITHUB_TOKEN", k == "FCTL_STATE_DIR",
			strings.HasPrefix(k, "FCTL_SECRET_"), strings.HasPrefix(k, "FCTL_E2E_"):
			continue
		}
		e.childEnv = append(e.childEnv, kv)
	}
	rnd := make([]byte, 12)
	_, _ = rand.Read(rnd)
	e.canary = "e2e-LEAKc4n4ry-" + hex.EncodeToString(rnd)
	e.childEnv = append(e.childEnv, "FCTL_SECRET_"+canarySecret+"="+e.canary)

	if e.repo == "" {
		e.repo = defaultRepo
	}
}

// copyFactory copies the factory at src to a temporary directory for this
// run, pointed at e.repo and FCTL_E2E_MODEL, and returns its path. The
// committed factories stay as they are.
func (e *env) copyFactory(t *testing.T, src string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "factory")
	switch {
	case e.repo == defaultRepo:
		copyDir(t, src, dir)
	case src == factoryDir:
		// The committed fctl init output, generated afresh for another repository.
		gen := *e
		gen.factory = dir
		if out, code := gen.fctl(t, "", "init", dir, "--repo", e.repo); code != 0 {
			t.Fatalf("fctl init --repo %s: exit %d\n%s", e.repo, code, out)
		}
	default:
		copyDir(t, src, dir)
		setRepo(t, dir, e.repo)
	}
	// FCTL_E2E_MODEL names a Claude Code model, so a Copilot factory keeps
	// its own.
	if m := firstEnv("FCTL_E2E_MODEL"); m != "" && src != copilotDir {
		setModel(t, dir, m)
	}
	addCanary(t, dir)
	return dir
}

// canarySecret is the worker secret addCanary gives every worker.
const canarySecret = "E2E_CANARY"

// addCanary gives the copied factory's workers the canary secret and
// makes every runner's setup print it, so the canary scans cover a worker
// secret in setup output, events and logs. Only the copy changes.
func addCanary(t *testing.T, dir string) {
	t.Helper()
	p := filepath.Join(dir, "factory.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(b, []byte("\nworkerDefaults:\n")) != 1 || bytes.Contains(b, []byte("\n  secrets:")) {
		t.Fatalf("%s: cannot add the canary secret to workerDefaults", p)
	}
	b = bytes.Replace(b, []byte("\nworkerDefaults:\n"), []byte("\nworkerDefaults:\n  secrets: ["+canarySecret+"]\n"), 1)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	runners, _ := filepath.Glob(filepath.Join(dir, "runners", "*.yaml"))
	for _, r := range runners {
		b, err := os.ReadFile(r)
		if err != nil {
			t.Fatal(err)
		}
		line := []byte("  - echo \"setup sees $" + canarySecret + "\"\n")
		if i := bytes.Index(b, []byte("\nsetupCommands:\n")); i >= 0 {
			at := i + len("\nsetupCommands:\n")
			b = append(b[:at:at], append(line, b[at:]...)...)
		} else {
			b = append(append(b, "setupCommands:\n"...), line...)
		}
		if err := os.WriteFile(r, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// setRepo points a copied factory written for defaultRepo at repo.
func setRepo(t *testing.T, dir, repo string) {
	t.Helper()
	p := filepath.Join(dir, "factory.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	dOwner, dName, _ := strings.Cut(defaultRepo, "/")
	owner, name, _ := strings.Cut(repo, "/")
	old := "  - owner: " + dOwner + "\n    name: " + dName + "\n"
	if bytes.Count(b, []byte(old)) != 1 {
		t.Fatalf("%s does not name %s once", p, defaultRepo)
	}
	b = bytes.Replace(b, []byte(old), []byte("  - owner: "+owner+"\n    name: "+name+"\n"), 1)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// modelRE matches workerDefaults.harness.model in fctl init's factory.yaml.
var modelRE = regexp.MustCompile(`(?m)^    model: \S+$`)

// setModel switches the copied factory to model. Only the temporary copy
// changes: testdata/e2e/factory stays fctl init's output.
func setModel(t *testing.T, dir, model string) {
	t.Helper()
	p := filepath.Join(dir, "factory.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(modelRE.FindAll(b, -1)); n != 1 {
		t.Fatalf("factory.yaml has %d workerDefaults.harness.model lines, want 1; has fctl init's scaffold changed?", n)
	}
	b = modelRE.ReplaceAll(b, []byte("    model: "+model))
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("model %s", model)
}

// fctl runs the binary under test and returns its combined output and exit code.
func (e *env) fctl(t *testing.T, stdin string, args ...string) (string, int) {
	t.Helper()
	stdout, stderr, code := e.fctlSplit(t, stdin, args...)
	return stdout + stderr, code
}

func (e *env) fctlSplit(t *testing.T, stdin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(e.bin, append([]string{"--state-dir", e.state, "--factory", e.factory}, args...)...)
	cmd.Env = e.childEnv
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	e.outputs = append(e.outputs, "fctl "+strings.Join(args, " ")+"\n"+out.String()+errb.String())
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		t.Fatalf("running fctl %v: %v", args, err)
	}
	return out.String(), errb.String(), code
}

// summary is the last line of fctl run --output json.
type summary struct {
	Type  string `json:"type"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Run   struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Reason   string `json:"reason"`
		Error    string `json:"error"`
		Stage    string `json:"stage"` // where a paused run waits
		Gate     string `json:"gate"`
		Delivery struct {
			Outcome  string   `json:"outcome"`
			PRs      []string `json:"prs"`
			Branches []string `json:"branches"`
			PatchDir string   `json:"patchDir"`
			Report   string   `json:"report"`
			Note     string   `json:"note"`
			Changed  bool     `json:"changed"`
		} `json:"delivery"`
	} `json:"run"`
}

// run starts fctl run with --output json and returns its summary.
func (e *env) run(t *testing.T, task string, args ...string) summary {
	t.Helper()
	start := time.Now()
	args = append(append([]string{"--output", "json", "run", "--timeout", runTimeout}, args...), task)
	stdout, stderr, code := e.fctlSplit(t, "", args...)
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	var s summary
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &s); err != nil || s.Type != "run.summary" {
		t.Fatalf("fctl %v: exit %d, no summary line (%v)\nstdout:\n%s\nstderr:\n%s", args, code, err, tail(stdout, 40), stderr)
	}
	if s.Run.ID != "" {
		e.runs = append(e.runs, s.Run.ID)
	}
	t.Logf("run %s (%v): exit %d, %s, outcome %q", s.Run.ID, time.Since(start).Round(time.Second), code, s.Run.Status, s.Run.Delivery.Outcome)
	if code != 0 || !s.OK {
		t.Fatalf("fctl %v: exit %d: %s %s %s\nstderr:\n%s\nlogs:\n%s", args, code, s.Run.Reason, s.Run.Error, s.Error, stderr, e.logs(t, s.Run.ID))
	}
	return s
}

func (e *env) logs(t *testing.T, id string) string {
	t.Helper()
	if id == "" {
		return ""
	}
	out, _ := e.fctl(t, "", "runs", "logs", id)
	return tail(out, 60)
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// TestEndToEnd is M1's exit condition: the unedited fctl init factory fixes a
// failing test in a real repository and opens a draft pull request whose CI
// passes; report, local and update-pr runs work against the same repository;
// no token reaches the state directory or a sandbox volume; and everything the
// test created on GitHub is removed.
func TestEndToEnd(t *testing.T) {
	e := setup(t)
	gh := &githubClient{token: e.github}
	owner, name, _ := strings.Cut(e.repo, "/")
	t.Logf("target %s, state %s", e.repo, e.state)

	e.login(t)

	// Cleanups on GitHub and Docker belong to the whole test, not to the
	// step that created the resource: later steps use them.
	top := t
	cleanup := t.Cleanup
	var keptRun string
	cleanup(func() {
		if keptRun != "" {
			removeRunResources(t, keptRun)
		}
	})

	// 1. The default mode, draft-pr: a draft pull request whose CI passes.
	var pr ghPull
	t.Run("draft-pr", func(t *testing.T) {
		s := e.run(t, "Fix the failing test")
		for _, b := range s.Run.Delivery.Branches {
			if _, branch, ok := strings.Cut(b, ":"); ok {
				cleanup(func() { gh.deleteBranch(top, owner, name, branch) })
			}
		}
		if s.Run.Delivery.Outcome != "opened" || len(s.Run.Delivery.PRs) != 1 {
			t.Fatalf("delivery %+v", s.Run.Delivery)
		}
		url := s.Run.Delivery.PRs[0]
		number := prNumber(t, url)
		cleanup(func() { gh.closePR(top, owner, name, number) })
		pr = gh.pull(t, owner, name, number)
		if !pr.Draft || pr.State != "open" || pr.Base.Ref != gh.defaultBranch(t, owner, name) {
			t.Fatalf("pull request %s: draft %v, state %s, base %s", url, pr.Draft, pr.State, pr.Base.Ref)
		}
		gh.waitForChecks(t, owner, name, pr.Head.SHA, ciTimeout())
		t.Logf("pull request %s is a draft and its checks passed", url)
	})
	if pr.Number == 0 {
		t.Fatal("the draft-pr run did not open a pull request; the later steps need it")
	}

	// 2. report: an answer, no pull request.
	t.Run("report", func(t *testing.T) {
		s := e.run(t, "Which test in this repository fails, and why? Answer only; do not change any files.", "--deliver", "report")
		if s.Run.Delivery.Outcome != "reported" || strings.TrimSpace(s.Run.Delivery.Report) == "" || len(s.Run.Delivery.PRs) > 0 {
			t.Fatalf("delivery %+v", s.Run.Delivery)
		}
		if !strings.Contains(strings.ToLower(s.Run.Delivery.Report), "mean") {
			t.Errorf("the report does not mention mean:\n%s", s.Run.Delivery.Report)
		}
	})

	// 3. local: a bundle and a patch series that fix the test.
	t.Run("local", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "out")
		s := e.run(t, "Fix the failing test", "--deliver", "local", "--out", out)
		if s.Run.Delivery.Outcome != "exported" || s.Run.Delivery.PatchDir != out {
			t.Fatalf("delivery %+v", s.Run.Delivery)
		}
		bundle, patch := filepath.Join(out, "final.bundle"), filepath.Join(out, "changes.patch")
		if b, err := exec.Command("git", "bundle", "list-heads", bundle).CombinedOutput(); err != nil || len(b) == 0 {
			t.Fatalf("git bundle list-heads: %v\n%s", err, b)
		}
		checkPatchFixes(t, patch)
	})

	// 4. update-pr: new commits on the draft pull request's branch.
	t.Run("update-pr", func(t *testing.T) {
		before := pr.Head.SHA
		s := e.run(t, "Make mean throw a RangeError when the list is empty, and add a test for it.",
			"--deliver", "update-pr", "--pr", pr.HTMLURL, "--keep-sandbox")
		keptRun = s.Run.ID
		if s.Run.Delivery.Outcome != "pushed" {
			t.Fatalf("delivery %+v", s.Run.Delivery)
		}
		pushed := gh.branchSHA(t, owner, name, pr.Head.Ref)
		if pushed == before {
			t.Fatalf("branch %s is still at %s after the push", pr.Head.Ref, before)
		}
		if st := gh.compare(t, owner, name, before, pushed); st != "ahead" {
			t.Fatalf("the new head is %s of the old one, want ahead (a fast-forward)", st)
		}
		after := gh.waitForHead(t, owner, name, pr.Number, pushed)
		if after.State != "open" || after.Head.Ref != pr.Head.Ref {
			t.Fatalf("pull request %s: state %s, head %s", after.HTMLURL, after.State, after.Head.Ref)
		}
	})

	// 5. Canary: neither token appears in the state directory (outside the
	// secrets file that holds them) or in the kept run's volumes.
	t.Run("canary", func(t *testing.T) {
		needles := e.needles()
		scanned := e.scanState(t, needles)
		if keptRun == "" {
			t.Fatal("no kept run to scan")
		}
		for _, vol := range workspace.VolumesFor(keptRun).All() {
			scanned += scanVolume(t, vol, needles)
		}
		t.Logf("scanned %d files", scanned)
	})

	// Nothing is left behind by the runs that did not keep their sandbox.
	t.Run("leftovers", func(t *testing.T) { e.checkLeftovers(t, keptRun) })
}

// login signs in the way a person would, with each token the test has, then
// checks the factory and the preflight.
func (e *env) login(t *testing.T) {
	t.Helper()
	if e.claude != "" {
		if out, code := e.fctl(t, e.claude+"\n", "auth", "login"); code != 0 {
			t.Fatalf("auth login: exit %d\n%s", code, out)
		}
	}
	if e.copilot != "" {
		if out, code := e.fctl(t, e.copilot+"\n", "auth", "login", "--harness", "copilot"); code != 0 {
			t.Fatalf("auth login --harness copilot: exit %d\n%s", code, out)
		}
	}
	if out, code := e.fctl(t, e.github+"\n", "auth", "github"); code != 0 {
		t.Fatalf("auth github: exit %d\n%s", code, out)
	}
	if out, code := e.fctl(t, "", "validate", "--strict"); code != 0 {
		t.Fatalf("validate: exit %d\n%s", code, out)
	}
	if out, code := e.fctl(t, "", "auth", "check"); code != 0 {
		t.Fatalf("auth check: exit %d\n%s", code, out)
	}
}

func (e *env) needles() map[string][]byte {
	return canaries(map[string]string{"Claude Code token": e.claude, "Copilot token": e.copilot, "GitHub token": e.github, "worker secret": e.canary})
}

// scanState checks every file in the state directory, except the secrets
// file that holds the tokens on purpose, for the needles. It returns how
// many files it read.
func (e *env) scanState(t *testing.T, needles map[string][]byte) int {
	t.Helper()
	scanned := 0
	err := filepath.WalkDir(e.state, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Base(path) == "secrets.yaml" {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		for label, n := range needles {
			if bytes.Contains(b, n) {
				t.Errorf("%s found in %s", label, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// And everything fctl printed.
	for _, o := range e.outputs {
		scanned++
		head, _, _ := strings.Cut(o, "\n")
		for label, n := range needles {
			if bytes.Contains([]byte(o), n) {
				t.Errorf("%s found in the output of %s", label, head)
			}
		}
	}
	return scanned
}

// checkLeftovers fails when a run left a container behind, or volumes
// unless it is kept.
func (e *env) checkLeftovers(t *testing.T, kept string) {
	t.Helper()
	for _, id := range e.runs {
		for _, kind := range []string{"ps -aq", "volume ls -q", "network ls -q"} {
			if id == kept && kind == "volume ls -q" {
				continue
			}
			args := append(strings.Fields(kind), "--filter", "label=fctl.run="+id)
			out, err := exec.Command("docker", args...).Output()
			if err != nil || strings.TrimSpace(string(out)) != "" {
				t.Errorf("docker %s for run %s: %q %v", kind, id, out, err)
			}
		}
	}
}

func ciTimeout() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("FCTL_E2E_CI_TIMEOUT")); err == nil {
		return d
	}
	return 15 * time.Minute
}

// canaries returns every form of each value that must not appear: the value,
// its base64 encodings, and the base64 of the HTTP Basic credential git sends.
func canaries(values map[string]string) map[string][]byte {
	out := map[string][]byte{}
	for label, v := range values {
		if v == "" {
			continue
		}
		for enc, form := range leaktest.Encodings(v) {
			out[label+" ("+enc+")"] = []byte(form)
		}
		out[label+" (basic auth)"] = []byte(base64.StdEncoding.EncodeToString([]byte("x-access-token:" + v)))
	}
	return out
}

// scanVolume streams vol out as a tar from a throwaway container and checks
// every file for the needles. It returns how many files it read.
func scanVolume(t *testing.T, vol string, needles map[string][]byte) int {
	t.Helper()
	cmd := exec.Command("docker", "run", "--rm", "--network", "none", "--user", "1000:1000",
		"-v", vol+":/v:ro", "--entrypoint", "tar", workspace.HelperImage, "-C", "/v", "-cf", "-", ".")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	n := 0
	tr := tar.NewReader(bufio.NewReader(stdout))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("reading %s: %v", vol, err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		n++
		for label, nd := range needles {
			if bytes.Contains(b, nd) {
				t.Errorf("%s found in volume %s at %s", label, vol, h.Name)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("tar of %s: %v\n%s", vol, err, errb.String())
	}
	if n == 0 && strings.HasSuffix(vol, "-workspace") {
		t.Errorf("volume %s is empty; was the sandbox kept?", vol)
	}
	return n
}

func removeRunResources(t *testing.T, id string) {
	t.Helper()
	for _, kind := range [][]string{{"ps", "-aq"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
		out, err := exec.Command("docker", append(kind, "--filter", "label=fctl.run="+id)...).Output()
		if err != nil {
			continue
		}
		ids := strings.Fields(string(out))
		if len(ids) == 0 {
			continue
		}
		rm := []string{"rm", "-f"}
		switch kind[0] {
		case "volume":
			rm = []string{"volume", "rm", "-f"}
		case "network":
			rm = []string{"network", "rm"}
		}
		if b, err := exec.Command("docker", append(rm, ids...)...).CombinedOutput(); err != nil {
			t.Logf("removing %v: %v %s", ids, err, b)
		}
	}
}

// checkPatchFixes applies the local run's patch series to a copy of the
// target project and runs its tests, when Node.js is installed.
func checkPatchFixes(t *testing.T, patch string) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Log("node is not installed; not running the target's tests on the patch")
		return
	}
	dir := filepath.Join(t.TempDir(), "target")
	copyDir(t, targetDir, dir)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=fctl e2e", "-c", "user.email=e2e@example.invalid",
			"-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "-c", "gc.auto=0"}, args...)...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-q", "-m", "base")
	git("am", "-q", "--3way", patch)
	cmd := exec.Command("node", "--test")
	cmd.Dir = dir
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the target's tests fail with the patch applied: %v\n%s", err, tail(string(b), 30))
	}
}

func copyDir(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func prNumber(t *testing.T, url string) int {
	t.Helper()
	i := strings.LastIndex(url, "/pull/")
	var n int
	if i < 0 {
		t.Fatalf("not a pull request URL: %s", url)
	}
	if _, err := fmt.Sscanf(url[i+len("/pull/"):], "%d", &n); err != nil {
		t.Fatalf("not a pull request URL: %s", url)
	}
	return n
}

// githubClient is the little of the GitHub REST API the test needs.
type githubClient struct {
	token    string
	noChecks bool // the token cannot read check runs
}

type ghPull struct {
	Number  int    `json:"number"`
	State   string `json:"state"`
	Draft   bool   `json:"draft"`
	HTMLURL string `json:"html_url"`
	Head    struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (g *githubClient) do(t *testing.T, method, path string, body, out any, raw ...*json.RawMessage) int {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, githubAPI+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "fctl-e2e")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	if len(raw) > 0 {
		*raw[0] = b
	}
	if out != nil && resp.StatusCode < 300 {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	if resp.StatusCode >= 300 && out != nil {
		t.Fatalf("%s %s: %s\n%s", method, path, resp.Status, b)
	}
	return resp.StatusCode
}

// get fetches path into out and returns the HTTP status; out is filled only
// on success.
func (g *githubClient) get(t *testing.T, path string, out any) int {
	t.Helper()
	var raw json.RawMessage
	st := g.do(t, "GET", path, nil, nil, &raw)
	if st < 300 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
	return st
}

func (g *githubClient) pull(t *testing.T, owner, name string, n int) ghPull {
	t.Helper()
	var p ghPull
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, name, n), nil, &p)
	return p
}

func (g *githubClient) defaultBranch(t *testing.T, owner, name string) string {
	t.Helper()
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s", owner, name), nil, &r)
	return r.DefaultBranch
}

func (g *githubClient) compare(t *testing.T, owner, name, base, head string) string {
	t.Helper()
	var r struct {
		Status string `json:"status"`
	}
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/compare/%s...%s", owner, name, base, head), nil, &r)
	return r.Status
}

// ciRun is one check run or workflow run on a commit.
type ciRun struct {
	Name, Status, Conclusion, URL string
}

// ciRuns lists the CI results for sha. It reads check runs, and falls back
// to Actions workflow runs when the token cannot read checks, which is
// always the case for a fine-grained personal access token.
func (g *githubClient) ciRuns(t *testing.T, owner, name, sha string) []ciRun {
	t.Helper()
	var out []ciRun
	if !g.noChecks {
		var r struct {
			CheckRuns []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				HTMLURL    string `json:"html_url"`
			} `json:"check_runs"`
		}
		st := g.get(t, fmt.Sprintf("/repos/%s/%s/commits/%s/check-runs", owner, name, sha), &r)
		if st < 300 {
			for _, c := range r.CheckRuns {
				out = append(out, ciRun{c.Name, c.Status, c.Conclusion, c.HTMLURL})
			}
			return out
		}
		if st != http.StatusForbidden {
			t.Fatalf("listing check runs on %s: HTTP %d", sha[:7], st)
		}
		t.Log("the token cannot read check runs; reading Actions workflow runs instead")
		g.noChecks = true
	}
	var r struct {
		WorkflowRuns []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	if st := g.get(t, fmt.Sprintf("/repos/%s/%s/actions/runs?head_sha=%s", owner, name, sha), &r); st >= 300 {
		t.Fatalf("listing workflow runs on %s: HTTP %d; give the token Actions: read on the target repository", sha[:7], st)
	}
	for _, w := range r.WorkflowRuns {
		out = append(out, ciRun{w.Name, w.Status, w.Conclusion, w.HTMLURL})
	}
	return out
}

// waitForChecks waits until sha has at least one CI run and every run has
// completed, then requires each to have passed.
func (g *githubClient) waitForChecks(t *testing.T, owner, name, sha string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		runs := g.ciRuns(t, owner, name, sha)
		done := len(runs) > 0
		for _, c := range runs {
			if c.Status != "completed" {
				done = false
			}
		}
		if done {
			for _, c := range runs {
				switch c.Conclusion {
				case "success", "neutral", "skipped":
				default:
					t.Fatalf("CI %s on %s: %s (%s)", c.Name, sha[:7], c.Conclusion, c.URL)
				}
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("CI on %s did not finish within %v (%d runs so far)", sha[:7], timeout, len(runs))
		}
		time.Sleep(15 * time.Second)
	}
}

// branchSHA reads a branch's commit from the git refs API, which reflects a
// push at once (pull request heads catch up a little later).
func (g *githubClient) branchSHA(t *testing.T, owner, name, branch string) string {
	t.Helper()
	var r struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	g.do(t, "GET", fmt.Sprintf("/repos/%s/%s/git/ref/heads/%s", owner, name, branch), nil, &r)
	return r.Object.SHA
}

// waitForHead waits until the pull request's head is sha.
func (g *githubClient) waitForHead(t *testing.T, owner, name string, n int, sha string) ghPull {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		p := g.pull(t, owner, name, n)
		if p.Head.SHA == sha {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatalf("pull request #%d still has head %s, not the pushed %s", n, p.Head.SHA, sha)
		}
		time.Sleep(3 * time.Second)
	}
}

func (g *githubClient) closePR(t *testing.T, owner, name string, n int) {
	t.Helper()
	if st := g.do(t, "PATCH", fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, name, n), map[string]string{"state": "closed"}, nil); st >= 300 {
		t.Errorf("closing %s/%s#%d: HTTP %d", owner, name, n, st)
	}
}

func (g *githubClient) deleteBranch(t *testing.T, owner, name, branch string) {
	t.Helper()
	if st := g.do(t, "DELETE", fmt.Sprintf("/repos/%s/%s/git/refs/heads/%s", owner, name, branch), nil, nil); st >= 300 && st != 404 && st != 422 {
		t.Errorf("deleting branch %s of %s/%s: HTTP %d", branch, owner, name, st)
	}
}
