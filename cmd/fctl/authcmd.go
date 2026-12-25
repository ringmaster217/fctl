package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/forge"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	llmcc "github.com/ringmaster217/fctl/pkg/llm/claudecode"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// newForge returns the GitHub client for token. Tests replace it.
var newForge = func(token string) (forge.Forge, error) {
	return forge.NewGitHub(token, forge.GitHubOptions{})
}

// now is the clock for token dates. Tests replace it.
var now = time.Now

func newAuthCmd(gf *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Store and check the Claude Code and GitHub tokens",
		Long: `auth manages the two tokens a run uses (fctl docs auth):

  login   store a Claude Code setup-token (from claude setup-token)
  github  store a GitHub token, after checking it can read the factory's repositories
  status  show which tokens fctl would use and when the Claude Code token expires
  check   run the preflight every run starts with`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newAuthLoginCmd(gf), newAuthGitHubCmd(gf), newAuthStatusCmd(gf), newAuthCheckCmd(gf))
	return cmd
}

func newAuthLoginCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Store a Claude Code setup-token",
		Long: `login stores the Claude Code token fctl runs agents with.

Run ` + "`claude setup-token`" + ` in a terminal where Claude Code is signed in to your
seat. It prints a token that starts with sk-ant-oat01- and lasts a year. Paste
it when login asks (it is not echoed), or pipe it in. fctl stores it in
secrets.yaml under the state directory with the date, so ` + "`fctl auth status`" + `
can warn before it expires.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stderr := cmd.ErrOrStderr()
			if _, tty := terminalFd(cmd.InOrStdin()); tty {
				_, _ = fmt.Fprintln(stderr, "Run `claude setup-token` in another terminal where Claude Code is signed in, then paste the token it prints.")
			}
			v, err := readSecret(cmd, "Claude Code token: ")
			if err != nil {
				return err
			}
			v = strings.TrimSpace(v)
			if strings.ContainsAny(v, " \t\r\n") {
				return errors.New("the token contains spaces or line breaks; paste only the token")
			}
			if !strings.HasPrefix(v, "sk-ant-") {
				_, _ = fmt.Fprintln(stderr, "fctl: warning: this does not look like a Claude Code setup-token (sk-ant-oat01-...); storing it anyway")
			}
			fp, err := secretsFile(gf)
			if err != nil {
				return err
			}
			fp.Now = now
			if err := fp.Set(secrets.ClaudeCodeToken, v); err != nil {
				return err
			}
			exp := now().Add(auth.TokenLifetime)
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "stored the Claude Code token in %s; it expires around %s. Check it with `fctl auth check`.\n", fp.Path, exp.Format("2006-01-02"))
			return nil
		},
	}
}

func newAuthGitHubCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "github",
		Short: "Store a GitHub token after checking it against the factory's repositories",
		Long: `github stores the GitHub token fctl clones, pushes and opens pull requests
with. Use a fine-grained personal access token limited to the factory's
repositories, with Contents: read and write and Pull requests: read and write
(read-only is enough for report and local runs).

The token is read without echo (or from a pipe) and checked against the GitHub
API first: it must be able to read every repository in factory.yaml. Without a
stored token fctl uses GH_TOKEN or GITHUB_TOKEN; it never uses ` + "`gh auth token`" + `.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			lf, err := loadValidFactory(gf, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			repos := workspace.FactoryRepos(lf.res.Factory.Manifest())
			if len(repos) == 0 {
				return failed(errors.New("factory.yaml lists no repositories to check the token against"))
			}
			v, err := readSecret(cmd, "GitHub token: ")
			if err != nil {
				return err
			}
			v = strings.TrimSpace(v)
			f, err := newForge(v)
			if err != nil {
				return err
			}
			var notes []string
			for _, r := range repos {
				repo, err := f.Repo(cmd.Context(), r.Owner, r.Name)
				if err != nil {
					return failed(fmt.Errorf("the token cannot read %s/%s: %w; nothing was stored", r.Owner, r.Name, err))
				}
				if err := forge.CheckAccess(repo, false); err != nil {
					return failed(fmt.Errorf("%w; nothing was stored", err))
				}
				if !repo.Permissions.Push {
					notes = append(notes, repo.FullName())
				}
			}
			fp, err := secretsFile(gf)
			if err != nil {
				return err
			}
			fp.Now = now
			if err := fp.Set(secrets.GitHubToken, v); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "stored the GitHub token in %s; it can read %d repositories.\n", fp.Path, len(repos))
			if len(notes) > 0 {
				_, _ = fmt.Fprintf(out, "It cannot push to %s, so only report and local runs work there.\n", strings.Join(notes, ", "))
			}
			return nil
		},
	}
}

