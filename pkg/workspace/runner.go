package workspace

import (
	"context"
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Runner is what fctl needs from a runner definition to start its
// containers.
type Runner struct {
	Name           string
	Image          string
	Platform       string // "" for the daemon's default
	Limits         sandbox.Limits
	RegistrySecret string // secret holding "username:token" for a private image; "" for none
	Setup          []SetupCommand
}

// RunnerFor reads a runner definition. fctl v1 runs Linux runners with a
// Docker image only.
func RunnerFor(r *spec.Runner) (Runner, error) {
	if r == nil {
		return Runner{}, fmt.Errorf("no runner")
	}
	if os := r.OS(); os != "linux" {
		return Runner{}, fmt.Errorf("runner %s is for %s; fctl v1 runs Linux runners only", r.Name, os)
	}
	p := r.Platform.Value()
	linux := p.Linux.Value()
	img := strings.TrimSpace(linux.DockerImage.Value())
	if img == "" {
		return Runner{}, fmt.Errorf("runner %s has no platform.linux.dockerImage", r.Name)
	}
	plat, err := sandbox.PlatformFor(p.Arch.Value())
	if err != nil {
		return Runner{}, fmt.Errorf("runner %s: %w", r.Name, err)
	}
	shape := r.InstanceShape.Value()
	return Runner{
		Name:           r.Name,
		Image:          img,
		Platform:       plat,
		Limits:         sandbox.LimitsFor(shape.VCPUs.Value(), shape.MemoryGB.Value()),
		RegistrySecret: linux.RegistryCredentialSecretName.Value(),
		Setup:          SetupCommands(r),
	}, nil
}

// Pull makes sure the runner's image is present. secret looks up the
// registry credential when the runner names one.
func (r Runner) Pull(ctx context.Context, b sandbox.Backend, secret func(name string) (string, error)) error {
	img := sandbox.Image{Ref: r.Image, Platform: r.Platform}
	if r.RegistrySecret != "" {
		v, err := secret(r.RegistrySecret)
		if err != nil {
			return fmt.Errorf("runner %s: registry credential: %w", r.Name, err)
		}
		auth, err := sandbox.ParseRegistryAuth(v)
		if err != nil {
			return fmt.Errorf("runner %s: secret %s: %w", r.Name, r.RegistrySecret, err)
		}
		img.Auth = &auth
	}
	if err := b.EnsureImage(ctx, img); err != nil {
		return fmt.Errorf("pulling runner %s's image %s: %w", r.Name, r.Image, err)
	}
	return nil
}

// FactoryRepos returns factory.yaml's repositories as resolve.Repository
// values (no requiredRepos), in file order. Layout of the result clones the
// eager ones.
func FactoryRepos(m *spec.Manifest) []resolve.Repository {
	if m == nil {
		return nil
	}
	var out []resolve.Repository
	for _, r := range m.Repositories.Value() {
		owner, name := r.Owner.Value(), r.Name.Value()
		if owner == "" || name == "" {
			continue
		}
		out = append(out, resolve.Repository{Owner: owner, Name: name, CodeForge: m.EffectiveForge(r), Deferred: r.Deferred.Value()})
	}
	return out
}

// PickRepos returns the repositories named "owner/name" in picks, from all,
// deferred or not, in the order given. An unknown name is an error.
func PickRepos(all []resolve.Repository, picks []string) ([]resolve.Repository, error) {
	var out []resolve.Repository
	for _, p := range picks {
		owner, name, ok := strings.Cut(p, "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
			return nil, fmt.Errorf("--repo %q: use owner/name", p)
		}
		found := false
		for _, r := range all {
			if strings.EqualFold(r.Owner, owner) && strings.EqualFold(r.Name, name) {
				r.Deferred = false
				out = append(out, r)
				found = true
				break
			}
		}
		if !found {
			var names []string
			for _, r := range all {
				names = append(names, r.Owner+"/"+r.Name)
			}
			return nil, fmt.Errorf("--repo %s is not one of the factory's repositories (%s)", p, strings.Join(names, ", "))
		}
	}
	return out, nil
}
