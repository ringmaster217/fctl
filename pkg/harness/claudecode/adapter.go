package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// Adapter implements harness.Harness for Claude Code.
type Adapter struct{}

// New returns the adapter.
func New() *Adapter { return &Adapter{} }

var _ harness.Harness = (*Adapter)(nil)

// Type implements harness.Harness.
func (*Adapter) Type() string { return harness.ClaudeCode }

// efforts are the --effort levels of Version.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// Effort maps a reasoningLevel to an --effort value.
func Effort(level string) (string, error) {
	l := strings.ToLower(strings.TrimSpace(level))
	switch l {
	case "":
		return "", nil
	case "minimal":
		return "low", nil
	case "maximum":
		return "max", nil
	}
	for _, e := range efforts {
		if l == e {
			return e, nil
		}
	}
	return "", fmt.Errorf("reasoningLevel %q is not a Claude Code effort level (%s)", level, strings.Join(efforts, ", "))
}

type mcpConfig struct {
	MCPServers map[string]mcpEntry `json:"mcpServers"`
}

type mcpEntry struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// MCPConfig returns the --mcp-config file for the effective MCP servers.
func MCPConfig(servers []harness.MCPServer) ([]byte, error) {
	cfg := mcpConfig{MCPServers: map[string]mcpEntry{}}
	for _, s := range servers {
		e := mcpEntry{Command: s.Command, Args: s.Args, Env: s.Env, URL: s.URL, Headers: s.Headers}
		if s.URL != "" {
			e.Type = "http"
		} else {
			e.Type = "stdio"
		}
		cfg.MCPServers[s.Name] = e
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// Args returns the claude command line for req. The task prompt goes in on
// stdin. --bare is never passed: it skips the OAuth token.
func Args(req harness.SessionRequest) ([]string, error) {
	args := []string{Binary, "-p", "--output-format", "stream-json", "--verbose",
		"--dangerously-skip-permissions",
		"--append-system-prompt-file", fctlDir + "/system-prompt.md",
		"--mcp-config", fctlDir + "/mcp.json", "--strict-mcp-config"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	effort, err := Effort(req.Reasoning)
	if err != nil {
		return nil, err
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	if req.ResumeID != "" {
		// Fork, so the resumed session gets a new ID and the one resumed
		// stays as it was: a stage restarted after a crash resumes the
		// last finished stage's session, not the crashed attempt's.
		args = append(args, "--resume", req.ResumeID, "--fork-session")
	}
	return args, nil
}

// files returns the files copied into $HOME before the session: the system
// prompt, the MCP config, and the skills (into the config directory, never
// into the repository, so they do not show up in the diff).
func files(req harness.SessionRequest) ([]sandbox.File, error) {
	mcp, err := MCPConfig(req.MCPServers)
	if err != nil {
		return nil, err
	}
	rel := strings.TrimPrefix(fctlDir, sandbox.Home+"/")
	out := []sandbox.File{
		{Path: rel + "/system-prompt.md", Data: []byte(req.SystemPrompt), Mode: 0o600},
		{Path: rel + "/mcp.json", Data: mcp, Mode: 0o600},
	}
	skills := strings.TrimPrefix(ConfigDir, sandbox.Home+"/") + "/skills/"
	for _, s := range req.Skills {
		if s.Name == "" || strings.ContainsAny(s.Name, "/\\") || s.Name == "." || s.Name == ".." {
			return nil, fmt.Errorf("claudecode: bad skill name %q", s.Name)
		}
		for _, f := range s.Files {
			out = append(out, sandbox.File{Path: skills + s.Name + "/" + f.Path, Data: f.Data, Mode: f.Mode})
		}
	}
	return out, nil
}

// sessionEnv is the environment of the claude process: the worker's
// variables, then the token and fctl's settings, which always win.
func sessionEnv(req harness.SessionRequest) map[string]string {
	env := map[string]string{}
	maps.Copy(env, req.Env)
	maps.Copy(env, containerEnv())
	env["CLAUDE_CODE_OAUTH_TOKEN"] = req.Credential
	return env
}

// Start implements harness.Harness.
func (a *Adapter) Start(ctx context.Context, sb sandbox.Sandbox, req harness.SessionRequest) (harness.Session, error) {
	for k := range req.Env {
		if ReservedEnv(k) {
			return nil, fmt.Errorf("worker variable %s would override Claude Code's sign-in or configuration; rename the secret", k)
		}
	}
	if req.Credential == "" {
		return nil, fmt.Errorf("%w: no Claude Code token (run `fctl auth login`)", harness.ErrAuth)
	}
	args, err := Args(req)
	if err != nil {
		return nil, err
	}
	fs, err := files(req)
	if err != nil {
		return nil, err
	}
	tr, err := sandbox.Tar(fs)
	if err != nil {
		return nil, err
	}
	if err := sb.CopyIn(ctx, sandbox.Home, tr); err != nil {
		return nil, fmt.Errorf("copying the worker prompt and skills into the sandbox: %w", err)
	}
	pr, pw := io.Pipe()
	stderr := &tailBuf{max: 4096}
	s := &session{ch: make(chan harness.Event, 64), done: make(chan struct{})}
	type execResult struct {
		code int
		err  error
	}
	exited := make(chan execResult, 1)
	go func() {
		code, err := sb.Exec(ctx, sandbox.ExecRequest{
			Cmd:     args,
			Env:     sessionEnv(req),
			WorkDir: req.WorkDir,
			Streams: sandbox.Streams{Stdin: strings.NewReader(req.Prompt), Stdout: pw, Stderr: stderr},
		})
		_ = pw.Close()
		exited <- execResult{code, err}
	}()
	go func() {
		defer close(s.done)
		p := newParser(req.Transcript, func(e harness.Event) {
			select {
			case s.ch <- e:
			case <-ctx.Done():
			}
		})
		perr := p.run(pr)
		_ = pr.Close()
		close(s.ch)
		ex := <-exited
		s.res, s.err = classify(ctx, p, ex.code, ex.err, perr, stderr.String())
	}()
	return s, nil
}

type session struct {
	ch   chan harness.Event
	done chan struct{}
	res  harness.Result
	err  error
}

func (s *session) Events() <-chan harness.Event { return s.ch }

func (s *session) Wait() (harness.Result, error) {
	<-s.done
	return s.res, s.err
}

// classify turns how the process ended into a result and, for failures, an
// error wrapping one of harness's failure classes.
func classify(ctx context.Context, p *parser, code int, execErr, parseErr error, stderr string) (harness.Result, error) {
	res := p.result()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return res, fmt.Errorf("%w: the run's time limit was reached while the agent was working", harness.ErrTimeout)
	case ctx.Err() != nil:
		return res, ctx.Err()
	case execErr != nil:
		return res, fmt.Errorf("running Claude Code: %w", execErr)
	case p.resumeGone:
		return res, fmt.Errorf("%w: %s", harness.ErrResumeFailed, p.errorText())
	case p.authFailed():
		return res, fmt.Errorf("%w: Claude Code could not sign in with the setup-token (%s); it may be expired or revoked: run `claude setup-token` and `fctl auth login`", harness.ErrAuth, p.errorText())
	case p.rateLimited():
		return res, fmt.Errorf("%w: Claude Code was rate limited (%s); your seat's usage limit may be reached, try again later", harness.ErrRateLimit, p.errorText())
	case !p.gotResult:
		detail := ""
		if parseErr != nil {
			detail += " (reading its output: " + parseErr.Error() + ")"
		}
		if t := strings.TrimSpace(stderr); t != "" {
			detail += "; stderr: " + t
		}
		return res, fmt.Errorf("%w: Claude Code exited %d without a result message%s", harness.ErrNoResult, code, detail)
	case res.IsError:
		return res, fmt.Errorf("%w: %s", harness.ErrFailed, p.errorText())
	}
	return res, nil
}

// tailBuf keeps the last max bytes written.
type tailBuf struct {
	max int
	b   []byte
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuf) String() string { return string(t.b) }
