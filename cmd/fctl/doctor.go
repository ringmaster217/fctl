package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/forge"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/validate"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// doctorHost is the Docker host fctl doctor checks.
type doctorHost interface {
	sandbox.Backend
	Ping(ctx context.Context) error
	Info(ctx context.Context) (docker.HostInfo, error)
}

// newDoctorHost connects to Docker; tests replace it.
var newDoctorHost = func() (doctorHost, error) {
	b, err := docker.New()
	if err != nil {
		return nil, err
	}
	return b, nil
}

// hostIdentity reads the git identity runs commit as; tests replace it.
var hostIdentity = workspace.HostIdentity

// Thresholds of the doctor's checks.
const (
	minDockerMajor = 25
	diskWarnBytes  = 10 << 30
	diskFailBytes  = 2 << 30
)

// dockerChecks are the names of the Docker checks, skipped together when
// the daemon is unreachable.
func (d *doctor) dockerChecks() []string {
	names := []string{"Docker version", "resource limits", "helper image", "volumes and containers", "disk space"}
	for _, h := range d.harnesses() {
		names = append(names, h.Name+" tools")
	}
	return append(names, "egress image")
}

// harnesses are the harnesses the factory's workers run on; outside one, the
// default.
func (d *doctor) harnesses() []harness.Descriptor {
	var rsl *resolve.Resolution
	if d.lf != nil {
		rsl = d.lf.rsl
	}
	chain, err := secretsChain(d.gf)
	if err != nil {
		chain = secrets.Chain{}
	}
	hs, err := usedHarnesses(rsl, chain, true)
	if err != nil {
		// tokens reports why the secrets cannot be read.
		hs, _ = usedHarnesses(rsl, secrets.Chain{}, true)
	}
	return hs
}

func newDoctorCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the host and the factory for problems",
		Long: `doctor checks, in order:

- the Docker daemon: reachable, version 25 or later, and able to enforce CPU and
  memory limits (Podman and rootless Docker are not supported in v1)
- the git helper image, creating a volume and a container, and free disk space
  for Docker
- the Claude Code tools volume and the egress proxy image
- the git identity runs commit as
- the stored tokens: inside a factory, with the same preflight as fctl auth
  check (a small Claude Code call and the GitHub token's access to each of the
  foreman's repositories)
- fctl validate

It keeps going after a failure, so you see every problem at once, but skips the
Docker checks when the daemon is unreachable. Outside a factory it skips the
factory and repository checks. Each failure or warning has a hint and a link to
fctl docs troubleshooting.

Exit codes: 0 nothing failed (warnings are fine), 1 a check failed, 2 usage or
internal error.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := &doctor{gf: gf, cmd: cmd}
			report := d.run(cmd.Context())
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				doc := map[string]any{"ok": report.Err() == nil, "checks": report}
				if d.lf != nil {
					doc["factory"] = d.lf.dir
				}
				if err := writeJSON(out, doc); err != nil {
					return err
				}
			} else {
				writeReport(out, report)
			}
			if report.Err() != nil {
				return failed(errReported)
			}
			return nil
		},
	}
}

// doctor runs the checks.
type doctor struct {
	gf  *globalFlags
	cmd *cobra.Command

	lf       *loadedFactory  // nil outside a factory or when it is invalid
	factory  *auth.Check     // the factory check, computed first, printed last
	policy   bool            // the factory has a network policy
	host     doctorHost      // nil when Docker is unreachable
	hostInfo docker.HostInfo // valid when host is set
	runID    string          // labels what the checks create, swept at the end
}

func (d *doctor) run(ctx context.Context) auth.Report {
	d.loadFactory()
	var r auth.Report
	r = append(r, d.daemon(ctx))
	if d.host == nil {
		for _, n := range d.dockerChecks() {
			r = append(r, auth.Check{Name: n, OK: true, Skipped: true, Detail: "skipped: Docker is unreachable"})
		}
	} else {
		d.runID = events.NewRunID(now())
		defer func() {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
			defer cancel()
			_ = d.host.Sweep(sctx, d.runID)
		}()
		r = append(r, d.version(ctx), d.limits())
		helper := d.helperImage(ctx)
		r = append(r, helper)
		r = append(r, d.containers(ctx, helper.OK)...)
		for _, h := range d.harnesses() {
			r = append(r, d.tools(ctx, h))
		}
		r = append(r, d.egress(ctx))
	}
	r = append(r, d.identity(ctx))
	r = append(r, d.tokens(ctx)...)
	r = append(r, *d.factory)
	return r
}

// loadFactory finds and validates the factory, without printing anything.
func (d *doctor) loadFactory() {
	cwd, err := os.Getwd()
	if err == nil {
		var dir string
		if dir, err = resolveFactoryDir(d.gf.factory, cwd); err == nil {
			var res *validate.Result
			if res, err = validate.Run(dir); err == nil {
				d.factory = factoryCheck(dir, res)
				if res.Summary.Errors == 0 {
					d.lf = &loadedFactory{dir: dir, res: res, rsl: resolve.Resolve(res.Factory)}
					d.policy = engine.HasPolicy(harness.Builtin, res.Factory, d.lf.rsl)
				}
				return
			}
		}
	}
	c := auth.Check{Name: "factory"}
	if f, ok := fault.Of(err); ok && f.Code == fault.FactoryNotFound {
		c.OK, c.Skipped = true, true
		c.Detail = "not in a factory: factory and repository checks skipped (pass --factory <dir> to check one)"
	} else {
		c.Fail(err)
	}
	d.factory = &c
}

func factoryCheck(dir string, res *validate.Result) *auth.Check {
	c := &auth.Check{Name: "factory"}
	switch s := res.Summary; {
	case s.Errors > 0:
		c.Detail = fmt.Sprintf("%s: %d errors, %d warnings", dir, s.Errors, s.Warnings)
		c.Hint = "Run `fctl validate` to see each problem with its location, and fix the errors."
	case s.Warnings > 0:
		c.OK, c.Warning = true, true
		c.Detail = fmt.Sprintf("%s: valid, %d warnings", dir, s.Warnings)
		c.Hint = "Run `fctl validate` to see them."
	default:
		c.OK, c.Detail = true, dir+": valid"
	}
	return c
}

func (d *doctor) daemon(ctx context.Context) auth.Check {
	c := auth.Check{Name: "Docker daemon"}
	h, err := newDoctorHost()
	if err != nil {
		c.Fail(dockerErr(err))
		return c
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := h.Ping(pctx); err != nil {
		c.Fail(err)
		return c
	}
	info, err := h.Info(pctx)
	if err != nil {
		c.Fail(err)
		return c
	}
	d.host, d.hostInfo = h, info
	c.OK = true
	c.Detail = "reachable"
	if info.OperatingSystem != "" {
		c.Detail += " (" + info.OperatingSystem + ")"
	}
	if info.Endpoint != "" {
		c.Detail += " at " + info.Endpoint
	}
	return c
}

// unsupportedHint is the hint for a Docker setup fctl v1 does not support.
const unsupportedHint = "fctl v1 supports Docker Engine 25 or later on Linux, and Docker Desktop, OrbStack or Colima on macOS. Runs may work, but are not tested here."

func (d *doctor) version(context.Context) auth.Check {
	h := d.hostInfo
	c := auth.Check{Name: "Docker version", OK: true}
	c.Detail = h.Version
	if h.Product != "" {
		c.Detail += " (" + h.Product + ")"
	}
	c.Detail += " on " + h.OS + "/" + h.Arch
	switch {
	case h.Podman:
		c.Warning, c.Hint = true, "This is Podman, which fctl v1 does not support. "+unsupportedHint
	case h.Rootless:
		c.Warning, c.Hint = true, "This is rootless Docker, which fctl v1 does not support. "+unsupportedHint
	case major(h.Version) < minDockerMajor:
		c.OK, c.Hint = false, fmt.Sprintf("Upgrade Docker Engine to %d or later.", minDockerMajor)
	}
	return c
}

// major returns the major number of a version such as 29.1.2, or 0.
func major(v string) int {
	n, _ := strconv.Atoi(strings.SplitN(strings.TrimPrefix(v, "v"), ".", 2)[0])
	return n
}

func (d *doctor) limits() auth.Check {
	h := d.hostInfo
	c := auth.Check{Name: "resource limits", OK: true}
	var missing []string
	if !h.CPULimit {
		missing = append(missing, "CPU")
	}
	if !h.MemoryLimit {
		missing = append(missing, "memory")
	}
	cg := ""
	if h.CgroupVersion != "" {
		cg = " (cgroup v" + h.CgroupVersion + ")"
	}
	if len(missing) == 0 {
		c.Detail = "CPU and memory limits are enforced" + cg
		return c
	}
	c.Warning = true
	c.Detail = "the daemon cannot enforce " + strings.Join(missing, " or ") + " limits" + cg
	c.Hint = "A runner's cpus and memory settings will not be enforced. Enable the cgroup cpu and memory controllers for Docker (on cgroup v2, delegate them to the docker service)."
	return c
}

func (d *doctor) helperImage(ctx context.Context) auth.Check {
	c := auth.Check{Name: "helper image"}
	if err := d.host.EnsureImage(ctx, sandbox.Image{Ref: workspace.HelperImage}); err != nil {
		c.Fail(err)
		if c.Docs == fault.Docs(fault.ImageNotFound) || c.Docs == fault.Docs(fault.ImageUnauthorized) {
			c.Hint = "fctl pins this image by digest on Docker Hub, so it exists: check that Docker can reach docker.io (a registry mirror or proxy may be in the way)."
		}
		return c
	}
	c.OK, c.Detail = true, "present (clones, commits and pushes run in it)"
	return c
}

// containers creates a volume and runs a container on it, which also
// measures the free space where Docker keeps volumes.
func (d *doctor) containers(ctx context.Context, helper bool) []auth.Check {
	run := auth.Check{Name: "volumes and containers"}
	disk := auth.Check{Name: "disk space"}
	if !helper {
		run.OK, run.Skipped, run.Detail = true, true, "skipped: no helper image to run"
		disk.OK, disk.Skipped, disk.Detail = true, true, "skipped: no helper image to run"
		return []auth.Check{run, disk}
	}
	vol := sandbox.VolumeName(d.runID, "doctor")
	if err := d.host.CreateVolume(ctx, sandbox.Volume{Name: vol, RunID: d.runID}); err != nil {
		run.Fail(err)
		disk.OK, disk.Skipped, disk.Detail = true, true, "skipped: no volume to measure"
		return []auth.Check{run, disk}
	}
	var out bytes.Buffer
	code, err := d.host.RunOnce(ctx, sandbox.Spec{
		RunID: d.runID, Role: sandbox.RoleUtility, Image: workspace.HelperImage,
		Mounts: []sandbox.Mount{{Volume: vol, Target: "/probe"}},
		Cmd:    []string{"df", "-Pk", "/probe"},
	}, sandbox.Streams{Stdout: &out, Stderr: &out})
	if err == nil && code != 0 {
		err = fmt.Errorf("a test container exited %d: %s", code, strings.TrimSpace(out.String()))
	}
	if err != nil {
		run.Fail(err)
		disk.OK, disk.Skipped, disk.Detail = true, true, "skipped: the test container did not run"
		return []auth.Check{run, disk}
	}
	run.OK, run.Detail = true, "created a volume and ran a container on it"
	free, ok := dfAvailable(out.String())
	switch {
	case !ok:
		disk.OK, disk.Warning = true, true
		disk.Detail = "could not read the free space: " + strings.TrimSpace(out.String())
	case free < diskFailBytes:
		disk.Detail = humanBytes(free) + " free for Docker's volumes"
		disk.Hint, disk.Docs = "A run needs room for its workspace, harness state and images. "+diskHintText, fault.Docs(fault.DiskFull)
	case free < diskWarnBytes:
		disk.OK, disk.Warning = true, true
		disk.Detail = humanBytes(free) + " free for Docker's volumes"
		disk.Hint, disk.Docs = "Runs with large repositories may run out. "+diskHintText, fault.Docs(fault.DiskFull)
	default:
		disk.OK, disk.Detail = true, humanBytes(free)+" free for Docker's volumes"
	}
	return []auth.Check{run, disk}
}

const diskHintText = "`fctl runs prune` removes stopped runs' volumes, and `docker system prune` removes unused images."

// dfAvailable reads the available bytes from `df -Pk` output.
func dfAvailable(out string) (int64, bool) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return 0, false
	}
	f := strings.Fields(lines[len(lines)-1])
	if len(f) < 4 {
		return 0, false
	}
	kb, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil {
		return 0, false
	}
	return kb * 1024, true
}

func humanBytes(n int64) string {
	const gib = 1 << 30
	if n >= gib {
		return fmt.Sprintf("%.1f GiB", float64(n)/gib)
	}
	return fmt.Sprintf("%d MiB", n>>20)
}

func (d *doctor) tools(ctx context.Context, h harness.Descriptor) auth.Check {
	c := auth.Check{Name: h.Name + " tools", OK: true}
	plat, _ := sandbox.PlatformFor(d.hostInfo.Arch)
	vol, version, err := harnessTools(h.Type, plat)
	if err != nil {
		c.OK = false
		c.Detail = err.Error()
		c.Hint = h.Name + " has builds for x86_64 and arm64 only."
		return c
	}
	ok, err := d.host.VolumeExists(ctx, vol)
	switch {
	case err != nil:
		c.Fail(err)
	case ok:
		c.Detail = h.Name + " " + version + " is installed"
	default:
		c.Detail = h.Name + " " + version + " is not installed yet; the first run downloads it"
	}
	return c
}

func (d *doctor) egress(ctx context.Context) auth.Check {
	c := auth.Check{Name: "egress image", OK: true}
	ref, err := egressimg.Image()
	if err != nil {
		c.Detail = fault.Clean(err.Error())
		c.Hint = "Build the image with `make egress-image` and set " + egressimg.EnvImage + " to the image ID it prints (docs/network.md)."
		if errors.Is(err, egressimg.ErrNoImage) && !d.policy {
			c.Warning = true
			c.Detail = "none configured; only factories with a networkPolicy need one"
			return c
		}
		c.OK = false
		if d.policy {
			c.Detail += "; this factory has a networkPolicy, so its runs need the image"
		}
		return c
	}
	if err := d.host.EnsureImage(ctx, sandbox.Image{Ref: ref}); err != nil {
		c.Fail(err)
		return c
	}
	c.Detail = "present (" + ref + ")"
	return c
}

func (d *doctor) identity(ctx context.Context) auth.Check {
	c := auth.Check{Name: "git identity"}
	id, err := hostIdentity(ctx)
	if err != nil {
		c.Detail = "git config user.name and user.email are not both set"
		c.Hint = "fctl commits as you: run `git config --global user.name \"Your Name\"` and `git config --global user.email you@example.com`."
		return c
	}
	c.OK, c.Detail = true, id.Name+" <"+id.Email+">"
	return c
}

