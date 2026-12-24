// Package fake is a sandbox backend for tests. It runs commands as host
// processes and stands in temporary directories for volumes, so engine and
// workspace tests can exercise git, setup and delivery without Docker.
//
// It provides no isolation, and no egress proxy: a container with
// Spec.Egress gets the proxy variables (pointing nowhere) and the decisions
// a test scripts with EgressDecisions.
//
// Otherwise it provides no isolation. Container paths under a mount target are
// rewritten to the volume's host directory wherever they appear in a
// command's arguments, environment values and working directory (so
// "sh -c 'cd /workspace/repo && git status'" works); images, platforms,
// limits, users and read-only flags are recorded but not enforced.
package fake

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// Call records one backend or sandbox operation.
type Call struct {
	Op   string // EnsureImage, CreateVolume, RemoveVolume, RunOnce, Start, Exec, CopyIn, CopyOut, Remove, Sweep, SweepKeep
	Spec sandbox.Spec
	Cmd  []string
	Env  map[string]string // Exec only
	Path string            // CopyIn and CopyOut: the container path; volume ops: the volume name
}

// Backend implements sandbox.Backend with host processes.
type Backend struct {
	root string

	// EgressDecisions, when set, is called after every RunOnce, Exec and
	// Start of a container with Spec.Egress, with the command run (nil for
	// Start); the decisions it returns are tagged with the container's
	// Egress.Tag and role and reported by Decisions. Tests use it to script
	// what the proxy saw.
	EgressDecisions func(spec sandbox.Spec, cmd []string) []sandbox.Decision
	// EgressError, when set, is returned for every container with
	// Spec.Egress before it runs: a proxy that cannot start.
	EgressError error

	// BeforeRun, when set, is called before every RunOnce and Exec with the
	// container command (before path rewriting). Returning handled=true
	// skips the process and uses code and err as its result; tests use it
	// to simulate failures.
	BeforeRun func(spec sandbox.Spec, cmd []string, s sandbox.Streams) (handled bool, code int, err error)

	// Now dates the resources Resources lists; nil means time.Now.
	Now func() time.Time

	mu      sync.Mutex
	created map[string]time.Time // volume name -> when it was created
	volumes map[string]string    // name -> run ID
	keep    map[string]bool      // volumes created with Keep
	images  map[string]bool
	calls   []Call
	live    map[string]*box
	nextID  int
	pending map[string][]sandbox.Decision
}

// New returns a backend that keeps its volumes under root.
func New(root string) *Backend {
	return &Backend{root: root, volumes: map[string]string{}, keep: map[string]bool{}, created: map[string]time.Time{}, images: map[string]bool{}, live: map[string]*box{}, pending: map[string][]sandbox.Decision{}}
}

var _ sandbox.Backend = (*Backend)(nil)

// VolumePath returns the host directory standing in for a volume.
func (b *Backend) VolumePath(name string) string { return filepath.Join(b.root, "volumes", name) }

// Calls returns every operation so far.
func (b *Backend) Calls() []Call {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

// Volumes returns the names of existing volumes, sorted.
func (b *Backend) Volumes() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for n := range b.volumes {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// Live returns the number of started sandboxes not yet removed.
func (b *Backend) Live() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.live)
}

func (b *Backend) record(c Call) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, c)
}

// EnsureImage implements sandbox.Backend.
func (b *Backend) EnsureImage(_ context.Context, img sandbox.Image) error {
	b.record(Call{Op: "EnsureImage", Spec: sandbox.Spec{Image: img.Ref, Platform: img.Platform}})
	b.mu.Lock()
	defer b.mu.Unlock()
	b.images[img.Ref] = true
	return nil
}

