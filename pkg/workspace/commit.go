package workspace

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// FinalRef is the ref that records a run's final commit in each repository.
func FinalRef(runID string) string { return "refs/fctl/runs/" + runID + "/final" }

// Change is what a run did to one repository.
type Change struct {
	Repo    string // owner/name
	Dir     string
	Base    string // base SHA
	Head    string // final SHA
	Branch  string // the branch HEAD was on at the end; "" when detached
	Changed bool   // Head != Base
	Commits int    // commits in base..head
	Bundle  []byte // git bundle of base..head, refs/fctl/runs/<id>/final; nil when unchanged
	Patch   []byte // git format-patch --stdout base..head; nil when unchanged
	// Diff is git diff from the attempt's starting commit (CommitRequest.From,
	// or the base) to head: what this attempt changed. Nil when it changed
	// nothing.
	Diff []byte
}

// CommitRequest describes the commit and bundle step.
type CommitRequest struct {
	RunID    string
	Volumes  Volumes
	Bases    []store.Base
	Identity Identity
	Image    string // "" means HelperImage
	Platform string
	Log      io.Writer
	// From is the commit each repository (by directory) started this
	// attempt at, for Change.Diff; a repository not listed started at its
	// base.
	From map[string]string
}

// Commit runs a git helper container on the workspace after the agent's
// container is gone. In each repository it commits anything left uncommitted
// on the current branch (with the run's identity and a "fctl-run: <id>"
// trailer, hooks disabled), records FinalRef, works out whether HEAD moved
// from the base, and writes a bundle and a patch series covering base..HEAD,
// which it copies out.
func Commit(ctx context.Context, b sandbox.Backend, req CommitRequest) ([]Change, error) {
	if len(req.Bases) == 0 {
		return nil, nil
	}
	img := req.Image
	if img == "" {
		img = HelperImage
	}
	sb, err := b.Start(ctx, sandbox.Spec{
		RunID:    req.RunID,
		Role:     sandbox.RoleCommit,
		Image:    img,
		Platform: req.Platform,
		Mounts: []sandbox.Mount{
			{Volume: req.Volumes.Workspace, Target: WorkspaceRoot},
			{Volume: req.Volumes.State, Target: StateRoot},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("commit container: %w", err)
	}
	defer func() { _ = sb.Remove(context.WithoutCancel(ctx)) }()

	var out bytes.Buffer
	errTail := &tail{n: 20}
	logw := io.Writer(errTail)
	if req.Log != nil {
		logw = io.MultiWriter(req.Log, errTail)
	}
	code, err := sb.Exec(ctx, sandbox.ExecRequest{
		Cmd:     []string{"sh", "-c", commitScript(req)},
		Streams: sandbox.Streams{Stdout: &out, Stderr: logw},
	})
	if err != nil {
		return nil, fmt.Errorf("commit container: %w", err)
	}
	if code != 0 {
		return nil, fmt.Errorf("committing the agent's work failed (exit %d):\n%s", code, errTail.String())
	}
	changes, err := parseChanges(out.String(), req.Bases)
	if err != nil {
		return nil, err
	}
	if !AnyChanged(changes) {
		return changes, nil
	}
	files, err := copyOutAll(ctx, sb, bundleDir)
	if err != nil {
		return nil, err
	}
	patches, err := copyOutAll(ctx, sb, patchDir)
	if err != nil {
		return nil, err
	}
	diffs, err := copyOutAll(ctx, sb, diffDir)
	if err != nil {
		return nil, err
	}
	for i := range changes {
		c := &changes[i]
		if !c.Changed {
			continue
		}
		c.Bundle = files[c.Dir+".bundle"]
		c.Patch = patches[c.Dir+".patch"]
		c.Diff = diffs[c.Dir+".diff"]
		if c.Bundle == nil {
			return nil, fmt.Errorf("commit container wrote no bundle for %s", c.Repo)
		}
	}
	return changes, nil
}

// copyOutAll returns every regular file under dir, keyed by base name.
func copyOutAll(ctx context.Context, sb sandbox.Sandbox, dir string) (map[string][]byte, error) {
	rc, err := sb.CopyOut(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	out := map[string][]byte{}
	tr := tar.NewReader(rc)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		out[path.Base(h.Name)] = b
	}
}

func commitScript(req CommitRequest) string {
	var b strings.Builder
	ref := FinalRef(req.RunID)
	fmt.Fprintf(&b, `set -eu
mkdir -p %s %s %s
rm -f %s/* %s/* %s/*
gc() { git -c core.hooksPath=/dev/null -c user.name=%s -c user.email=%s -c commit.gpgsign=false "$@"; }
`, bundleDir, patchDir, diffDir, bundleDir, patchDir, diffDir, shq(req.Identity.Name), shq(req.Identity.Email))
	for _, base := range req.Bases {
		d := shq(WorkspaceRoot + "/" + base.Dir)
		bs := shq(base.SHA)
		from := base.SHA
		if f := req.From[base.Dir]; f != "" {
			from = f
		}
		fs := shq(from)
		fmt.Fprintf(&b, `cd %s
gc add -A
if ! gc diff --cached --quiet; then
  gc commit -q -m %s -m %s
fi
gc update-ref %s HEAD
head=$(gc rev-parse HEAD)
branch=$(gc symbolic-ref --short -q HEAD || echo -)
if [ "$head" != %s ]; then
  n=$(gc rev-list --count %s..HEAD)
  gc bundle create -q %s %s ^%s
  gc format-patch -q --stdout %s..HEAD > %s
  if [ "$head" != %s ]; then gc diff --no-ext-diff --no-textconv %s HEAD > %s || true; fi
  echo "FCTL-CHANGE %s changed $head $n $branch"
else
  echo "FCTL-CHANGE %s unchanged $head 0 $branch"
fi
`, d,
			shq("fctl: uncommitted changes from run "+req.RunID), shq("fctl-run: "+req.RunID),
			shq(ref), bs, bs,
			shq(bundleDir+"/"+base.Dir+".bundle"), shq(ref), bs,
			bs, shq(patchDir+"/"+base.Dir+".patch"),
			fs, fs, shq(diffDir+"/"+base.Dir+".diff"),
			base.Dir, base.Dir)
	}
	return b.String()
}

func parseChanges(out string, bases []store.Base) ([]Change, error) {
	byDir := map[string]store.Base{}
	for _, bs := range bases {
		byDir[bs.Dir] = bs
	}
	var changes []Change
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 6 || f[0] != "FCTL-CHANGE" {
			continue
		}
		bs, ok := byDir[f[1]]
		if !ok {
			continue
		}
		n, _ := strconv.Atoi(f[4])
		branch := f[5]
		if branch == "-" {
			branch = ""
		}
		changes = append(changes, Change{Repo: bs.Repo, Dir: bs.Dir, Base: bs.SHA, Head: f[3], Branch: branch, Changed: f[2] == "changed", Commits: n})
	}
	if len(changes) != len(bases) {
		return nil, fmt.Errorf("commit container reported %d of %d repositories:\n%s", len(changes), len(bases), out)
	}
	return changes, nil
}

// AnyChanged reports whether any repository changed.
func AnyChanged(cs []Change) bool {
	for _, c := range cs {
		if c.Changed {
			return true
		}
	}
	return false
}
