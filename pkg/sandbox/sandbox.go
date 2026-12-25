// Package sandbox defines how fctl runs untrusted work in containers.
//
// The interface uses only operations a Kubernetes pod also offers (plan.md,
// "Keeping the sandbox interface Kubernetes-ready"): pull an image, create and
// remove volumes, run a one-shot container to completion, start a long-lived
// container, exec in it with streamed output, copy tar streams in and out,
// and delete. There are no host bind mounts and no Docker-only networking:
// a container under a network policy (Spec.Egress) is held to it by the
// backend, which on Docker means an internal network and an egress proxy and
// on Kubernetes a NetworkPolicy that allows egress only to a proxy pod.
//
// Implementations: docker/ (local Docker, M1) and fake/ (host processes and
// temporary directories, for tests).
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/netpol"
)

// The sandbox user. Every container in a run runs as this uid:gid whatever
// the image says, so all containers agree on file ownership in the shared
// volumes. 1000 is the node user in fctl init's image.
const (
	UID  = 1000
	GID  = 1000
	User = "1000:1000"
	Home = "/fctl/home"
)

// Labels carried by every container, volume and network fctl creates.
const (
	LabelRun  = "fctl.run"
	LabelRole = "fctl.role"
	// LabelKeep marks a volume a sweep with KeepMarked leaves in place:
	// a blueprint run's harness-state volumes, which resume needs.
	LabelKeep = "fctl.keep"
)

// Roles name what a container is for.
const (
	RoleClone   = "clone"
	RoleAgent   = "agent"
	RoleCommit  = "commit"
	RolePush    = "push"
	RoleTools   = "tools"
	RoleShell   = "shell"
	RoleUtility = "utility"
	RoleEgress  = "egress" // the egress proxy of a network policy
)

// Limits caps a container's resources.
type Limits struct {
	NanoCPUs    int64 // 1e9 per vCPU
	MemoryBytes int64
	PIDs        int64
}

// Default limits when a runner has no instanceShape.
const (
	DefaultVCPUs    = 2
	DefaultMemoryGB = 4
	DefaultPIDs     = 1024
)

// LimitsFor returns the limits for a runner's instanceShape. Zero values (no
// instanceShape) give the defaults: 2 vCPUs and 4 GB. The process limit is
// always DefaultPIDs.
func LimitsFor(vcpus, memoryGB int64) Limits {
	if vcpus <= 0 || memoryGB <= 0 {
		vcpus, memoryGB = DefaultVCPUs, DefaultMemoryGB
	}
	return Limits{NanoCPUs: vcpus * 1e9, MemoryBytes: memoryGB << 30, PIDs: DefaultPIDs}
}

// DefaultLimits returns LimitsFor(0, 0).
func DefaultLimits() Limits { return LimitsFor(0, 0) }

// Mount attaches a named volume. There are no bind mounts.
type Mount struct {
	Volume   string
	Target   string // absolute path in the container
	ReadOnly bool
}

// Spec describes a container.
type Spec struct {
	RunID    string // labels the container fctl.run=<RunID>
	Role     string // labels the container fctl.role=<Role>
	Image    string
	Platform string // "linux/amd64" or "linux/arm64"; "" for the daemon's default
	Mounts   []Mount
	Env      map[string]string
	WorkDir  string
	// Cmd is the full command line for RunOnce; the image's entrypoint is
	// not used. Start ignores it and runs a process that keeps the container
	// up until Remove.
	Cmd    []string
	Limits Limits // zero means DefaultLimits
	// Egress holds the container to a network policy. Nil means full
	// egress, as before M4.
	Egress *Egress
}

// Egress is the network policy a container runs under (docs/network.md).
type Egress struct {
	Policy netpol.Policy
	// Tag names what the container is for, such as a stage attempt; every
	// Decision the container causes carries it.
	Tag string
}

// Resource is a container, volume or network a backend created for a run.
type Resource struct {
	Kind    string    `json:"kind"` // container, volume or network
	Name    string    `json:"name"`
	RunID   string    `json:"run"`
	Created time.Time `json:"created,omitzero"`
	Running bool      `json:"running,omitempty"` // a running container
	Keep    bool      `json:"keep,omitempty"`    // a volume created with Keep
}

// The kinds of Resource.
const (
	KindContainer = "container"
	KindVolume    = "volume"
	KindNetwork   = "network"
)

// Lister is a backend that can list every resource labelled with a run,
// so that fctl runs prune can find what crashed runs left behind.
type Lister interface {
	Resources(ctx context.Context) ([]Resource, error)
}

// DefaultPlatformer is a backend that knows the platform its daemon runs
// images on when none is given ("linux/arm64" on Apple Silicon). Without
// it, callers assume the host's architecture, which is wrong for an amd64
// fctl under Rosetta or a remote daemon.
type DefaultPlatformer interface {
	DefaultPlatform(ctx context.Context) (string, error)
}

// Decision is one request a container under a policy made through the
// egress proxy.
type Decision struct {
	Time       time.Time `json:"time"`
	Tag        string    `json:"tag"`  // the Egress.Tag of the container that made the request
	Role       string    `json:"role"` // that container's role
	PolicyHash string    `json:"policy"`
	Method     string    `json:"method"`
	Host       string    `json:"host"`
	Port       int       `json:"port"`
	Allowed    bool      `json:"allowed"`
	Rule       string    `json:"rule"`
}

// ErrEgress marks a failure of the egress proxy: it could not start or it
// stopped while a container needed it. fctl never falls back to full egress.
var ErrEgress = errors.New("the egress proxy failed")

