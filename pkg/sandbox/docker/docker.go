// Package docker is the local Docker sandbox backend. It is the only package
// that imports github.com/moby/moby/client, which is pre-1.0, so API changes
// touch nothing else.
//
// Every container it creates runs as sandbox.User, drops all capabilities,
// sets no-new-privileges, has CPU, memory and process limits, mounts named
// volumes only (never a bind mount or the Docker socket), sits on the default
// bridge network (or, under a network policy, only on the policy's internal
// network, whose sole way out is the egress proxy; see egress.go), and
// carries the fctl.run and fctl.role labels.
package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/authconfig"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
)

// keepalive keeps a started container up until it is removed. Docker's init
// (tini) is PID 1 and reaps exec'd processes.
var keepalive = []string{"sh", "-c", "trap 'exit 0' TERM INT; while :; do sleep 3600 & wait $!; done"}

// Backend implements sandbox.Backend on a Docker Engine.
type Backend struct {
	cli *client.Client
	ep  Endpoint
	eg  egressState
	// egressImage returns the egress proxy image (pkg/sandbox/egress).
	egressImage func() (string, error)
}

var _ sandbox.Backend = (*Backend)(nil)

// New connects to the Docker Engine the docker CLI would use
// (ResolveEndpoint): DOCKER_HOST, else the current docker context, else the
// local socket. The API version is negotiated with the daemon.
func New() (*Backend, error) {
	ep, err := ResolveEndpoint(os.Getenv)
	if err != nil {
		return nil, fault.New(fault.DockerUnreachable, contextHint, fmt.Errorf("connecting to Docker: %w", err))
	}
	cli, err := client.New(ep.options()...)
	if err != nil {
		return nil, fmt.Errorf("connecting to Docker at %s (%s): %w", ep.Host, ep.Source, err)
	}
	return &Backend{cli: cli, ep: ep, egressImage: egressimg.Image}, nil
}

// Endpoint is the daemon the backend connects to.
func (b *Backend) Endpoint() Endpoint { return b.ep }

// Close releases the client.
func (b *Backend) Close() error { return b.cli.Close() }

// Ping checks that the daemon answers.
func (b *Backend) Ping(ctx context.Context) error {
	if _, err := b.cli.Ping(ctx, client.PingOptions{}); err != nil {
		if c := Classify(err); isFault(c) {
			return c
		}
		return fault.New(fault.DockerUnreachable, unreachableHint, fmt.Errorf("the Docker daemon at %s (%s) is not reachable: %w", b.ep.Host, b.ep.Source, err))
	}
	return nil
}

func platform(p string) (*ocispec.Platform, error) {
	if p == "" {
		return nil, nil
	}
	osName, arch, ok := strings.Cut(p, "/")
	if !ok || osName == "" || arch == "" {
		return nil, fmt.Errorf("docker: bad platform %q", p)
	}
	return &ocispec.Platform{OS: osName, Architecture: arch}, nil
}

// EnsureImage implements sandbox.Backend.
func (b *Backend) EnsureImage(ctx context.Context, img sandbox.Image) error {
	return ClassifyPull(b.ensureImage(ctx, img), img.Ref, img.Platform)
}

func (b *Backend) ensureImage(ctx context.Context, img sandbox.Image) error {
	plat, err := platform(img.Platform)
	if err != nil {
		return err
	}
	if res, err := b.cli.ImageInspect(ctx, img.Ref); err == nil {
		if plat == nil || (res.Os == plat.OS && res.Architecture == plat.Architecture) {
			return nil
		}
	} else if !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("inspecting image %s: %w", img.Ref, err)
	}
	opts := client.ImagePullOptions{}
	if plat != nil {
		opts.Platforms = []ocispec.Platform{*plat}
	}
	if img.Auth != nil {
		enc, err := authconfig.Encode(registry.AuthConfig{Username: img.Auth.Username, Password: img.Auth.Password})
		if err != nil {
			return err
		}
		opts.RegistryAuth = enc
	}
	resp, err := b.cli.ImagePull(ctx, img.Ref, opts)
	if err != nil {
		return fmt.Errorf("pulling image %s: %w", img.Ref, err)
	}
	defer func() { _ = resp.Close() }()
	for msg, err := range resp.JSONMessages(ctx) {
		if err != nil {
			return fmt.Errorf("pulling image %s: %w", img.Ref, err)
		}
		if msg.Error != nil {
			return fmt.Errorf("pulling image %s: %s", img.Ref, msg.Error.Message)
		}
	}
	return nil
}

