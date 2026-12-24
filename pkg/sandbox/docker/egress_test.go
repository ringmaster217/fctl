//go:build docker

package docker

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"

	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
)

var (
	egressOnce sync.Once
	egressID   string
	egressErr2 error
)

// egressTestImage is FCTL_EGRESS_IMAGE when set, else the image built from
// images/egress (once per test binary).
func egressTestImage(t *testing.T) string {
	t.Helper()
	if v := os.Getenv(egressimg.EnvImage); v != "" {
		return v
	}
	egressOnce.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		root := filepath.Join(filepath.Dir(file), "..", "..", "..")
		out, err := exec.Command("docker", "build", "-q", "-f", filepath.Join(root, "images", "egress", "Dockerfile"), root).CombinedOutput()
		if err != nil {
			egressErr2 = errors.New(string(out))
			return
		}
		lines := strings.Fields(string(out))
		egressID = lines[len(lines)-1]
	})
	if egressErr2 != nil {
		t.Fatalf("building the egress image: %v", egressErr2)
	}
	return egressID
}

func egressBackend(t *testing.T) *Backend {
	b := backend(t)
	b.egressImage = func() (string, error) { return egressTestImage(t), nil }
	return b
}

func newRun(t *testing.T, b *Backend) string {
	t.Helper()
	id := "egresstest" + time.Now().Format("150405.000000")
	id = strings.ReplaceAll(id, ".", "")
	t.Cleanup(func() { _ = b.Sweep(context.Background(), id) })
	return id
}

// upstream starts a BusyBox httpd on the default bridge and returns its
// address.
func upstream(t *testing.T, b *Backend, runID string) string {
	t.Helper()
	ctx := context.Background()
	sb, err := b.Start(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: testImage})
	if err != nil {
		t.Fatal(err)
	}
	if out, code := execOut(t, sb, "mkdir -p /tmp/www && echo upstream-ok > /tmp/www/index.html && httpd -p 8080 -h /tmp/www && echo started"); code != 0 {
		t.Fatalf("httpd: %s", out)
	}
	res, err := b.cli.ContainerInspect(ctx, sb.ID(), client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ep := res.Container.NetworkSettings.Networks["bridge"]
	if ep == nil || !ep.IPAddress.IsValid() {
		t.Fatal("upstream has no bridge address")
	}
	return ep.IPAddress.String()
}

func policy(t *testing.T, allowed ...string) *sandbox.Egress {
	t.Helper()
	p, err := netpol.New([]string{"api.anthropic.com"}, allowed, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &sandbox.Egress{Policy: p, Tag: "t"}
}

func runIn(t *testing.T, b *Backend, runID string, e *sandbox.Egress, script string) (string, int, error) {
	t.Helper()
	var out bytes.Buffer
	code, err := b.RunOnce(context.Background(), sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: testImage, Egress: e,
		Cmd: []string{"sh", "-c", script}}, sandbox.Streams{Stdout: &out, Stderr: &out})
	return out.String(), code, err
}

