package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/ringmaster217/fctl/internal/egress"
	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// proxyUID is the egress image's user.
const proxyUID = 65532

// proxy is one running egress proxy: one per run and distinct policy.
type proxy struct {
	runID   string
	hash    string
	network string                  // fctl-<run>-egress-<hash>, internal
	id      string                  // the proxy container
	lines   int                     // decision lines already read
	clients map[string]egressClient // by client ID (the proxy URL's user name)
	byIP    map[string]egressClient // fallback for tools that send no user name
}

type egressClient struct {
	tag, role string
	ip        string
}

// egressState is the Docker backend's egress bookkeeping.
type egressState struct {
	start   sync.Mutex // serializes proxy creation
	mu      sync.Mutex
	proxies map[string]*proxy // by runID + "/" + hash
	pending map[string][]sandbox.Decision
}

func (s *egressState) init() {
	if s.proxies == nil {
		s.proxies = map[string]*proxy{}
		s.pending = map[string][]sandbox.Decision{}
	}
}

// NetworkName is the internal network of a run's policy.
func NetworkName(runID, hash string) string { return "fctl-" + runID + "-egress-" + hash }

func newClientID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "c-" + hex.EncodeToString(b[:])
}

// ensureProxy returns the run's proxy for pol, starting it (and its internal
// network) the first time.
func (b *Backend) ensureProxy(ctx context.Context, runID string, pol netpol.Policy) (*proxy, error) {
	if runID == "" {
		return nil, errors.New("docker: a container under a network policy needs a run ID")
	}
	b.eg.start.Lock()
	defer b.eg.start.Unlock()
	key := runID + "/" + pol.Hash()
	b.eg.mu.Lock()
	b.eg.init()
	p := b.eg.proxies[key]
	b.eg.mu.Unlock()
	if p != nil {
		if err := b.proxyAlive(ctx, p); err != nil {
			return nil, err
		}
		return p, nil
	}
	p, err := b.startProxy(ctx, runID, pol)
	if err != nil {
		return nil, err
	}
	b.eg.mu.Lock()
	b.eg.proxies[key] = p
	b.eg.mu.Unlock()
	return p, nil
}

func egressErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", sandbox.ErrEgress, fmt.Sprintf(format, args...))
}

func (b *Backend) startProxy(ctx context.Context, runID string, pol netpol.Policy) (*proxy, error) {
	ref, err := b.egressImage()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", sandbox.ErrEgress, err)
	}
	if err := b.ensureEgressImage(ctx, ref); err != nil {
		return nil, err
	}
	p := &proxy{runID: runID, hash: pol.Hash(), clients: map[string]egressClient{}, byIP: map[string]egressClient{}}
	p.network = NetworkName(runID, p.hash)
	l := labels(runID, sandbox.RoleEgress)
	if _, err := b.cli.NetworkCreate(ctx, p.network, client.NetworkCreateOptions{Driver: "bridge", Internal: true, Labels: l}); err != nil && !cerrdefs.IsConflict(err) {
		return nil, egressErr("creating the internal network %s: %v", p.network, err)
	}
	cfg, err := json.Marshal(egress.Config{Policy: pol})
	if err != nil {
		return nil, err
	}
	pids := int64(256)
	res, err := b.cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{Image: ref, Labels: l},
		HostConfig: &container.HostConfig{
			CapDrop:     []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"},
			NetworkMode: "bridge",
			Resources:   container.Resources{NanoCPUs: 5e8, Memory: 128 << 20, PidsLimit: &pids},
		},
	})
	if err != nil {
		return nil, egressErr("creating the proxy container from %s: %v", ref, err)
	}
	p.id = res.ID
	fail := func(format string, args ...any) (*proxy, error) {
		msg := fmt.Sprintf(format, args...)
		if tail := b.logTail(p.id); tail != "" {
			msg += "; proxy output:\n" + tail
		}
		b.forceRemove(p.id)
		return nil, egressErr("%s", msg)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "config.json", Mode: 0o644, Size: int64(len(cfg)), Uid: proxyUID, Gid: proxyUID, ModTime: time.Unix(0, 0)})
	_, _ = tw.Write(cfg)
	_ = tw.Close()
	if _, err := b.cli.CopyToContainer(ctx, p.id, client.CopyToContainerOptions{DestinationPath: "/etc/fctl-egress", Content: &buf}); err != nil {
		return fail("copying the proxy configuration: %v", err)
	}
	if _, err := b.cli.NetworkConnect(ctx, p.network, client.NetworkConnectOptions{Container: p.id, EndpointConfig: &network.EndpointSettings{Aliases: []string{sandbox.EgressAlias}}}); err != nil {
		return fail("attaching the proxy to %s: %v", p.network, err)
	}
	if _, err := b.cli.ContainerStart(ctx, p.id, client.ContainerStartOptions{}); err != nil {
		return fail("starting the proxy: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		code, err := b.execCode(ctx, p.id, []string{"/fctl-egress", "health"})
		if err == nil && code == 0 {
			return p, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fail("the proxy did not become healthy within 30 seconds")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (b *Backend) ensureEgressImage(ctx context.Context, ref string) error {
	if strings.HasPrefix(ref, "sha256:") {
		if _, err := b.cli.ImageInspect(ctx, ref); err != nil {
			return egressErr("the egress image %s is not on this Docker host (run make egress-image): %v", ref, err)
		}
		return nil
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: ref}); err != nil {
		return egressErr("pulling the egress image: %v", err)
	}
	return nil
}

// execCode runs cmd in a container as its image's user and returns the exit
// code, discarding output.
func (b *Backend) execCode(ctx context.Context, id string, cmd []string) (int, error) {
	ex, err := b.cli.ExecCreate(ctx, id, client.ExecCreateOptions{Cmd: cmd, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return -1, err
	}
	att, err := b.cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return -1, err
	}
	_, _ = io.Copy(io.Discard, att.Reader)
	att.Close()
	for range 50 {
		res, err := b.cli.ExecInspect(ctx, ex.ID, client.ExecInspectOptions{})
		if err != nil {
			return -1, err
		}
		if !res.Running {
			return res.ExitCode, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return -1, errors.New("exec did not finish")
}

func (b *Backend) logTail(id string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rc, err := b.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Tail: "20"})
	if err != nil {
		return ""
	}
	defer func() { _ = rc.Close() }()
	var out bytes.Buffer
	_, _ = stdcopy.StdCopy(&out, &out, rc)
	return strings.TrimSpace(out.String())
}

// proxyAlive returns an ErrEgress error when p's container is not running.
func (b *Backend) proxyAlive(ctx context.Context, p *proxy) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	res, err := b.cli.ContainerInspect(ctx, p.id, client.ContainerInspectOptions{})
	if err != nil {
		return egressErr("the proxy for network %s is gone: %v", p.network, err)
	}
	if st := res.Container.State; st == nil || !st.Running {
		code := -1
		if st != nil {
			code = st.ExitCode
		}
		return egressErr("the proxy for network %s stopped (exit code %d); fctl never falls back to full egress", p.network, code)
	}
	return nil
}

// register records a client container. id is the user name in its proxy
// URL; its IP address is added when the container is running.
func (b *Backend) register(ctx context.Context, p *proxy, containerID, clientID string, e *sandbox.Egress, role string) {
	c := egressClient{tag: e.Tag, role: role}
	if res, err := b.cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{}); err == nil && res.Container.NetworkSettings != nil {
		if ep, ok := res.Container.NetworkSettings.Networks[p.network]; ok && ep != nil && ep.IPAddress.IsValid() {
			c.ip = ep.IPAddress.String()
		}
	}
	b.eg.mu.Lock()
	defer b.eg.mu.Unlock()
	p.clients[clientID] = c
	if c.ip != "" {
		p.byIP[c.ip] = c
	}
}