// EnvList returns env as sorted KEY=VALUE pairs.
func EnvList(env map[string]string) []string {
	keys := slices.Sorted(maps.Keys(env))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

// Streams connects a process's standard streams. Nil means none (stdin) or
// discard (stdout, stderr).
type Streams struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// RegistryAuth is the credential for pulling a private image.
type RegistryAuth struct {
	Username string
	Password string
}

// ParseRegistryAuth reads a "username:token" secret value.
func ParseRegistryAuth(v string) (RegistryAuth, error) {
	u, p, ok := strings.Cut(v, ":")
	if !ok || u == "" || p == "" {
		return RegistryAuth{}, fmt.Errorf("registry credential must be \"username:token\"")
	}
	return RegistryAuth{Username: u, Password: p}, nil
}

// Image names an image to pull.
type Image struct {
	Ref      string
	Platform string        // "" for the daemon's default
	Auth     *RegistryAuth // nil for public images
}

// PlatformFor maps a runner's platform.arch to an image platform. "" stays
// "" (the daemon's default).
func PlatformFor(arch string) (string, error) {
	switch arch {
	case "":
		return "", nil
	case "x86_64", "amd64":
		return "linux/amd64", nil
	case "arm64", "aarch64":
		return "linux/arm64", nil
	}
	return "", fmt.Errorf("unsupported runner arch %q (fctl supports x86_64 and arm64)", arch)
}

// Volume describes a named volume.
type Volume struct {
	Name  string
	RunID string // labels the volume fctl.run=<RunID>; "" for shared volumes such as the tools volume
	// Keep labels the volume fctl.keep=true, so a sweep with KeepMarked
	// leaves it in place.
	Keep bool
}

// SweepOptions changes what Sweep removes.
type SweepOptions struct {
	// KeepMarked leaves volumes created with Keep in place. Containers are
	// always removed.
	KeepMarked bool
	// KeepVolumes leaves every volume of the run in place (--keep-sandbox).
	// Containers, egress proxies included, and networks are still removed.
	KeepVolumes bool
}

// VolumeName returns the name of a run's volume for purpose, such as
// "workspace".
func VolumeName(runID, purpose string) string { return "fctl-" + runID + "-" + purpose }

// Backend creates containers and volumes.
type Backend interface {
	// EnsureImage pulls the image unless it is already present.
	EnsureImage(ctx context.Context, img Image) error
	// CreateVolume creates a volume (no-op if it exists). Its root is
	// writable by the sandbox user.
	CreateVolume(ctx context.Context, v Volume) error
	// RemoveVolume removes a volume. A missing volume is not an error.
	RemoveVolume(ctx context.Context, name string) error
	// VolumeExists reports whether a volume exists.
	VolumeExists(ctx context.Context, name string) (bool, error)
	// RunOnce runs spec.Cmd in a new container, streams its output, waits
	// for it to exit, removes the container, and returns the exit code. A
	// cancelled context kills the container.
	RunOnce(ctx context.Context, spec Spec, s Streams) (int, error)
	// Start starts a long-lived container. The caller must Remove it.
	Start(ctx context.Context, spec Spec) (Sandbox, error)
	// Sweep removes every container, volume and network labelled with
	// runID. At most one SweepOptions may be given.
	Sweep(ctx context.Context, runID string, opts ...SweepOptions) error
	// Decisions returns the egress decisions made by runID's containers
	// since the last call, in order. A backend collects a container's
	// decisions by the time RunOnce returns or its Sandbox is removed.
	Decisions(ctx context.Context, runID string) ([]Decision, error)
}

// Size is a terminal size.
type Size struct{ Rows, Cols uint }

// ExecRequest is one process to run in a started sandbox.
type ExecRequest struct {
	Cmd     []string
	Env     map[string]string // added to the container's environment
	WorkDir string            // "" means the container's
	Streams
	TTY    bool
	Resize <-chan Size // TTY only: terminal size changes
}

// Sandbox is a started container.
type Sandbox interface {
	ID() string
	// Exec runs a process as the sandbox user and returns its exit code.
	Exec(ctx context.Context, req ExecRequest) (int, error)
	// CopyIn extracts a tar stream into dir, which must exist.
	CopyIn(ctx context.Context, dir string, tar io.Reader) error
	// CopyOut returns a tar stream of path (a file or directory); the
	// archive's top entry is path's base name.
	CopyOut(ctx context.Context, path string) (io.ReadCloser, error)
	// Remove stops and deletes the container. It is idempotent.
	Remove(ctx context.Context) error
}

// Egress proxy addressing: every proxy answers on its policy's network under
// this alias and port.
const (
	EgressAlias = "fctl-egress"
	EgressPort  = 3128
)

// ProxyEnv is the environment that points a container at its egress proxy.
// id goes in the proxy URL's user name, so the proxy's decisions name the
// container; it is not a credential. Both upper- and lower-case names are
// set (GNU wget reads only the lower-case ones), NODE_USE_ENV_PROXY makes
// Node's built-in fetch honour them, and NO_PROXY is empty so nothing
// bypasses the proxy (docs/sandbox.md, "Egress under a network policy").
func ProxyEnv(id string) map[string]string {
	u := fmt.Sprintf("http://%s@%s:%d", id, EgressAlias, EgressPort)
	env := map[string]string{"NODE_USE_ENV_PROXY": "1"}
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY"} {
		env[k] = u
		env[strings.ToLower(k)] = u
	}
	env["NO_PROXY"], env["no_proxy"] = "", ""
	return env
}