func labels(runID, role string) map[string]string {
	l := map[string]string{}
	if runID != "" {
		l[sandbox.LabelRun] = runID
	}
	if role != "" {
		l[sandbox.LabelRole] = role
	}
	return l
}

// CreateVolume implements sandbox.Backend. Ownership of the volume's root is
// set when a container first mounts it (see chownMounts).
func (b *Backend) CreateVolume(ctx context.Context, v sandbox.Volume) error {
	return Classify(b.createVolume(ctx, v))
}

func (b *Backend) createVolume(ctx context.Context, v sandbox.Volume) error {
	l := labels(v.RunID, "")
	if v.Keep {
		l[sandbox.LabelKeep] = "true"
	}
	_, err := b.cli.VolumeCreate(ctx, client.VolumeCreateOptions{Name: v.Name, Labels: l})
	if err != nil {
		return fmt.Errorf("creating volume %s: %w", v.Name, err)
	}
	return nil
}

// RemoveVolume implements sandbox.Backend.
func (b *Backend) RemoveVolume(ctx context.Context, name string) error {
	_, err := b.cli.VolumeRemove(ctx, name, client.VolumeRemoveOptions{Force: true})
	if err != nil && !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("removing volume %s: %w", name, err)
	}
	return nil
}

// VolumeExists implements sandbox.Backend.
func (b *Backend) VolumeExists(ctx context.Context, name string) (bool, error) {
	_, err := b.cli.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	switch {
	case err == nil:
		return true, nil
	case cerrdefs.IsNotFound(err):
		return false, nil
	}
	return false, fmt.Errorf("inspecting volume %s: %w", name, err)
}

// created is a created container and, under a policy, its proxy.
type created struct {
	id       string
	proxy    *proxy // nil without Spec.Egress
	clientID string
}

func (b *Backend) create(ctx context.Context, spec sandbox.Spec, cmd []string, stdin bool) (created, error) {
	if spec.Image == "" {
		return created{}, errors.New("docker: spec has no image")
	}
	plat, err := platform(spec.Platform)
	if err != nil {
		return created{}, err
	}
	var c created
	netMode := container.NetworkMode("bridge")
	if spec.Egress != nil {
		if c.proxy, err = b.ensureProxy(ctx, spec.RunID, spec.Egress.Policy); err != nil {
			return created{}, err
		}
		netMode = container.NetworkMode(c.proxy.network)
		c.clientID = newClientID()
	}
	lim := spec.Limits
	if lim == (sandbox.Limits{}) {
		lim = sandbox.DefaultLimits()
	}
	pids := lim.PIDs
	yes := true
	env := map[string]string{"HOME": sandbox.Home}
	maps.Copy(env, spec.Env)
	if c.proxy != nil {
		maps.Copy(env, sandbox.ProxyEnv(c.clientID)) // after spec.Env: nothing overrides the proxy
	}
	var mounts []mount.Mount
	for _, m := range spec.Mounts {
		mounts = append(mounts, mount.Mount{Type: mount.TypeVolume, Source: m.Volume, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	res, err := b.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:        spec.Image,
			User:         sandbox.User,
			Env:          sandbox.EnvList(env),
			WorkingDir:   spec.WorkDir,
			Entrypoint:   cmd[:1],
			Cmd:          cmd[1:],
			Labels:       labels(spec.RunID, spec.Role),
			AttachStdout: true,
			AttachStderr: true,
			AttachStdin:  stdin,
			OpenStdin:    stdin,
			StdinOnce:    stdin,
		},
		HostConfig: &container.HostConfig{
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			NetworkMode: netMode,
			Init:        &yes,
			Mounts:      mounts,
			Resources: container.Resources{
				NanoCPUs:  lim.NanoCPUs,
				Memory:    lim.MemoryBytes,
				PidsLimit: &pids,
			},
		},
		Platform: plat,
	})
	if err != nil {
		return created{}, fmt.Errorf("creating %s container from %s: %w", spec.Role, spec.Image, err)
	}
	if err := b.chownMounts(ctx, res.ID, spec.Mounts); err != nil {
		b.forceRemove(res.ID)
		return created{}, err
	}
	c.id = res.ID
	return c, nil
}

