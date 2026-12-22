//go:build docker

package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

// serverImage is node:24-trixie, pinned by digest: it has git-http-backend
// and node, which is enough for a git smart-HTTP server.
const serverImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

// serverJS serves /srv/repos over git's smart HTTP protocol and refuses any
// request without the expected Authorization header (in $WANT). It counts
// authorized requests in /srv/authed.
const serverJS = `
const http = require('http'), fs = require('fs'), { spawn } = require('child_process');
let authed = 0;
http.createServer((req, res) => {
  if ((req.headers.authorization || '').toLowerCase() !== process.env.WANT.toLowerCase()) {
    res.writeHead(401, { 'WWW-Authenticate': 'Basic realm="t"' }); return res.end();
  }
  fs.writeFileSync('/srv/authed', String(++authed));
  const u = new URL(req.url, 'http://x');
  const env = { ...process.env, GIT_PROJECT_ROOT: '/srv/repos', GIT_HTTP_EXPORT_ALL: '1', PATH_INFO: u.pathname,
    QUERY_STRING: u.search.slice(1), REQUEST_METHOD: req.method, CONTENT_TYPE: req.headers['content-type'] || '',
    HTTP_CONTENT_ENCODING: req.headers['content-encoding'] || '', REMOTE_USER: 'x', REMOTE_ADDR: '127.0.0.1' };
  const p = spawn('/usr/lib/git-core/git-http-backend', [], { env });
  req.pipe(p.stdin);
  let buf = Buffer.alloc(0), started = false;
  p.stdout.on('data', d => {
    if (started) return res.write(d);
    buf = Buffer.concat([buf, d]);
    let i = buf.indexOf('\r\n\r\n'), sep = 4;
    if (i < 0) { i = buf.indexOf('\n\n'); sep = 2; }
    if (i < 0) return;
    started = true;
    let status = 200; const hdrs = {};
    for (const l of buf.slice(0, i).toString().split(/\r?\n/)) {
      const k = l.slice(0, l.indexOf(':')), v = l.slice(l.indexOf(':') + 1).trim();
      if (k.toLowerCase() === 'status') status = parseInt(v); else hdrs[k] = v;
    }
    res.writeHead(status, hdrs); res.write(buf.slice(i + sep));
  });
  p.stdout.on('end', () => res.end());
}).listen(8080, () => fs.writeFileSync('/srv/ready', '1'));
`

// gitServer starts a container serving remote over smart HTTP and returns its
// URL and a function that reports how many requests carried the token.
func gitServer(ctx context.Context, t *testing.T, b *docker.Backend, runID string, remote *gittest.Remote, token string) (string, func() string) {
	t.Helper()
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: serverImage}); err != nil {
		t.Fatal(err)
	}
	vol := sandbox.VolumeName(runID, "srv")
	if err := b.CreateVolume(ctx, sandbox.Volume{Name: vol, RunID: runID}); err != nil {
		t.Fatal(err)
	}
	sb, err := b.Start(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: serverImage,
		Mounts: []sandbox.Mount{{Volume: vol, Target: "/srv"}},
		Env:    map[string]string{"WANT": "basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))}})
	if err != nil {
		t.Fatal(err)
	}
	files := []sandbox.File{{Path: "server.js", Data: []byte(serverJS)}}
	err = filepath.WalkDir(remote.Bare, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(filepath.Dir(remote.Bare), p)
		files = append(files, sandbox.File{Path: "repos/" + filepath.ToSlash(rel), Data: data})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := sandbox.Tar(files)
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.CopyIn(ctx, "/srv", tr); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"node", "/srv/server.js"}}) }()
	read := func(name string) string {
		var out bytes.Buffer
		_, _ = sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"cat", "/srv/" + name}, Streams: sandbox.Streams{Stdout: &out}})
		return strings.TrimSpace(out.String())
	}
	for i := 0; read("ready") != "1"; i++ {
		if i > 100 {
			t.Fatal("git server did not start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	ip, err := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", sb.ID()).Output()
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + strings.TrimSpace(string(ip)) + ":8080/" + filepath.Base(remote.Bare), func() string { return read("authed") }
}

func TestDockerCloneLeavesNoCredential(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b, err := docker.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: HelperImage}); err != nil {
		t.Fatal(err)
	}
	const token = "ghp_CANARY_docker_clone_token_0123456789"
	remote := gittest.NewRemote(t, map[string]string{"README.md": "hi\n"})
	runID := "dock" + time.Now().Format("150405") + "abcdef"
	vols := VolumesFor(runID)
	if err := vols.Create(ctx, b, runID); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Sweep(context.Background(), runID) }()
	url, authed := gitServer(ctx, t, b, runID, remote, token)

	repo := Repo{Owner: "acme", Name: "widget", Dir: "widget", URL: url, WorkBranch: "fctl/x-test"}
	var log bytes.Buffer
	bases, err := Clone(ctx, b, CloneRequest{RunID: runID, Volumes: vols, Repos: []Repo{repo}, Token: token, Log: &log})
	if err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if authed() == "" {
		t.Fatal("the server never saw the token: the clone did not use http.extraHeader")
	}
	if bases[0].SHA != remote.SHA("main") {
		t.Errorf("base %+v", bases[0])
	}

	// Scan both volumes from a separate container, as the agent would see them.
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	var out bytes.Buffer
	code, err := b.RunOnce(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: HelperImage,
		Mounts: []sandbox.Mount{{Volume: vols.Workspace, Target: WorkspaceRoot}, {Volume: vols.State, Target: StateRoot}},
		Env:    map[string]string{"T": token, "B": b64},
		Cmd: []string{"sh", "-c", `
grep -rlsF -e "$T" -e "$B" /workspace /fctl/state && echo FOUND-TOKEN
git -C /workspace/widget config --list --show-origin | grep -iE 'extraheader|credential|insteadof' && echo FOUND-CONFIG
git -C /workspace/widget remote get-url origin
stat -c '%u:%g' /workspace /workspace/widget /workspace/widget/README.md
true`},
	}, sandbox.Streams{Stdout: &out, Stderr: &out})
	if err != nil || code != 0 {
		t.Fatalf("scan: %d %v\n%s", code, err, out.String())
	}
	s := out.String()
	if strings.Contains(s, "FOUND-") {
		t.Errorf("credential left in the volume:\n%s", s)
	}
	if !strings.Contains(s, url+"\n") {
		t.Errorf("origin not reset to the plain URL:\n%s", s)
	}
	if strings.Count(s, "1000:1000") != 3 {
		t.Errorf("files not owned by the sandbox user:\n%s", s)
	}

	// Commit and bundle in a real git helper container.
	if code, err := b.RunOnce(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: HelperImage,
		Mounts: []sandbox.Mount{{Volume: vols.Workspace, Target: WorkspaceRoot}},
		Cmd:    []string{"sh", "-c", "echo change > /workspace/widget/new.txt"}}, sandbox.Streams{}); err != nil || code != 0 {
		t.Fatalf("edit: %d %v", code, err)
	}
	changes, err := Commit(ctx, b, CommitRequest{RunID: runID, Volumes: vols, Bases: bases, Identity: Identity{Name: "Dev", Email: "dev@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !changes[0].Changed || changes[0].Commits != 1 || len(changes[0].Bundle) == 0 {
		t.Errorf("change %+v", changes[0])
	}
}
