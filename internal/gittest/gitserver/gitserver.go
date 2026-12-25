//go:build docker

// Package gitserver runs a git smart-HTTP server in a Docker container for
// integration tests that clone and push with a token.
package gitserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

// Image is node:24-trixie, pinned by digest: it has git-http-backend
// and node, which is enough for a git smart-HTTP server.
const Image = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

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

// Server is a git smart-HTTP server running in a container.
type Server struct {
	URL string // the remote's URL
	sb  sandbox.Sandbox
	ctx context.Context
}

// Authed returns how many requests carried the token, or "" for none.
func (s *Server) Authed() string { return s.read("authed") }

func (s *Server) read(name string) string {
	var out bytes.Buffer
	_, _ = s.sb.Exec(s.ctx, sandbox.ExecRequest{Cmd: []string{"cat", "/srv/" + name}, Streams: sandbox.Streams{Stdout: &out}})
	return strings.TrimSpace(out.String())
}

// SHA returns what ref points at in the served repository, or "".
func (s *Server) SHA(ref string) string {
	var out bytes.Buffer
	_, _ = s.sb.Exec(s.ctx, sandbox.ExecRequest{Cmd: []string{"git", "--git-dir", "/srv/repos/" + path.Base(s.URL), "rev-parse", "--verify", "-q", ref}, Streams: sandbox.Streams{Stdout: &out}})
	return strings.TrimSpace(out.String())
}

// Start runs a container (labelled with runID, so the run's sweep removes
// it) serving a copy of remote over smart HTTP. Every request must carry the
// token as fctl sends it; pushes are allowed.
func Start(ctx context.Context, t *testing.T, b *docker.Backend, runID string, remote *gittest.Remote, token string) *Server {
	t.Helper()
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: Image}); err != nil {
		t.Fatal(err)
	}
	vol := sandbox.VolumeName(runID, "srv")
	if err := b.CreateVolume(ctx, sandbox.Volume{Name: vol, RunID: runID}); err != nil {
		t.Fatal(err)
	}
	sb, err := b.Start(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: Image,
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
	s := &Server{sb: sb, ctx: ctx}
	for i := 0; s.read("ready") != "1"; i++ {
		if i > 100 {
			t.Fatal("git server did not start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	ip, err := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", sb.ID()).Output()
	if err != nil {
		t.Fatal(err)
	}
	s.URL = "http://" + strings.TrimSpace(string(ip)) + ":8080/" + filepath.Base(remote.Bare)
	return s
}