// started registers a started container with its proxy.
func (b *Backend) started(ctx context.Context, c created, spec sandbox.Spec) {
	if c.proxy != nil {
		b.register(ctx, c.proxy, c.id, c.clientID, spec.Egress, spec.Role)
	}
}

// finished drains a container's decisions and checks that its proxy is
// still up: a proxy that died while the container ran fails it.
func (b *Backend) finished(ctx context.Context, c created) error {
	if c.proxy == nil {
		return nil
	}
	b.release(c.proxy, c.clientID)
	return b.proxyAlive(ctx, c.proxy)
}

// chownMounts makes the root of every writable volume owned by the sandbox
// user, without running anything as root: the daemon extracts a tar holding
// one directory entry per mount point, owned by uid:gid 1000:1000, which sets
// the ownership of the existing directory.
func (b *Backend) chownMounts(ctx context.Context, id string, mounts []sandbox.Mount) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	n := 0
	for _, m := range mounts {
		if m.ReadOnly {
			continue
		}
		name := strings.TrimPrefix(path.Clean(m.Target), "/") + "/"
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name, Mode: 0o755, Uid: sandbox.UID, Gid: sandbox.GID, ModTime: time.Unix(0, 0)}); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return nil
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if _, err := b.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/", Content: &buf}); err != nil {
		return fmt.Errorf("preparing volumes for the sandbox user: %w", err)
	}
	return nil
}

func (b *Backend) forceRemove(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _ = b.cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: false})
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// RunOnce implements sandbox.Backend.
func (b *Backend) RunOnce(ctx context.Context, spec sandbox.Spec, s sandbox.Streams) (int, error) {
	code, err := b.runOnce(ctx, spec, s)
	return code, Classify(err)
}

