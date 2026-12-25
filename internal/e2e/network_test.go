//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/sandbox/egress"
)

const networkDir = "../../testdata/e2e/network"

// useEgressImage makes sure the children have an egress proxy image: the
// pinned one, FCTL_EGRESS_IMAGE, or one built from images/egress.
func (e *env) useEgressImage(t *testing.T) {
	t.Helper()
	if egress.DefaultImage != "" || os.Getenv(egress.EnvImage) != "" {
		return
	}
	cmd := exec.Command("docker", "build", "-q", "-f", "images/egress/Dockerfile", "-t", "fctl-egress:e2e", ".")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("building the egress image: %v", err)
	}
	id := strings.TrimSpace(string(out))
	t.Logf("egress image %s (built; no digest is pinned yet)", id)
	e.childEnv = append(e.childEnv, egress.EnvImage+"="+id)
}

// egressShown is fctl runs show --output json's egress section.
type egressShown struct {
	Container string   `json:"container"`
	Allowed   []string `json:"allowed"`
	Denied    []struct {
		Host  string `json:"host"`
		Count int    `json:"count"`
	} `json:"denied"`
}

func (e *env) egress(t *testing.T, id string) []egressShown {
	t.Helper()
	out, errs, code := e.fctlSplit(t, "", "--output", "json", "runs", "show", id)
	if code != 0 {
		t.Fatalf("runs show %s: exit %d\n%s", id, code, errs)
	}
	var v struct {
		Egress []egressShown `json:"egress"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("runs show %s: %v", id, err)
	}
	return v.Egress
}

func denied(sections []egressShown, container, host string) bool {
	for _, s := range sections {
		if s.Container != container {
			continue
		}
		for _, d := range s.Denied {
			if d.Host == host && d.Count > 0 {
				return true
			}
		}
	}
	return false
}

// setPolicy replaces the foreman's networkPolicy in the copied factory.
func setPolicy(t *testing.T, dir, policy string) {
	t.Helper()
	p := filepath.Join(dir, "workers", "foreman", "worker.md")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	old := []byte("networkPolicy:\n  allowedHosts: [registry.npmjs.org]\n")
	if bytes.Count(b, old) != 1 {
		t.Fatalf("%s: cannot find the allowlist", p)
	}
	if err := os.WriteFile(p, bytes.Replace(b, old, []byte(policy), 1), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dropRegistrySetup removes the registry request from the copied runner.
func dropRegistrySetup(t *testing.T, dir string) {
	t.Helper()
	p := filepath.Join(dir, "runners", "linux.yaml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	line := []byte("  - npm view is-number@7.0.0 version\n")
	if bytes.Count(b, line) != 1 {
		t.Fatalf("%s: cannot find the registry request", p)
	}
	if err := os.WriteFile(p, bytes.Replace(b, line, nil, 1), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestNetworkEndToEnd is M4's network exit condition: a run under an
// allowlist sets up, fixes the test and opens a draft pull request while its
// script gate is denied example.com; under deny-all the agent still answers
// and setup fails naming the registry; no token or worker secret reaches the
// state directory, the egress logs or the kept volumes; and fctl doctor
// passes on the host.
func TestNetworkEndToEnd(t *testing.T) {
	e := setupWith(t, networkDir)
	e.useEgressImage(t)
	gh := &githubClient{token: e.github}
	owner, name, _ := strings.Cut(e.repo, "/")
	k := &tracker{top: t, gh: gh, owner: owner, name: name, seen: map[string]bool{}}
	e.login(t)

	var keptRun string
	t.Cleanup(func() {
		if keptRun != "" {
			removeRunResources(t, keptRun)
		}
	})

	// 5. fctl doctor passes on the e2e host, inside the factory.
	t.Run("doctor", func(t *testing.T) {
		if out, code := e.fctl(t, "", "doctor"); code != 0 {
			t.Fatalf("fctl doctor: exit %d\n%s", code, out)
		}
	})

	// 1. Under the allowlist: setup reaches the registry, the agent fixes
	// the test, the script gate is denied example.com and routes to end,
	// and the run opens a draft pull request.
	t.Run("allowlist", func(t *testing.T) {
		s, code, stderr := e.command(t, "run", "--timeout", bpTimeout, "--keep-sandbox", "Fix the failing test")
		k.track(t, s)
		keptRun = s.Run.ID
		if code != 0 || s.Run.Status != "succeeded" {
			t.Fatalf("exit %d, %s %s: %s\nstderr:\n%s\n%s", code, s.Run.Status, s.Run.Reason, s.Run.Error, stderr, e.decisions(t, s.Run.ID))
		}
		path := e.path(t, s.Run.ID)
		if got := finished(path, ""); !slices.Equal(got, []string{"implement"}) {
			t.Fatalf("path %v, want [implement] (reached means example.com got through)\n%s", got, e.decisions(t, s.Run.ID))
		}
		impl := attempts(path, "implement")[0]
		if len(impl.Gates) != 1 || impl.Gates[0].Script == nil || impl.Gates[0].Script.ExitCode == 0 {
			t.Fatalf("the egress gate's script did not fail: %+v", impl.Gates)
		}
		if impl.Route == nil || impl.Route.Target != "end" {
			t.Fatalf("route %+v, want end", impl.Route)
		}
		sections := e.egress(t, s.Run.ID)
		if !denied(sections, "script", "example.com") {
			t.Errorf("runs show does not list example.com as denied for the script gate: %+v", sections)
		}
		if denied(sections, "agent", "registry.npmjs.org") {
			t.Errorf("the registry was denied under the allowlist: %+v", sections)
		}
		if out, _ := e.fctl(t, "", "runs", "show", s.Run.ID); !strings.Contains(out, "example.com") {
			t.Errorf("runs show text does not name example.com:\n%s", out)
		}
		if len(s.Run.Delivery.PRs) != 1 {
			t.Fatalf("delivery %+v, want one draft pull request", s.Run.Delivery)
		}
		pr := gh.pull(t, owner, name, prNumber(t, s.Run.Delivery.PRs[0]))
		if !pr.Draft || pr.State != "open" {
			t.Fatalf("pull request %s: draft %v, state %s", pr.HTMLURL, pr.Draft, pr.State)
		}
		gh.waitForChecks(t, owner, name, pr.Head.SHA, ciTimeout())
	})

	// 2. The foreman at deny-all: the agent still answers (it reaches the
	// model API), and the registry request in setup fails, naming the host.
	t.Run("deny-all", func(t *testing.T) {
		orig := e.factory
		defer func() { e.factory = orig }()

		e.factory = e.copyFactory(t, networkDir)
		setPolicy(t, e.factory, "networkPolicy: {}\n")
		dropRegistrySetup(t, e.factory)
		s := e.run(t, "Which test in this repository fails, and why? Answer only; do not change any files.",
			"--worker", "foreman", "--deliver", "report")
		if strings.TrimSpace(s.Run.Delivery.Report) == "" {
			t.Fatalf("no answer under deny-all: %+v", s.Run.Delivery)
		}

		e.factory = e.copyFactory(t, networkDir)
		setPolicy(t, e.factory, "networkPolicy: {}\n")
		f, code, _ := e.command(t, "run", "--timeout", runTimeout, "--worker", "foreman", "--deliver", "report", "Say hello.")
		if code == 0 || f.Run.Reason != "setup-failed" || !strings.Contains(f.Run.Error, "registry.npmjs.org") {
			t.Fatalf("exit %d, reason %q, error %q; want setup-failed naming registry.npmjs.org", code, f.Run.Reason, f.Run.Error)
		}
		if !denied(e.egress(t, f.Run.ID), "agent", "registry.npmjs.org") {
			t.Errorf("runs show does not list registry.npmjs.org as denied")
		}
	})

	// 3. The canary scan over every pass: the state directory (including the
	// egress logs, egress.jsonl), everything fctl printed, and the kept
	// run's volumes.
	t.Run("canary", func(t *testing.T) {
		needles := e.needles()
		scanned := e.scanState(t, needles)
		logs, _ := filepath.Glob(filepath.Join(e.state, "runs", "*", "*egress.jsonl"))
		if len(logs) == 0 {
			t.Error("no egress log in the state directory")
		}
		if keptRun == "" {
			t.Fatal("no kept run to scan")
		}
		// A blueprint run's volumes are per scope, so list them by label.
		out, err := exec.Command("docker", "volume", "ls", "-q", "--filter", "label=fctl.run="+keptRun).Output()
		if err != nil {
			t.Fatal(err)
		}
		vols := strings.Fields(string(out))
		if len(vols) == 0 {
			t.Fatalf("the kept run %s has no volumes", keptRun)
		}
		for _, vol := range vols {
			scanned += scanVolume(t, vol, needles)
		}
		t.Logf("scanned %d files in the state directory, %d volumes and %d egress logs", scanned, len(vols), len(logs))
	})

	t.Run("leftovers", func(t *testing.T) { e.checkLeftovers(t, keptRun) })
}

// TestReleaseEndToEnd installs fctl from a release archive into a clean
// directory, checks its checksum and provenance, and runs M1's draft-pr pass
// with that binary. FCTL_E2E_RELEASE names the tag (such as v1.0.0-rc.1)
// and FCTL_E2E_RELEASE_REPO the repository (default ringmaster217/fctl);
// the download uses the host's gh login.
func TestReleaseEndToEnd(t *testing.T) {
	tag := os.Getenv("FCTL_E2E_RELEASE")
	if tag == "" {
		t.Skip("FCTL_E2E_RELEASE is not set: no release to install (testdata/e2e/README.md)")
	}
	repo := firstEnv("FCTL_E2E_RELEASE_REPO")
	if repo == "" {
		repo = "ringmaster217/fctl"
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Fatal("the release pass needs the gh CLI, signed in to an account that can read the release")
	}
	e := setup(t)
	gh := &githubClient{token: e.github}
	owner, name, _ := strings.Cut(e.repo, "/")

	dir := t.TempDir()
	goos, goarch := hostPlatform(t)
	archive := "fctl_" + strings.TrimPrefix(tag, "v") + "_" + goos + "_" + goarch + ".tar.gz"
	dl := exec.Command("gh", "release", "download", tag, "--repo", repo, "--dir", dir, "--pattern", archive, "--pattern", "checksums.txt")
	if out, err := dl.CombinedOutput(); err != nil {
		t.Fatalf("gh release download: %v\n%s", err, out)
	}
	sums, err := os.ReadFile(filepath.Join(dir, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, archive))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if !regexp.MustCompile(`(?m)^` + hex.EncodeToString(sum[:]) + `\s+` + regexp.QuoteMeta(archive) + `$`).Match(sums) {
		t.Fatalf("%s does not match checksums.txt", archive)
	}
	if out, err := exec.Command("gh", "attestation", "verify", filepath.Join(dir, archive), "--repo", repo).CombinedOutput(); err != nil {
		t.Fatalf("gh attestation verify: %v\n%s", err, out)
	}
	if out, err := exec.Command("tar", "-xzf", filepath.Join(dir, archive), "-C", dir, "fctl").CombinedOutput(); err != nil {
		t.Fatalf("unpacking: %v\n%s", err, out)
	}
	e.bin = filepath.Join(dir, "fctl")
	if out, code := e.fctl(t, "", "--version"); code != 0 || strings.TrimSpace(out) != "fctl version "+tag {
		t.Fatalf("fctl --version: exit %d, %q; want the tag %s", code, out, tag)
	}

	e.login(t)
	s := e.run(t, "Fix the failing test")
	for _, url := range s.Run.Delivery.PRs {
		n := prNumber(t, url)
		t.Cleanup(func() { gh.closePR(t, owner, name, n) })
	}
	for _, br := range s.Run.Delivery.Branches {
		if _, branch, ok := strings.Cut(br, ":"); ok {
			t.Cleanup(func() { gh.deleteBranch(t, owner, name, branch) })
		}
	}
	if s.Run.Delivery.Outcome != "opened" || len(s.Run.Delivery.PRs) != 1 {
		t.Fatalf("delivery %+v", s.Run.Delivery)
	}
	pr := gh.pull(t, owner, name, prNumber(t, s.Run.Delivery.PRs[0]))
	if !pr.Draft || pr.State != "open" {
		t.Fatalf("pull request %s: draft %v, state %s", pr.HTMLURL, pr.Draft, pr.State)
	}
	gh.waitForChecks(t, owner, name, pr.Head.SHA, ciTimeout())
	e.checkLeftovers(t, "")
}

// hostPlatform is the release archive's os and arch for this machine.
func hostPlatform(t *testing.T) (string, string) {
	t.Helper()
	out, err := exec.Command("go", "env", "GOOS", "GOARCH").Output()
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(out))
	return f[0], f[1]
}
