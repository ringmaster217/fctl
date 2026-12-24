package docker

import (
	"context"
	"slices"
	"strings"

	"github.com/moby/moby/client"

	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// HostInfo is what fctl doctor reports about the Docker host.
type HostInfo struct {
	Endpoint        string // where fctl reached it: "unix:///var/run/docker.sock (default)"
	Version         string // the daemon's version, such as 29.1.2
	Product         string // such as "Docker Desktop 4.49.0" or "Docker Engine - Community"
	OperatingSystem string // such as "Ubuntu 24.04.1 LTS", "Docker Desktop" or "OrbStack"
	OS, Arch        string // of the daemon: linux, x86_64 or aarch64
	Podman          bool   // the daemon is Podman's Docker-compatible API
	Rootless        bool   // the daemon runs rootless
	CgroupVersion   string
	MemoryLimit     bool // the daemon can enforce memory limits
	CPULimit        bool // the daemon can enforce CPU limits
}

// Info describes the daemon.
func (b *Backend) Info(ctx context.Context) (HostInfo, error) {
	in, err := b.cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		return HostInfo{}, Classify(err)
	}
	i := in.Info
	h := HostInfo{
		Endpoint: b.ep.Host + " (" + b.ep.Source + ")",
		Version:  i.ServerVersion, OperatingSystem: i.OperatingSystem, OS: i.OSType, Arch: i.Architecture,
		Rootless:      slices.ContainsFunc(i.SecurityOptions, func(s string) bool { return strings.Contains(s, "name=rootless") }),
		CgroupVersion: i.CgroupVersion, MemoryLimit: i.MemoryLimit, CPULimit: i.CPUCfsQuota,
	}
	if v, err := b.cli.ServerVersion(ctx, client.ServerVersionOptions{}); err == nil {
		h.Product = v.Platform.Name
		for _, c := range v.Components {
			if strings.Contains(strings.ToLower(c.Name), "podman") {
				h.Podman = true
			}
		}
	}
	if strings.Contains(strings.ToLower(h.Product), "podman") {
		h.Podman = true
	}
	return h, nil
}

var _ sandbox.DefaultPlatformer = (*Backend)(nil)

// DefaultPlatform implements sandbox.DefaultPlatformer from the daemon's
// architecture.
func (b *Backend) DefaultPlatform(ctx context.Context) (string, error) {
	in, err := b.cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		return "", Classify(err)
	}
	return sandbox.PlatformFor(in.Info.Architecture)
}
