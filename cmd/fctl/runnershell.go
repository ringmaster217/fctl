package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// newBackend opens the sandbox backend. Tests replace it.
var newBackend = func() (sandbox.Backend, error) {
	b, err := docker.New()
	if err != nil {
		return nil, err
	}
	return b, nil
}

// sweepTimeout bounds the cleanup after a command, even when it was
// interrupted.
const sweepTimeout = 2 * time.Minute

func newRunnerCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runner",
		Short: "Work with the factory's runners",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newRunnerShellCmd(gf))
	return cmd
}

type shellFlags struct {
	repos   []string
	noClone bool
	shell   string
	worker  string
}

func newRunnerShellCmd(gf *globalFlags) *cobra.Command {
	var sf shellFlags
	cmd := &cobra.Command{
		Use:   "shell [runner] [-- command...]",
		Short: "Open a shell in a runner's sandbox, set up as a run would be",
		Long: `shell starts a sandbox from a runner the way fctl run does: it pulls the
runner's image, clones the factory's repositories (the eager ones, or those
named with --repo; --no-clone skips cloning), runs the runner's setupCommands,
and opens an interactive shell in the workspace (--shell, default bash, or sh
when the image has no bash).

No tokens go into the sandbox: the GitHub token (fctl auth github, GH_TOKEN
or GITHUB_TOKEN) is used only by the clone container, as in a run, and the
Claude Code token not at all. Secrets go in only with --worker <name>, which
uses that worker's runner, repositories and secrets, to debug a real setup.

After --, the rest of the line runs instead of a shell, and its exit code
becomes fctl's. The sandbox, its containers and its volumes are removed when
the shell exits, when fctl is interrupted, and when the terminal goes away.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var command []string
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				command = args[dash:]
				args = args[:dash]
			}
			if len(args) > 1 {
				return fmt.Errorf("runner shell takes one runner name, got %d (put a command after --)", len(args))
			}
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			return runnerShell(cmd, gf, sf, name, command)
		},
	}
	f := cmd.Flags()
	f.StringSliceVar(&sf.repos, "repo", nil, "clone only these repositories (owner/name; repeatable)")
	f.BoolVar(&sf.noClone, "no-clone", false, "clone no repositories")
	f.StringVar(&sf.shell, "shell", "", "shell to run (default bash, falling back to sh)")
	f.StringVar(&sf.worker, "worker", "", "use this worker's runner, repositories and secrets")
	return cmd
}

// defaultShell runs bash when the image has it, sh otherwise.
var defaultShell = []string{"sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"}

func runnerShell(cmd *cobra.Command, gf *globalFlags, sf shellFlags, runnerName string, command []string) error {
	stderr := cmd.ErrOrStderr()
	if sf.noClone && len(sf.repos) > 0 {
		return errors.New("--repo and --no-clone cannot be used together")
	}
	if sf.shell != "" && command != nil {
		return errors.New("--shell and a command after -- cannot be used together")
	}
	lf, err := loadValidFactory(gf, stderr)
	if err != nil {
		return err
	}
	f := lf.res.Factory
	var w *resolve.Worker
	if sf.worker != "" {
		var ok bool
		if w, ok = lf.rsl.Worker(sf.worker); !ok {
			return fmt.Errorf("no worker %q (workers: %s)", sf.worker, workerNames(lf.rsl))
		}
		wr := w.Config.Runner.Value
		switch {
		case wr == "":
			return fmt.Errorf("worker %s has no runner", w.Name)
		case runnerName != "" && runnerName != wr:
			return fmt.Errorf("worker %s uses runner %s, not %s; drop the runner name or the --worker flag", w.Name, wr, runnerName)
		}
		runnerName = wr
	}
	if runnerName == "" {
		return fmt.Errorf("name a runner (runners: %s) or pass --worker", runnerNames(lf))
	}
	sr, ok := f.Runner(runnerName)
	if !ok {
		return fmt.Errorf("no runner %q (runners: %s)", runnerName, runnerNames(lf))
	}
	rc, err := workspace.RunnerFor(sr)
	if err != nil {
		return failed(err)
	}
	var repos []workspace.Repo
	switch {
	case sf.noClone:
	case len(sf.repos) > 0:
		picked, err := workspace.PickRepos(workspace.FactoryRepos(f.Manifest()), sf.repos)
		if err != nil {
			return err
		}
		repos = workspace.Layout(picked)
	case w != nil:
		repos = workspace.Layout(w.Config.Repositories)
	default:
		repos = workspace.Layout(workspace.FactoryRepos(f.Manifest()))
	}
	chain, err := secretsChain(gf)
	if err != nil {
		return err
	}
	env := map[string]string{}
	if w != nil {
		ss, err := secrets.Require(chain, w.Config.Secrets.Value)
		if err != nil {
			return failed(err)
		}
		for _, s := range ss {
			env[s.Name] = s.Value
		}
	}
	if id, err := workspace.HostIdentity(cmd.Context()); err == nil {
		maps.Copy(env, id.Env())
	}
	var token string
	if len(repos) > 0 {
		if token, _, err = githubToken(gf); err != nil {
			return err
		}
	}

	b, err := newBackend()
	if err != nil {
		return failed(dockerErr(err))
	}
	if c, ok := b.(io.Closer); ok {
		defer func() { _ = c.Close() }()
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	runID := events.NewRunID(time.Now())
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
		defer cancel()
		if err := b.Sweep(sctx, runID); err != nil {
			_, _ = fmt.Fprintf(stderr, "fctl: removing sandbox %s: %v (remove what is left with: docker rm -f $(docker ps -aq --filter label=fctl.run=%s); docker volume rm $(docker volume ls -q --filter label=fctl.run=%s))\n", events.ShortID(runID), err, runID, runID)
		}
	}()
	progress := func(format string, a ...any) { _, _ = fmt.Fprintf(stderr, "fctl: "+format+"\n", a...) }
	progress("sandbox %s: runner %s (%s)", events.ShortID(runID), rc.Name, rc.Image)

	vols := workspace.VolumesFor(runID)
	if err := vols.Create(ctx, b, runID); err != nil {
		return failed(err)
	}
	lookup := func(name string) (string, error) {
		ss, err := secrets.Require(chain, []string{name})
		if err != nil {
			return "", err
		}
		return ss[0].Value, nil
	}
	if err := rc.Pull(ctx, b, lookup); err != nil {
		return failed(err)
	}
	if len(repos) > 0 {
		names := make([]string, len(repos))
		for i, r := range repos {
			names[i] = r.FullName()
		}
		progress("cloning %s", strings.Join(names, ", "))
		if _, err := workspace.Clone(ctx, b, workspace.CloneRequest{RunID: runID, Volumes: vols, Repos: repos, Token: token, Log: stderr}); err != nil {
			return failed(err)
		}
	}
	workDir := workspace.WorkDir(repos)
	// With --worker the shell runs under that worker's network policy, so a
	// setup that needs an unlisted host fails here as it would in a run.
	var eg *sandbox.Egress
	if w != nil {
		if pol, ok := configEgress(&w.Config).Netpol(); ok {
			eg = &sandbox.Egress{Policy: pol, Tag: "shell"}
			progress("network policy of worker %s: only %s", w.Name, strings.Join(pol.Effective(), ", "))
			defer func() { reportShellDenials(context.WithoutCancel(ctx), b, runID, progress) }()
		}
	}
	sb, err := b.Start(ctx, sandbox.Spec{
		RunID: runID, Role: sandbox.RoleShell, Image: rc.Image, Platform: rc.Platform,
		Mounts: []sandbox.Mount{
			{Volume: vols.Workspace, Target: workspace.WorkspaceRoot},
			{Volume: vols.Home, Target: sandbox.Home},
			{Volume: vols.State, Target: workspace.StateRoot},
		},
		Env: env, WorkDir: workDir, Limits: rc.Limits, Egress: eg,
	})
	if err != nil {
		return failed(err)
	}
	if len(rc.Setup) > 0 {
		progress("running %d setup command(s)", len(rc.Setup))
		if _, err := workspace.RunSetup(ctx, workspace.SetupRequest{Sandbox: sb, Commands: rc.Setup, WorkDir: workDir, Log: stderr}); err != nil {
			return failed(err)
		}
	}

	shell := command
	switch {
	case shell != nil:
	case sf.shell != "":
		shell = []string{sf.shell}
	default:
		shell = defaultShell
	}
	in, out := cmd.InOrStdin(), cmd.OutOrStdout()
	req := sandbox.ExecRequest{Cmd: shell, WorkDir: workDir, Streams: sandbox.Streams{Stdin: in, Stdout: out, Stderr: stderr}}
	inFd, inTTY := terminalFd(in)
	_, outTTY := terminalFd(out)
	if inTTY && outTTY {
		state, err := term.MakeRaw(inFd)
		if err != nil {
			return failed(fmt.Errorf("could not put the terminal in raw mode: %w", err))
		}
		defer func() { _ = term.Restore(inFd, state) }()
		resize := make(chan sandbox.Size, 1)
		if c, r, err := term.GetSize(inFd); err == nil {
			resize <- sandbox.Size{Rows: uint(r), Cols: uint(c)} //nolint:gosec // terminal sizes are small
		}
		stopResize := watchResize(inFd, resize)
		defer stopResize()
		req.TTY, req.Resize = true, resize
		// In raw mode the terminal sends Ctrl-C to the shell, not to fctl.
		req.Stderr = out
	}
	if command == nil {
		progress("opening a shell in %s; exit it to remove the sandbox", workDir)
	}
	code, err := sb.Exec(ctx, req)
	switch {
	case ctx.Err() != nil:
		return failed(errors.New("interrupted; removing the sandbox"))
	case err != nil:
		return failed(err)
	}
	if code != 0 {
		return exitStatus(code)
	}
	return nil
}

// reportShellDenials prints the hosts the egress proxy refused during a
// shell under a network policy.
func reportShellDenials(ctx context.Context, b sandbox.Backend, runID string, progress func(string, ...any)) {
	ds, err := b.Decisions(ctx, runID)
	if err != nil {
		return
	}
	var hosts []string
	for _, d := range ds {
		if !d.Allowed && !slices.Contains(hosts, d.Host) {
			hosts = append(hosts, d.Host)
		}
	}
	if len(hosts) > 0 {
		slices.Sort(hosts)
		progress("%s", engine.DenialNote(hosts))
	}
}

func workerNames(r *resolve.Resolution) string {
	var names []string
	for _, w := range r.Workers {
		names = append(names, w.Name)
	}
	return orNone(names)
}

func runnerNames(lf *loadedFactory) string {
	var names []string
	for _, r := range lf.res.Factory.Runners() {
		names = append(names, r.Name)
	}
	slices.Sort(names)
	return orNone(names)
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