func TestEgressPolicy(t *testing.T) {
	b := egressBackend(t)
	runID := newRun(t, b)
	ip := upstream(t, b, runID)
	e := policy(t, ip, "169.254.169.254")

	// An allowed host is reachable through the proxy.
	out, code, err := runIn(t, b, runID, e, "wget -q -T 10 -O - http://"+ip+":8080/")
	if err != nil || code != 0 || !strings.Contains(out, "upstream-ok") {
		t.Fatalf("allowed request: %d %v %q", code, err, out)
	}
	// A host not on the list is refused by the proxy.
	out, code, _ = runIn(t, b, runID, e, "wget -q -T 10 -O - http://example.com/")
	if code == 0 || !strings.Contains(out, "403") {
		t.Errorf("denied request: %d %q", code, out)
	}
	// Bypassing the proxy fails: the internal network has no route out, even
	// to the allowed upstream.
	out, code, _ = runIn(t, b, runID, e, "unset http_proxy HTTP_PROXY; wget -q -T 5 -O - http://"+ip+":8080/")
	if code == 0 || strings.Contains(out, "upstream-ok") {
		t.Errorf("direct connection bypassed the proxy: %d %q", code, out)
	}
	out, code, _ = runIn(t, b, runID, e, "nc -w 5 "+ip+" 8080 </dev/null && echo connected")
	if strings.Contains(out, "connected") {
		t.Errorf("raw TCP bypassed the proxy: %d %q", code, out)
	}
	// External names do not resolve inside the internal network (Docker's
	// embedded DNS answers SERVFAIL there); the proxy's alias resolves, as the
	// allowed request above shows.
	out, code, _ = runIn(t, b, runID, e, "nslookup example.com")
	if code == 0 || !strings.Contains(out, "can't find example.com") {
		t.Errorf("external DNS resolved: %d %q", code, out)
	}
	// Cloud metadata is refused even when listed.
	out, code, _ = runIn(t, b, runID, e, "wget -q -T 10 -O - http://169.254.169.254/latest/meta-data/")
	if code == 0 || !strings.Contains(out, "403") {
		t.Errorf("metadata request: %d %q", code, out)
	}

	ds, err := b.Decisions(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, d := range ds {
		if d.Tag != "t" || d.Role != sandbox.RoleUtility {
			t.Errorf("decision %+v is not attributed to its container", d)
		}
		rules = append(rules, d.Host+":"+d.Rule)
	}
	want := []string{ip + ":" + netpol.RuleAllowed, "example.com:" + netpol.RuleNotListed, "169.254.169.254:" + netpol.RulePrivate}
	if strings.Join(rules, " ") != strings.Join(want, " ") {
		t.Errorf("decisions %v; want %v", rules, want)
	}

	// Two policies get two proxies on two networks; Sweep removes all of it.
	if _, _, err := runIn(t, b, runID, policy(t), "true"); err != nil {
		t.Fatal(err)
	}
	if err := b.Sweep(context.Background(), runID); err != nil {
		t.Fatal(err)
	}
	assertNothingLeft(t, b, runID)
}

func assertNothingLeft(t *testing.T, b *Backend, runID string) {
	t.Helper()
	ctx := context.Background()
	f := make(client.Filters).Add("label", sandbox.LabelRun+"="+runID)
	cs, _ := b.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f})
	vs, _ := b.cli.VolumeList(ctx, client.VolumeListOptions{Filters: f})
	ns, _ := b.cli.NetworkList(ctx, client.NetworkListOptions{Filters: f})
	if len(cs.Items)+len(vs.Items)+len(ns.Items) != 0 {
		t.Errorf("left after Sweep: %d containers, %d volumes, %d networks", len(cs.Items), len(vs.Items), len(ns.Items))
	}
}

func TestEgressProxyDeathFailsClients(t *testing.T) {
	b := egressBackend(t)
	runID := newRun(t, b)
	e := policy(t)
	sb, err := b.Start(context.Background(), sandbox.Spec{RunID: runID, Role: sandbox.RoleAgent, Image: testImage, Egress: e})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sb.Remove(context.Background()) }()
	if _, code := execOut(t, sb, "true"); code != 0 {
		t.Fatal("exec before the proxy died failed")
	}
	px := sb.(*box).c.proxy
	if _, err := b.cli.ContainerKill(context.Background(), px.id, client.ContainerKillOptions{Signal: "KILL"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := sb.Exec(context.Background(), sandbox.ExecRequest{Cmd: []string{"true"}}); !errors.Is(err, sandbox.ErrEgress) {
		t.Errorf("Exec after the proxy died: %v; want ErrEgress", err)
	}
	if _, _, err := runIn(t, b, runID, e, "true"); !errors.Is(err, sandbox.ErrEgress) {
		t.Errorf("RunOnce under a dead proxy: %v; want ErrEgress", err)
	}
}

func TestEgressImageMissing(t *testing.T) {
	b := backend(t)
	b.egressImage = func() (string, error) { return "sha256:" + strings.Repeat("0", 64), nil }
	runID := newRun(t, b)
	if _, _, err := runIn(t, b, runID, policy(t), "true"); !errors.Is(err, sandbox.ErrEgress) || !strings.Contains(err.Error(), "make egress-image") {
		t.Errorf("missing image: %v", err)
	}
	if out, code, err := runIn(t, b, runID, nil, "echo full"); err != nil || code != 0 || !strings.Contains(out, "full") {
		t.Errorf("a container without a policy is unaffected: %d %v %q", code, err, out)
	}
}