type tokenStatus struct {
	Name      string `json:"name"`
	Present   bool   `json:"present"`
	Source    string `json:"source,omitempty"`
	StoredAt  string `json:"storedAt,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Expiry    string `json:"expiry,omitempty"` // ok, soon, expired, unknown
	DaysLeft  *int   `json:"daysLeft,omitempty"`
	Note      string `json:"note,omitempty"`
}

func newAuthStatusCmd(gf *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show which tokens fctl would use",
		Long: `status shows the stored Claude Code token (where it comes from, when it was
stored and when it expires, with a warning in its last 30 days), whether
CLAUDE_CODE_OAUTH_TOKEN is set (used only by workers whose harness.auth has
source environment), and which GitHub token fctl would use. It never prints a
token.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			chain, err := secretsChain(gf)
			if err != nil {
				return err
			}
			var st []tokenStatus
			cc := tokenStatus{Name: "Claude Code token"}
			if tok, err := auth.ClaudeToken(resolve.HarnessAuth{}, chain, os.Getenv); err == nil {
				cc.Present, cc.Source = true, tok.Source
				state, days := tok.ExpiryState(now())
				cc.Expiry = state
				if exp, ok := tok.Expires(); ok {
					cc.StoredAt = tok.StoredAt.Format("2006-01-02")
					cc.ExpiresAt = exp.Format("2006-01-02")
					cc.DaysLeft = &days
				}
				switch state {
				case auth.ExpirySoon:
					cc.Note = fmt.Sprintf("expires in %d days: run `claude setup-token` and `fctl auth login`", days)
				case auth.ExpiryPast:
					cc.Note = "expired: run `claude setup-token` and `fctl auth login`"
				case auth.ExpiryUnknown:
					cc.Note = "fctl does not know when it was created"
				}
			} else if errors.Is(err, auth.ErrNoToken) {
				cc.Note = "run `claude setup-token`, then `fctl auth login`"
			} else {
				return err
			}
			st = append(st, cc)
			env := tokenStatus{Name: "$" + auth.ClaudeEnv, Present: os.Getenv(auth.ClaudeEnv) != "", Note: "used only by workers with harness.auth {source: environment}"}
			st = append(st, env)
			gh := tokenStatus{Name: "GitHub token"}
			tok, src, err := githubToken(gf)
			if err != nil {
				return err
			}
			gh.Present, gh.Source = tok != "", src
			if tok == "" {
				gh.Note = "run `fctl auth github` or set GH_TOKEN; only public repositories can be cloned without one"
			}
			st = append(st, gh)
			if cc.Expiry == auth.ExpirySoon || cc.Expiry == auth.ExpiryPast {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "fctl: warning: the Claude Code token %s\n", cc.Note)
			}
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				return writeJSON(out, map[string]any{"tokens": st})
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			for _, s := range st {
				line := "not set"
				if s.Present {
					line = "set"
					if s.Source != "" {
						line += " (" + s.Source + ")"
					}
					if s.StoredAt != "" {
						line += ", stored " + s.StoredAt + ", expires " + s.ExpiresAt
					}
				}
				if s.Note != "" {
					line += "; " + s.Note
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\n", s.Name, line)
			}
			return tw.Flush()
		},
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

type checkFlags struct {
	worker  string
	deliver string
	pr      string
}