// CreateVolume implements sandbox.Backend.
func (b *Backend) CreateVolume(_ context.Context, v sandbox.Volume) error {
	b.record(Call{Op: "CreateVolume", Path: v.Name, Spec: sandbox.Spec{RunID: v.RunID}})
	if err := os.MkdirAll(b.VolumePath(v.Name), 0o755); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.volumes[v.Name]; !ok {
		b.volumes[v.Name] = v.RunID
		b.created[v.Name] = b.now()
		if v.Keep {
			b.keep[v.Name] = true
		}
	}
	return nil
}

// RemoveVolume implements sandbox.Backend.
func (b *Backend) RemoveVolume(_ context.Context, name string) error {
	b.record(Call{Op: "RemoveVolume", Path: name})
	b.mu.Lock()
	delete(b.volumes, name)
	delete(b.keep, name)
	b.mu.Unlock()
	return os.RemoveAll(b.VolumePath(name))
}

// VolumeExists implements sandbox.Backend.
func (b *Backend) VolumeExists(_ context.Context, name string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.volumes[name]
	return ok, nil
}

// mapping rewrites container paths to host paths for one container.
type mapping struct {
	pairs []pair // longest target first
}

type pair struct{ target, host string }

func (b *Backend) mapping(spec sandbox.Spec) (mapping, error) {
	var m mapping
	for _, mt := range spec.Mounts {
		b.mu.Lock()
		_, ok := b.volumes[mt.Volume]
		b.mu.Unlock()
		if !ok {
			return m, fmt.Errorf("fake: volume %q does not exist", mt.Volume)
		}
		m.pairs = append(m.pairs, pair{target: filepath.Clean(mt.Target), host: b.VolumePath(mt.Volume)})
	}
	slices.SortFunc(m.pairs, func(a, b pair) int { return len(b.target) - len(a.target) })
	return m, nil
}

// str rewrites every occurrence of a mount target that ends at a path
// boundary.
func (m mapping) str(s string) string {
	for _, p := range m.pairs {
		var out strings.Builder
		rest := s
		for {
			i := strings.Index(rest, p.target)
			if i < 0 {
				out.WriteString(rest)
				break
			}
			end := i + len(p.target)
			boundaryBefore := i == 0 || !isPathChar(rest[i-1])
			boundaryAfter := end == len(rest) || !isPathChar(rest[end]) || rest[end] == '/'
			out.WriteString(rest[:i])
			if boundaryBefore && boundaryAfter {
				out.WriteString(p.host)
			} else {
				out.WriteString(p.target)
			}
			rest = rest[end:]
		}
		s = out.String()
	}
	return s
}

