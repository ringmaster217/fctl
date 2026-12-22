package workspace

import (
	"context"
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// DiffRequest asks for the patch series a workspace has on top of its bases.
type DiffRequest struct {
	RunID    string
	Volumes  Volumes
	Bases    []store.Base
	Image    string // "" means HelperImage
	Platform string
	// Max caps the output; 0 means no cap. The series is cut, not
	// summarized: the caller says where the rest is.
	Max int
}

// Diff runs a git helper container on the workspace and returns
// `git format-patch --stdout base..HEAD` of each repository that has
// commits on top of its base, each headed by the repository's name. It is
// "" when nothing changed.
func Diff(ctx context.Context, b sandbox.Backend, req DiffRequest) (string, error) {
	if len(req.Bases) == 0 {
		return "", nil
	}
	img := req.Image
	if img == "" {
		img = HelperImage
	}
	sb, err := b.Start(ctx, sandbox.Spec{RunID: req.RunID, Role: sandbox.RoleCommit, Image: img, Platform: req.Platform,
		Mounts: []sandbox.Mount{{Volume: req.Volumes.Workspace, Target: WorkspaceRoot}}})
	if err != nil {
		return "", fmt.Errorf("diff container: %w", err)
	}
	defer func() { _ = sb.Remove(context.WithoutCancel(ctx)) }()
	var s strings.Builder
	s.WriteString("set -eu\n")
	for _, base := range req.Bases {
		bs := shq(base.SHA)
		fmt.Fprintf(&s, `cd %s
if [ "$(git rev-parse HEAD)" != %s ]; then
  echo %s
  git -c core.hooksPath=/dev/null format-patch -q --stdout %s..HEAD
fi
`, shq(WorkspaceRoot+"/"+base.Dir), bs, shq("# "+base.Repo+" ("+base.Dir+")"), bs)
	}
	out := &head{n: req.Max}
	errTail := &tail{n: 20}
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", s.String()}, Streams: sandbox.Streams{Stdout: out, Stderr: errTail}})
	if err != nil {
		return "", fmt.Errorf("diff container: %w", err)
	}
	if code != 0 {
		return "", fmt.Errorf("listing the run's changes failed (exit %d):\n%s", code, errTail.String())
	}
	return out.b.String(), nil
}

// head keeps the first n bytes written (all of them when n is 0), plus one
// byte so the caller can tell the output was cut.
type head struct {
	n int
	b strings.Builder
}

func (h *head) Write(p []byte) (int, error) {
	if h.n == 0 {
		return h.b.Write(p)
	}
	if room := h.n + 1 - h.b.Len(); room > 0 {
		h.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}