// release drains p's decisions and forgets a client.
func (b *Backend) release(p *proxy, clientID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b.drain(ctx, p)
	b.eg.mu.Lock()
	defer b.eg.mu.Unlock()
	if c, ok := p.clients[clientID]; ok && c.ip != "" {
		delete(p.byIP, c.ip)
	}
}

// drain reads the proxy's new decision lines into the run's pending list.
func (b *Backend) drain(ctx context.Context, p *proxy) {
	rc, err := b.cli.ContainerLogs(ctx, p.id, client.ContainerLogsOptions{ShowStdout: true})
	if err != nil {
		return
	}
	defer func() { _ = rc.Close() }()
	var out bytes.Buffer
	_, _ = stdcopy.StdCopy(&out, io.Discard, rc)
	b.eg.mu.Lock()
	defer b.eg.mu.Unlock()
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		if n <= p.lines {
			continue
		}
		var d egress.Decision
		if json.Unmarshal(sc.Bytes(), &d) != nil {
			continue
		}
		c, ok := p.clients[d.ID]
		if !ok {
			if a, err := netip.ParseAddr(d.Client); err == nil {
				c = p.byIP[a.String()]
			}
		}
		b.eg.pending[p.runID] = append(b.eg.pending[p.runID], sandbox.Decision{
			Time: d.Time, Tag: c.tag, Role: c.role, PolicyHash: p.hash, Method: d.Method,
			Host: d.Host, Port: d.Port, Allowed: d.Allowed, Rule: d.Rule,
		})
	}
	p.lines = n
}

// Decisions implements sandbox.Backend.
func (b *Backend) Decisions(ctx context.Context, runID string) ([]sandbox.Decision, error) {
	b.eg.mu.Lock()
	b.eg.init()
	var ps []*proxy
	for _, p := range b.eg.proxies {
		if p.runID == runID {
			ps = append(ps, p)
		}
	}
	b.eg.mu.Unlock()
	for _, p := range ps {
		b.drain(ctx, p)
	}
	b.eg.mu.Lock()
	defer b.eg.mu.Unlock()
	out := b.eg.pending[runID]
	delete(b.eg.pending, runID)
	return out, nil
}

// forgetRun drains and drops a run's proxies before Sweep removes them.
func (b *Backend) forgetRun(ctx context.Context, runID string) {
	b.eg.mu.Lock()
	b.eg.init()
	var ps []*proxy
	for k, p := range b.eg.proxies {
		if p.runID == runID {
			ps = append(ps, p)
			delete(b.eg.proxies, k)
		}
	}
	b.eg.mu.Unlock()
	for _, p := range ps {
		b.drain(ctx, p)
	}
}

// removeNetworks removes every network labelled with runID.
func (b *Backend) removeNetworks(ctx context.Context, runID string) error {
	f := make(client.Filters).Add("label", sandbox.LabelRun+"="+runID)
	ns, err := b.cli.NetworkList(ctx, client.NetworkListOptions{Filters: f})
	if err != nil {
		return fmt.Errorf("listing networks of run %s: %w", runID, err)
	}
	var errs []error
	for _, n := range ns.Items {
		if _, err := b.cli.NetworkRemove(ctx, n.ID, client.NetworkRemoveOptions{}); err != nil && !cerrdefs.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("removing network %s: %w", n.Name, err))
		}
	}
	return errors.Join(errs...)
}
