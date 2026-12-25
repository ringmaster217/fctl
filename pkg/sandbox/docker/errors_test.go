package docker

import (
	"errors"
	"fmt"
	"testing"

	"github.com/ringmaster217/fctl/pkg/fault"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{errors.New("Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?"), fault.DockerUnreachable},
		{errors.New("permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock: Get \"http://%2Fvar%2Frun%2Fdocker.sock/_ping\": dial unix /var/run/docker.sock: connect: permission denied"), fault.DockerPermission},
		{fmt.Errorf("creating volume x: %w", errors.New("mkdir /var/lib/docker/volumes/x: no space left on device")), fault.DiskFull},
		{errors.New("exec failed: exit 1"), ""},
	}
	for _, tc := range cases {
		got := ""
		if f, ok := fault.Of(Classify(tc.err)); ok {
			got = f.Code
		}
		if got != tc.code {
			t.Errorf("Classify(%q) = %q, want %q", tc.err, got, tc.code)
		}
	}
}

func TestClassifyPull(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{errors.New("pulling image x: no matching manifest for linux/arm64 in the manifest list entries"), fault.PlatformMismatch},
		{errors.New("pulling image x: pull access denied for x, repository does not exist or may require 'docker login'"), fault.ImageUnauthorized},
		{errors.New("pulling image ghcr.io/a/b: Head \"https://ghcr.io/v2/a/b/manifests/1\": unauthorized"), fault.ImageUnauthorized},
		{errors.New("pulling image x: manifest unknown"), fault.ImageNotFound},
		{errors.New("pulling image x: Error response from daemon: manifest for x:nope not found: manifest unknown"), fault.ImageNotFound},
		{errors.New("pulling image x: no space left on device"), fault.DiskFull},
	}
	for _, tc := range cases {
		f, ok := fault.Of(ClassifyPull(tc.err, "x", "linux/arm64"))
		if !ok || f.Code != tc.code {
			t.Errorf("ClassifyPull(%q) = %v, want %q", tc.err, f, tc.code)
		}
	}
}