func isPathChar(c byte) bool {
	return c == '/' || c == '.' || c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func (m mapping) path(p string) string { return m.str(filepath.Clean(p)) }

func (b *Backend) env(m mapping, specEnv, extra map[string]string, egress bool) []string {
	env := map[string]string{
		"PATH":                os.Getenv("PATH"),
		"HOME":                sandbox.Home,
		"GIT_CONFIG_NOSYSTEM": "1",
		"LANG":                "C",
	}
	maps.Copy(env, specEnv)
	maps.Copy(env, extra)
	if egress {
		maps.Copy(env, sandbox.ProxyEnv("fake"))
	}
	for k, v := range env {
		env[k] = m.str(v)
	}
	if env["HOME"] == sandbox.Home { // no home volume: keep the host's config out anyway
		env["HOME"] = filepath.Join(b.root, "home")
		_ = os.MkdirAll(env["HOME"], 0o755)
	}
	return sandbox.EnvList(env)
}

func (b *Backend) run(ctx context.Context, spec sandbox.Spec, m mapping, cmd []string, extraEnv map[string]string, workDir string, s sandbox.Streams) (int, error) {
	if b.BeforeRun != nil {
		if handled, code, err := b.BeforeRun(spec, cmd, s); handled {
			return code, err
		}
	}
	if len(cmd) == 0 {
		return 0, errors.New("fake: empty command")
	}
	args := make([]string, len(cmd))
	for i, a := range cmd {
		args[i] = m.str(a)
	}
	c := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // test backend: runs what the test asked for
	c.Env = b.env(m, spec.Env, extraEnv, spec.Egress != nil)
	if workDir == "" {
		workDir = spec.WorkDir
	}
	if workDir != "" {
		c.Dir = m.path(workDir)
		if err := os.MkdirAll(c.Dir, 0o755); err != nil {
			return 0, err
		}
	} else {
		c.Dir = b.root
	}
	c.Stdin = s.Stdin
	c.Stdout = orDiscard(s.Stdout)
	c.Stderr = orDiscard(s.Stderr)
	c.WaitDelay = 2 * time.Second
	err := c.Run()
	if ctx.Err() != nil {
		return -1, ctx.Err()
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &ee):
		return ee.ExitCode(), nil
	case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
		_, _ = fmt.Fprintf(orDiscard(s.Stderr), "exec: %q: executable file not found\n", cmd[0])
		return 127, nil
	}
	return -1, err
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// egressRan records the scripted decisions of a container under a policy.
func (b *Backend) egressRan(spec sandbox.Spec, cmd []string) {
	if spec.Egress == nil || b.EgressDecisions == nil {
		return
	}
	ds := b.EgressDecisions(spec, cmd)
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range ds {
		d.Tag, d.Role = spec.Egress.Tag, spec.Role
		if d.PolicyHash == "" {
			d.PolicyHash = spec.Egress.Policy.Hash()
		}
		b.pending[spec.RunID] = append(b.pending[spec.RunID], d)
	}
}

// Decisions implements sandbox.Backend.
func (b *Backend) Decisions(_ context.Context, runID string) ([]sandbox.Decision, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.pending[runID]
	delete(b.pending, runID)
	return out, nil
}

// RunOnce implements sandbox.Backend.
func (b *Backend) RunOnce(ctx context.Context, spec sandbox.Spec, s sandbox.Streams) (int, error) {
	b.record(Call{Op: "RunOnce", Spec: spec, Cmd: spec.Cmd})
	if spec.Egress != nil && b.EgressError != nil {
		return -1, b.EgressError
	}
	m, err := b.mapping(spec)
	if err != nil {
		return -1, err
	}
	code, err := b.run(ctx, spec, m, spec.Cmd, nil, "", s)
	b.egressRan(spec, spec.Cmd)
	return code, err
}

// Start implements sandbox.Backend.
func (b *Backend) Start(_ context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	b.record(Call{Op: "Start", Spec: spec})
	if spec.Egress != nil && b.EgressError != nil {
		return nil, b.EgressError
	}
	m, err := b.mapping(spec)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.nextID++
	sb := &box{b: b, id: fmt.Sprintf("fake-%d", b.nextID), spec: spec, m: m}
	b.live[sb.id] = sb
	b.mu.Unlock()
	return sb, nil
}

// Sweep implements sandbox.Backend.
func (b *Backend) Sweep(ctx context.Context, runID string, opts ...sandbox.SweepOptions) error {
	keep := len(opts) > 0 && opts[0].KeepMarked
	keepAll := len(opts) > 0 && opts[0].KeepVolumes
	op := "Sweep"
	switch {
	case keepAll:
		op = "SweepKeepVolumes"
	case keep:
		op = "SweepKeep"
	}
	b.record(Call{Op: op, Spec: sandbox.Spec{RunID: runID}})
	b.mu.Lock()
	var vols []string
	for n, r := range b.volumes {
		if keepAll || keep && b.keep[n] {
			continue
		}
		if r == runID && runID != "" {
			vols = append(vols, n)
		}
	}
	for id, sb := range b.live {
		if sb.spec.RunID == runID {
			delete(b.live, id)
		}
	}
	b.mu.Unlock()
	for _, v := range vols {
		if err := b.RemoveVolume(ctx, v); err != nil {
			return err
		}
	}
	return nil
}

type box struct {
	b    *Backend
	id   string
	spec sandbox.Spec
	m    mapping
}

func (x *box) ID() string { return x.id }

func (x *box) removed() bool {
	x.b.mu.Lock()
	defer x.b.mu.Unlock()
	_, ok := x.b.live[x.id]
	return !ok
}

func (x *box) Exec(ctx context.Context, req sandbox.ExecRequest) (int, error) {
	x.b.record(Call{Op: "Exec", Spec: x.spec, Cmd: req.Cmd, Env: req.Env})
	if x.removed() {
		return -1, fmt.Errorf("fake: sandbox %s was removed", x.id)
	}
	code, err := x.b.run(ctx, x.spec, x.m, req.Cmd, req.Env, req.WorkDir, req.Streams)
	x.b.egressRan(x.spec, req.Cmd)
	return code, err
}

func (x *box) CopyIn(_ context.Context, dir string, r io.Reader) error {
	x.b.record(Call{Op: "CopyIn", Spec: x.spec, Path: dir})
	if x.removed() {
		return fmt.Errorf("fake: sandbox %s was removed", x.id)
	}
	root := x.m.path(dir)
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return fmt.Errorf("fake: copy destination %s is not a directory", dir)
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		dst := filepath.Join(root, filepath.FromSlash(h.Name))
		if rel, err := filepath.Rel(root, dst); err != nil || strings.HasPrefix(rel, "..") {
			return fmt.Errorf("fake: tar entry %q escapes %s", h.Name, dir)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, fs.FileMode(h.Mode).Perm()|0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, fs.FileMode(h.Mode).Perm())
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr) //nolint:gosec // test backend
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
	}
}