func (b *Backend) runOnce(ctx context.Context, spec sandbox.Spec, s sandbox.Streams) (int, error) {
	if len(spec.Cmd) == 0 {
		return -1, errors.New("docker: RunOnce needs a command")
	}
	c, err := b.create(ctx, spec, spec.Cmd, s.Stdin != nil)
	if err != nil {
		return -1, err
	}
	id := c.id
	defer b.forceRemove(id)
	att, err := b.cli.ContainerAttach(ctx, id, client.ContainerAttachOptions{Stream: true, Stdin: s.Stdin != nil, Stdout: true, Stderr: true})
	if err != nil {
		return -1, fmt.Errorf("attaching to %s container: %w", spec.Role, err)
	}
	defer att.Close()
	wait := b.cli.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNextExit})
	if _, err := b.cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return -1, fmt.Errorf("starting %s container: %w", spec.Role, err)
	}
	b.started(ctx, c, spec)
	if s.Stdin != nil {
		go func() {
			_, _ = io.Copy(att.Conn, s.Stdin)
			_ = att.CloseWrite()
		}()
	}
	copied := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(orDiscard(s.Stdout), orDiscard(s.Stderr), att.Reader)
		copied <- err
	}()
	select {
	case res := <-wait.Result:
		if err := <-copied; err != nil && ctx.Err() == nil {
			return -1, fmt.Errorf("reading %s container output: %w", spec.Role, err)
		}
		if res.Error != nil && res.Error.Message != "" {
			return -1, fmt.Errorf("%s container: %s", spec.Role, res.Error.Message)
		}
		if err := b.finished(ctx, c); err != nil {
			return -1, err
		}
		return int(res.StatusCode), nil
	case err := <-wait.Error:
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		return -1, fmt.Errorf("waiting for %s container: %w", spec.Role, err)
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

// Start implements sandbox.Backend.
func (b *Backend) Start(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	sb, err := b.start(ctx, spec)
	return sb, Classify(err)
}

func (b *Backend) start(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	c, err := b.create(ctx, spec, keepalive, false)
	if err != nil {
		return nil, err
	}
	if _, err := b.cli.ContainerStart(ctx, c.id, client.ContainerStartOptions{}); err != nil {
		b.forceRemove(c.id)
		return nil, fmt.Errorf("starting %s container: %w", spec.Role, err)
	}
	b.started(ctx, c, spec)
	return &box{b: b, id: c.id, spec: spec, c: c}, nil
}

// Sweep implements sandbox.Backend.
func (b *Backend) Sweep(ctx context.Context, runID string, opts ...sandbox.SweepOptions) error {
	keep := len(opts) > 0 && opts[0].KeepMarked
	keepAll := len(opts) > 0 && opts[0].KeepVolumes
	if runID == "" {
		return errors.New("docker: Sweep needs a run ID")
	}
	b.forgetRun(ctx, runID)
	f := make(client.Filters).Add("label", sandbox.LabelRun+"="+runID)
	cs, err := b.cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: f})
	if err != nil {
		return fmt.Errorf("listing containers of run %s: %w", runID, err)
	}
	var errs []error
	for _, c := range cs.Items {
		if _, err := b.cli.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
			errs = append(errs, err)
		}
	}
	var vs client.VolumeListResult
	if !keepAll {
		vs, err = b.cli.VolumeList(ctx, client.VolumeListOptions{Filters: f})
		if err != nil {
			return fmt.Errorf("listing volumes of run %s: %w", runID, err)
		}
	}
	for _, v := range vs.Items {
		if keep && v.Labels[sandbox.LabelKeep] == "true" {
			continue
		}
		if err := b.RemoveVolume(ctx, v.Name); err != nil {
			errs = append(errs, err)
		}
	}
	if err := b.removeNetworks(ctx, runID); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

type box struct {
	b    *Backend
	id   string
	spec sandbox.Spec
	c    created
	once sync.Once
}

func (x *box) ID() string { return x.id }

func (x *box) Exec(ctx context.Context, req sandbox.ExecRequest) (int, error) {
	code, err := x.exec(ctx, req)
	return code, Classify(err)
}

