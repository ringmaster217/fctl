// Package sandbox defines how fctl runs untrusted work in containers.
//
// The interface uses only operations a Kubernetes pod also offers (plan.md,
// "Keeping the sandbox interface Kubernetes-ready"): pull an image, create and
// remove volumes, run a one-shot container to completion, start a long-lived
// container, exec in it with streamed output, copy tar streams in and out,
// and delete. There are no host bind mounts and no Docker-only networking.
//
// Implementations: docker/ (local Docker, M1) and fake/ (host processes and
// temporary directories, for tests).
package sandbox

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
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

// Labels carried by every container and volume fctl creates.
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
}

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
	// Sweep removes every container and volume labelled with runID. At most
	// one SweepOptions may be given.
	Sweep(ctx context.Context, runID string, opts ...SweepOptions) error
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
