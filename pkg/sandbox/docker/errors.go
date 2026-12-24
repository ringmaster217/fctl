package docker

import (
	"fmt"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	"github.com/ringmaster217/fctl/pkg/fault"
)

// Hints for the environment errors the backend classifies
// (docs/troubleshooting.md).
const (
	contextHint     = "fctl picks the Docker daemon like the docker CLI does: DOCKER_HOST, else DOCKER_CONTEXT or the current context (docker context ls), else /var/run/docker.sock. Fix the context with docker context use, or set DOCKER_HOST."
	unreachableHint = "Start Docker (Docker Desktop, OrbStack, Colima, or `sudo systemctl start docker`), or point DOCKER_HOST at a running daemon."
	permissionHint  = "Your user cannot use the Docker socket. Add it to the docker group (`sudo usermod -aG docker $USER`, then log in again), or set DOCKER_HOST to a daemon you can use."
	diskHint        = "Free disk space for Docker: `fctl runs prune` removes stopped runs' volumes, and `docker system prune` removes unused images and containers."
	notFoundHint    = "Check the image reference %s in the runner's platform settings: the name, and a tag or digest that exists in its registry."
	unauthHint      = "Check the image name. If the registry is private, log in with `docker login <registry>` or set registryCredentialSecretName in the runner's platform settings."
)

// Classify turns a Docker error that comes from the environment (the daemon
// is down, the socket is not ours, the disk is full) into a fault with a
// hint. Other errors are returned as they are.
func Classify(err error) error {
	if err == nil {
		return nil
	}
	if isFault(err) {
		return err
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "no space left on device"):
		return fault.New(fault.DiskFull, diskHint, err)
	case strings.Contains(low, "permission denied") &&
		(strings.Contains(low, "docker.sock") || strings.Contains(low, "docker daemon socket") || strings.Contains(low, "docker api")):
		return fault.New(fault.DockerPermission, permissionHint, err)
	case client.IsErrConnectionFailed(err),
		strings.Contains(low, "cannot connect to the docker daemon"),
		strings.Contains(low, "is the docker daemon running"):
		return fault.New(fault.DockerUnreachable, unreachableHint, err)
	}
	return err
}

// ClassifyPull classifies a failure to make ref available for platform.
func ClassifyPull(err error, ref, platform string) error {
	if err == nil {
		return nil
	}
	if c := Classify(err); isFault(c) {
		return c
	}
	low := strings.ToLower(err.Error())
	switch {
	case strings.Contains(low, "no matching manifest"), strings.Contains(low, "does not match the specified platform"),
		strings.Contains(low, "no match for platform"):
		hint := "The image has no build for this machine's platform. Use an image published for it (a multi-arch image), or build one."
		if platform != "" {
			hint = fmt.Sprintf("The image has no build for %s. Use an image published for %s (a multi-arch image), or build one.", platform, platform)
		}
		return fault.New(fault.PlatformMismatch, hint, err)
	case cerrdefs.IsUnauthorized(err), cerrdefs.IsPermissionDenied(err),
		strings.Contains(low, "unauthorized"), strings.Contains(low, "pull access denied"),
		strings.Contains(low, "authentication required"), strings.Contains(low, "denied: "):
		return fault.New(fault.ImageUnauthorized, unauthHint, err)
	case cerrdefs.IsNotFound(err), strings.Contains(low, "manifest unknown"), strings.Contains(low, "not found"):
		return fault.New(fault.ImageNotFound, fmt.Sprintf(notFoundHint, ref), err)
	}
	return err
}

func isFault(err error) bool {
	_, ok := fault.Of(err)
	return ok
}