// tokens checks the stored tokens: inside a valid factory with the
// preflight of fctl auth check, elsewhere only whether they are there.
func (d *doctor) tokens(ctx context.Context) []auth.Check {
	if d.lf != nil {
		pc, err := preparePreflight(d.cmd, d.gf, "", "", "")
		if err == nil {
			defer pc.close()
			if d.host == nil {
				pc.preflight.SkipCall = "Docker is unreachable"
			}
			return pc.preflight.Run(ctx, pc.req)
		}
		c := auth.Check{Name: "preflight"}
		c.Fail(err)
		return []auth.Check{c}
	}
	chain, err := secretsChain(d.gf)
	if err != nil {
		c := auth.Check{Name: "secrets"}
		c.Fail(err)
		return []auth.Check{c}
	}
	harnesses, err := usedHarnesses(nil, chain, true)
	if err != nil {
		c := auth.Check{Name: "secrets"}
		c.Fail(err)
		return []auth.Check{c}
	}
	var checks []auth.HarnessCheck
	for _, h := range harnesses {
		tok, tokErr := auth.HarnessToken(h, resolve.HarnessAuth{}, chain, os.Getenv)
		checks = append(checks, auth.HarnessCheck{Harness: h, Token: tok, Err: tokErr})
	}
	p := &auth.Preflight{Secrets: chain, Now: now, SkipCall: "that needs a factory's runner image"}
	r := p.Run(ctx, auth.Request{Harnesses: checks})
	gh := auth.Check{Name: "GitHub token", OK: true}
	ghTok, src, err := githubToken(d.gf)
	switch {
	case err != nil:
		gh.Fail(err)
	case ghTok == "":
		gh.Warning = true
		gh.Detail = "not set; only public repositories can be cloned, and nothing can be pushed"
		gh.Hint, gh.Docs = forge.TokenMissingHint, fault.Docs(fault.GitHubTokenMissing)
	default:
		gh.Detail = "found (" + src + ")"
	}
	return append(r, gh)
}