func (x *box) exec(ctx context.Context, req sandbox.ExecRequest) (int, error) {
	if len(req.Cmd) == 0 {
		return -1, errors.New("docker: Exec needs a command")
	}
	cli := x.b.cli
	// Every process the exec starts inherits this marker, so a cancelled exec
	// can be killed with its children: Docker has no call that stops an exec.
	mark := execMark()
	env := make(map[string]string, len(req.Env)+1)
	maps.Copy(env, req.Env)
	env[execMarkEnv] = mark
	ex, err := cli.ExecCreate(ctx, x.id, client.ExecCreateOptions{
		User:         sandbox.User,
		TTY:          req.TTY,
		AttachStdin:  req.Stdin != nil,
		AttachStdout: true,
		AttachStderr: true,
		Env:          sandbox.EnvList(env),
		WorkingDir:   req.WorkDir,
		Cmd:          req.Cmd,
	})
	if err != nil {
		return -1, fmt.Errorf("exec in %s container: %w", x.spec.Role, err)
	}
	att, err := cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{TTY: req.TTY})
	if err != nil {
		return -1, fmt.Errorf("attaching to exec in %s container: %w", x.spec.Role, err)
	}
	defer att.Close()
	if req.TTY && req.Resize != nil {
		go func() {
			for sz := range req.Resize {
				_, _ = cli.ExecResize(context.WithoutCancel(ctx), ex.ID, client.ExecResizeOptions{Height: sz.Rows, Width: sz.Cols})
			}
		}()
	}
	if req.Stdin != nil {
		go func() {
			_, _ = io.Copy(att.Conn, req.Stdin)
			_ = att.CloseWrite()
		}()
	}
	copied := make(chan error, 1)
	go func() {
		var err error
		if req.TTY {
			_, err = io.Copy(orDiscard(req.Stdout), att.Reader)
		} else {
			_, err = stdcopy.StdCopy(orDiscard(req.Stdout), orDiscard(req.Stderr), att.Reader)
		}
		copied <- err
	}()
	select {
	case <-ctx.Done():
		x.killExec(mark)
		return -1, ctx.Err()
	case err := <-copied:
		if err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
			return -1, fmt.Errorf("reading exec output: %w", err)
		}
	}
	// The output stream ends when the process exits; the exit code may lag
	// behind by a moment.
	for range 100 {
		res, err := cli.ExecInspect(ctx, ex.ID, client.ExecInspectOptions{})
		if err != nil {
			return -1, fmt.Errorf("inspecting exec: %w", err)
		}
		if !res.Running {
			if x.c.proxy != nil {
				if err := x.b.proxyAlive(ctx, x.c.proxy); err != nil {
					return -1, err
				}
			}
			return res.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			x.killExec(mark)
			return -1, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return -1, errors.New("docker: exec output ended but the process is still running")
}

// execMarkEnv is the variable that marks an exec's processes.
const execMarkEnv = "FCTL_EXEC"

func execMark() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// killScript kills every process whose environment carries the mark $1.
const killScript = `for p in /proc/[0-9]*; do
  if tr '\0' '\n' < "$p/environ" 2>/dev/null | grep -qx "` + execMarkEnv + `=$1"; then kill -KILL "${p#/proc/}" 2>/dev/null; fi
done; exit 0`

// killExec stops what a cancelled exec started, so that a cancelled session
// leaves no process behind in a container that stays up.
func (x *box) killExec(mark string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ex, err := x.b.cli.ExecCreate(ctx, x.id, client.ExecCreateOptions{
		User: sandbox.User,
		Cmd:  []string{"sh", "-c", killScript, "sh", mark},
	})
	if err != nil {
		return
	}
	if _, err := x.b.cli.ExecStart(ctx, ex.ID, client.ExecStartOptions{}); err != nil {
		return
	}
	for ctx.Err() == nil {
		res, err := x.b.cli.ExecInspect(ctx, ex.ID, client.ExecInspectOptions{})
		if err != nil || !res.Running {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (x *box) CopyIn(ctx context.Context, dir string, r io.Reader) error {
	if _, err := x.b.cli.CopyToContainer(ctx, x.id, client.CopyToContainerOptions{DestinationPath: dir, Content: r}); err != nil {
		return Classify(fmt.Errorf("copying into %s: %w", dir, err))
	}
	return nil
}

func (x *box) CopyOut(ctx context.Context, p string) (io.ReadCloser, error) {
	res, err := x.b.cli.CopyFromContainer(ctx, x.id, client.CopyFromContainerOptions{SourcePath: p})
	if err != nil {
		return nil, fmt.Errorf("copying %s out: %w", p, err)
	}
	return res.Content, nil
}

func (x *box) Remove(context.Context) error {
	x.once.Do(func() {
		if x.c.proxy != nil {
			x.b.release(x.c.proxy, x.c.clientID)
		}
		x.b.forceRemove(x.id)
	})
	return nil
}