func (x *box) CopyOut(_ context.Context, p string) (io.ReadCloser, error) {
	x.b.record(Call{Op: "CopyOut", Spec: x.spec, Path: p})
	if x.removed() {
		return nil, fmt.Errorf("fake: sandbox %s was removed", x.id)
	}
	src := x.m.path(p)
	if _, err := os.Stat(src); err != nil {
		return nil, fmt.Errorf("fake: copy %s: %w", p, err)
	}
	pr, pw := io.Pipe()
	go func() {
		tw := tar.NewWriter(pw)
		base := filepath.Dir(src)
		err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if !fi.Mode().IsRegular() && !fi.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(base, path)
			h, err := tar.FileInfoHeader(fi, "")
			if err != nil {
				return err
			}
			h.Name = filepath.ToSlash(rel)
			if fi.IsDir() {
				h.Name += "/"
			}
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			if fi.Mode().IsRegular() {
				f, err := os.Open(path)
				if err != nil {
					return err
				}
				_, err = io.Copy(tw, f)
				_ = f.Close()
				return err
			}
			return nil
		})
		if err == nil {
			err = tw.Close()
		}
		_ = pw.CloseWithError(err)
	}()
	return pr, nil
}

func (x *box) Remove(context.Context) error {
	x.b.record(Call{Op: "Remove", Spec: x.spec})
	x.b.mu.Lock()
	defer x.b.mu.Unlock()
	delete(x.b.live, x.id)
	return nil
}

var _ sandbox.Lister = (*Backend)(nil)

func (b *Backend) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Resources implements sandbox.Lister: the live containers and the volumes
// that belong to a run. The fake creates no networks.
func (b *Backend) Resources(context.Context) ([]sandbox.Resource, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []sandbox.Resource
	for id, sb := range b.live {
		if sb.spec.RunID != "" {
			out = append(out, sandbox.Resource{Kind: sandbox.KindContainer, Name: id, RunID: sb.spec.RunID, Running: true})
		}
	}
	for n, r := range b.volumes {
		if r != "" {
			out = append(out, sandbox.Resource{Kind: sandbox.KindVolume, Name: n, RunID: r, Created: b.created[n], Keep: b.keep[n]})
		}
	}
	slices.SortFunc(out, func(a, c sandbox.Resource) int { return strings.Compare(a.Kind+a.Name, c.Kind+c.Name) })
	return out, nil
}