func newAuthCheckCmd(gf *globalFlags) *cobra.Command {
	var cf checkFlags
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Run the preflight a run starts with",
		Long: `check runs the same preflight as the first step of fctl run, for the
foreman (or --worker) and the delivery mode the run would use (or --deliver):

- a minimal Claude Code call (one turn, a small model, no tools) in a utility
  container from the worker's runner image, with the token harness.auth
  selects; an authentication failure is told apart from a network failure;
- the GitHub token's access to each of the worker's repositories: read always,
  push when the mode pushes;
- a value for every secret the worker lists.

Exit codes: 0 every check passed, 1 a check failed, 2 usage or internal error.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pc, err := preparePreflight(cmd, gf, cf.worker, cf.deliver, cf.pr)
			if err != nil {
				return err
			}
			defer pc.close()
			report := pc.preflight.Run(cmd.Context(), pc.req)
			out := cmd.OutOrStdout()
			if gf.output == outputJSON {
				if err := writeJSON(out, map[string]any{"worker": pc.worker.Name, "mode": pc.mode.Mode, "ok": report.Err() == nil, "checks": report}); err != nil {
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
	cmd.Flags().StringVar(&cf.worker, "worker", "", "check this worker instead of the foreman")
	cmd.Flags().StringVar(&cf.deliver, "deliver", "", "check for this delivery mode (report, local, draft-pr, pr, update-pr)")
	cmd.Flags().StringVar(&cf.pr, "pr", "", "the pull request for --deliver update-pr")
	return cmd
}

func writeReport(w io.Writer, r auth.Report) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, c := range r {
		mark := "ok"
		switch {
		case !c.OK:
			mark = "FAIL"
		case c.Skipped:
			mark = "skip"
		case c.Warning:
			mark = "warn"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", mark, c.Name, c.Detail)
		if (!c.OK || c.Warning) && (c.Hint != "" || c.Docs != "") {
			_, _ = fmt.Fprintf(tw, "\t\thint: %s\n", hintLine(c.Hint, c.Docs))
		}
	}
	_ = tw.Flush()
}

// preflightContext is everything a preflight needs, with the resources it
// opened.
type preflightContext struct {
	lf        *loadedFactory
	worker    *resolve.Worker
	mode      deliver.Mode
	repos     []workspace.Repo
	runner    workspace.Runner
	preflight *auth.Preflight
	req       auth.Request
	closers   []func()
}

func (p *preflightContext) close() {
	for i := len(p.closers) - 1; i >= 0; i-- {
		p.closers[i]()
	}
}

// pickWorker returns --worker's worker, or the foreman.
func pickWorker(lf *loadedFactory, name string) (*resolve.Worker, error) {
	if name != "" {
		w, ok := lf.rsl.Worker(name)
		if !ok {
			return nil, fmt.Errorf("no worker %q (workers: %s)", name, workerNames(lf.rsl))
		}
		return w, nil
	}
	w, ok := lf.rsl.Foreman()
	if !ok {
		return nil, fmt.Errorf("the factory has no single foreman; name a worker with --worker (workers: %s)", workerNames(lf.rsl))
	}
	return w, nil
}

// preparePreflight loads the factory, picks the worker and mode, finds the
// tokens and builds the preflight. Its Model starts a utility container from
// the worker's runner image, labelled with its own ID and swept by close.
func preparePreflight(cmd *cobra.Command, gf *globalFlags, workerName, deliverFlag, prFlag string) (*preflightContext, error) {
	lf, err := loadValidFactory(gf, cmd.ErrOrStderr())
	if err != nil {
		return nil, err
	}
	w, err := pickWorker(lf, workerName)
	if err != nil {
		return nil, err
	}
	f := lf.res.Factory
	sw, _ := f.Worker(w.Name)
	mode, err := deliver.ResolveMode(deliver.ModeInput{Flag: deliverFlag, PR: prFlag, Worker: f.WorkerXFctl(sw), Factory: f.XFctl()})
	if err != nil {
		return nil, err
	}
	repos := workspace.Layout(w.Config.Repositories)
	sr, ok := f.Runner(w.Config.Runner.Value)
	if !ok {
		return nil, failed(fmt.Errorf("worker %s's runner %q does not exist", w.Name, w.Config.Runner.Value))
	}
	rc, err := workspace.RunnerFor(sr)
	if err != nil {
		return nil, failed(err)
	}
	chain, err := secretsChain(gf)
	if err != nil {
		return nil, err
	}
	pc := &preflightContext{lf: lf, worker: w, mode: mode, repos: repos, runner: rc}
	var a resolve.HarnessAuth
	if w.Config.Harness.Auth.State == resolve.Set {
		a = w.Config.Harness.Auth.Value
	}
	tok, tokErr := auth.ClaudeToken(a, chain, os.Getenv)
	gh, _, err := githubToken(gf)
	if err != nil {
		return nil, err
	}
	var fg forge.Forge
	if gh != "" {
		if fg, err = newForge(gh); err != nil {
			return nil, err
		}
	}
	pc.req = auth.Request{Claude: tok, ClaudeErr: tokErr, GitHub: gh != "", Repos: repos, Push: deliver.PushesToGitHub(mode.Mode), Secrets: w.Config.Secrets.Value}
	pc.preflight = &auth.Preflight{Forge: fg, Secrets: chain, Now: now, Model: func(ctx context.Context, token string) (llm.Completer, error) {
		b, err := newBackend()
		if err != nil {
			return nil, dockerErr(err)
		}
		runID := events.NewRunID(now())
		pc.closers = append(pc.closers, func() {
			sctx, cancel := context.WithTimeout(context.Background(), sweepTimeout)
			defer cancel()
			_ = b.Sweep(sctx, runID)
			if c, ok := b.(io.Closer); ok {
				_ = c.Close()
			}
		})
		return startModel(ctx, b, rc, runID, token, chain, nil)
	}}
	return pc, nil
}

// startModel pulls the runner image, installs Claude Code and starts the
// model-call container.
func startModel(ctx context.Context, b sandbox.Backend, rc workspace.Runner, runID, token string, chain secrets.Provider, eg *sandbox.Egress) (llm.Completer, error) {
	lookup := func(name string) (string, error) {
		ss, err := secrets.Require(chain, []string{name})
		if err != nil {
			return "", err
		}
		return ss[0].Value, nil
	}
	if err := rc.Pull(ctx, b, lookup); err != nil {
		return nil, err
	}
	inst, err := hcc.New().Prepare(ctx, b, rc.Platform)
	if err != nil {
		return nil, err
	}
	return llmcc.Start(ctx, b, llmcc.Options{RunID: runID, Image: rc.Image, Platform: rc.Platform, Install: inst, Token: token, Egress: eg})
}
