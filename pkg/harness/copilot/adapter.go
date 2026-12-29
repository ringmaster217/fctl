package copilot

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// Adapter implements harness.Harness for GitHub Copilot CLI.
type Adapter struct{}

// New returns the adapter.
func New() *Adapter { return &Adapter{} }

var _ harness.Harness = (*Adapter)(nil)

// Type implements harness.Harness.
func (*Adapter) Type() string { return harness.Copilot }

// descriptor is Copilot CLI's declaration in the harness registry.
func descriptor() harness.Descriptor { return harness.Builtin.DescribeOrDefault(harness.Copilot) }

// TokenEnv is the variable Copilot CLI reads fctl's token from. It takes
// precedence over GH_TOKEN and GITHUB_TOKEN.
const TokenEnv = "COPILOT_GITHUB_TOKEN"

// excludedTools are the tools an agent does not get, so that nothing the
// repository configures runs with the Copilot token: lsp starts the language
// servers of .github/lsp.json, and the agent tools start the MCP servers of
// repository custom agents, both even in an untrusted folder.
const excludedTools = "task,lsp,write_agent,read_agent,list_agents,run_dynamic_workflow,dynamic_workflows_manage"

// IsolationArgs are the flags of every Copilot CLI call fctl makes: no
// questions, no updates, nothing of its own sent anywhere but to the model,
// and no built-in GitHub MCP server acting with the token. --trust-folder is
// never passed.
func IsolationArgs() []string {
	return []string{"--output-format", "json", "--no-ask-user", "--no-auto-update",
		"--disable-builtin-mcps", "--disable-client-telemetry", "--sync-session=off",
		"--secret-env-vars=" + TokenEnv}
}

type mcpConfig struct {
	MCPServers map[string]mcpEntry `json:"mcpServers"`
}

type mcpEntry struct {
	Type    string            `json:"type"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Tools   []string          `json:"tools"`
}

// MCPConfig returns the --additional-mcp-config file for the effective MCP
// servers.
func MCPConfig(servers []harness.MCPServer) ([]byte, error) {
	cfg := mcpConfig{MCPServers: map[string]mcpEntry{}}
	for _, s := range servers {
		e := mcpEntry{Type: "local", Command: s.Command, Args: s.Args, Env: s.Env, URL: s.URL, Headers: s.Headers, Tools: []string{"*"}}
		if s.URL != "" {
			e.Type = "http"
		}
		cfg.MCPServers[s.Name] = e
	}
	return json.MarshalIndent(cfg, "", "  ")
}

const (
	mcpFile   = fctlDir + "/mcp.json"
	usageFile = fctlDir + "/usage.json"
)

// Args returns the copilot command line for req, whose ResumeID is the
// session to continue in place. The prompt goes in on stdin.
func Args(req harness.SessionRequest) ([]string, error) {
	args := append([]string{Binary}, IsolationArgs()...)
	args = append(args, "--allow-all", "--excluded-tools="+excludedTools, "--usage-output-file", usageFile)
	if len(req.MCPServers) > 0 {
		args = append(args, "--additional-mcp-config", "@"+mcpFile)
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	effort, err := descriptor().Effort(req.Reasoning)
	if err != nil {
		return nil, err
	}
	if effort != "" {
		args = append(args, "--reasoning-effort", effort)
	}
	if req.ResumeID != "" {
		args = append(args, "--resume="+req.ResumeID)
	}
	return args, nil
}

// files returns the files copied into $HOME before the session: the system
// prompt as Copilot CLI's personal instructions, the MCP config and the
// skills. They go into COPILOT_HOME, never into the repository.
func files(req harness.SessionRequest) ([]sandbox.File, error) {
	rel := strings.TrimPrefix(Home, sandbox.Home+"/")
	out := []sandbox.File{{Path: rel + "/copilot-instructions.md", Data: []byte(req.SystemPrompt), Mode: 0o600}}
	if len(req.MCPServers) > 0 {
		mcp, err := MCPConfig(req.MCPServers)
		if err != nil {
			return nil, err
		}
		out = append(out, sandbox.File{Path: strings.TrimPrefix(mcpFile, sandbox.Home+"/"), Data: mcp, Mode: 0o600})
	}
	for _, s := range req.Skills {
		if s.Name == "" || strings.ContainsAny(s.Name, "/\\") || s.Name == "." || s.Name == ".." {
			return nil, fmt.Errorf("copilot: bad skill name %q", s.Name)
		}
		for _, f := range s.Files {
			out = append(out, sandbox.File{Path: rel + "/skills/" + s.Name + "/" + f.Path, Data: f.Data, Mode: f.Mode})
		}
	}
	return out, nil
}

// sessionEnv is the environment of the copilot process: the worker's
// variables, then fctl's settings and the token, which always win.
func sessionEnv(req harness.SessionRequest) map[string]string {
	env := map[string]string{}
	maps.Copy(env, req.Env)
	maps.Copy(env, containerEnv())
	env[TokenEnv] = req.Credential
	return env
}

const exitNoSession = 3

// prepareScript readies COPILOT_HOME ($1) for a session. The agent can write
// there, so only the sessions are kept: configuration, hooks, agents and
// plugins left behind are removed. To resume session $2 it copies it to the
// new ID $3, so the one resumed stays as it was (a stage restarted after a
// crash resumes the last finished stage's session, not the crashed
// attempt's), and prints the line that holds its totals so far.
const prepareScript = `set -eu
home=$1 old=$2 new=$3
if [ -L "$home" ]; then rm -f "$home"; fi
mkdir -p "$home"
find "$home" -mindepth 1 -maxdepth 1 ! -name session-state -exec rm -rf {} +
mkdir "$home/fctl"
[ -n "$old" ] || exit 0
src=$home/session-state/$old
[ -f "$src/events.jsonl" ] || exit 3
dst=$home/session-state/$new
cp -R "$src" "$dst"
find "$dst" -name '*.lock' -exec rm -f {} +
grep -rlF "$old" "$dst" | while IFS= read -r f; do sed -i "s/$old/$new/g" "$f"; done
grep '^{"type":"session.shutdown"' "$src/events.jsonl" | tail -n 1 || true
`

var sessionIDRE = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func newSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// prepareHome resets COPILOT_HOME and, when resume is set, forks that
// session: it returns the fork's ID and the totals it starts with.
func prepareHome(ctx context.Context, sb sandbox.Sandbox, resume string) (string, events.Usage, error) {
	var none events.Usage
	fork := ""
	if resume != "" {
		if !sessionIDRE.MatchString(resume) {
			return "", none, fmt.Errorf("%w: %q is not a Copilot CLI session ID", harness.ErrResumeFailed, resume)
		}
		fork = newSessionID()
	}
	var out, errb bytes.Buffer
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", prepareScript, "sh", Home, resume, fork},
		Streams: sandbox.Streams{Stdout: &out, Stderr: &errb}})
	switch {
	case err != nil:
		return "", none, fmt.Errorf("preparing %s in the sandbox: %w", Home, err)
	case code == exitNoSession:
		return "", none, fmt.Errorf("%w: there is no session %s", harness.ErrResumeFailed, resume)
	case code != 0:
		return "", none, fmt.Errorf("preparing %s in the sandbox: exit %d: %s", Home, code, strings.TrimSpace(errb.String()))
	}
	return fork, parseShutdown(out.Bytes()), nil
}

// Start implements harness.Harness.
func (a *Adapter) Start(ctx context.Context, sb sandbox.Sandbox, req harness.SessionRequest) (harness.Session, error) {
	d := descriptor()
	for k := range req.Env {
		if d.ReservedEnv(k) {
			return nil, fmt.Errorf("worker variable %s would override Copilot CLI's sign-in or configuration; rename the secret", k)
		}
	}
	if req.Credential == "" {
		return nil, fmt.Errorf("%w: no Copilot token; %s", harness.ErrAuth, d.Login())
	}
	if _, err := d.Effort(req.Reasoning); err != nil {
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
	fork, base, err := prepareHome(ctx, sb, req.ResumeID)
	if err != nil {
		return nil, err
	}
	req.ResumeID = fork
	args, err := Args(req)
	if err != nil {
		return nil, err
	}
	if err := sb.CopyIn(ctx, sandbox.Home, tr); err != nil {
		return nil, fmt.Errorf("copying the worker prompt and skills into the sandbox: %w", err)
	}
	pr, pw := io.Pipe()
	stderr := &harness.Tail{Max: 4096}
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
		emit := func(e harness.Event) {
			select {
			case s.ch <- e:
			case <-ctx.Done():
			}
		}
		p := newParser(fork, req.Transcript, emit)
		perr := p.run(pr)
		_ = pr.Close()
		ex := <-exited
		// Token counts and cost are only in the usage file, written as the
		// process ends. A killed one writes none.
		usage, ok := readUsage(ctx, sb, base)
		if ok {
			emit(harness.Event{Kind: harness.EventUsage, SessionID: p.sessionID, Usage: usage, Turns: p.turns})
		}
		close(s.ch)
		s.res, s.err = classify(ctx, p, ex.code, ex.err, perr, stderr.String())
		if !ok {
			// A session that was cancelled or timed out reports nothing, which
			// is not the same as costing nothing.
			usage.CostUnknown = true
		}
		s.res.Usage = usage
	}()
	return s, nil
}

// readUsage is what the session added to base.
func readUsage(ctx context.Context, sb sandbox.Sandbox, base events.Usage) (events.Usage, bool) {
	var out bytes.Buffer
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"cat", usageFile}, Streams: sandbox.Streams{Stdout: &out, Stderr: io.Discard}})
	if err != nil || code != 0 {
		return events.Usage{}, false
	}
	total, err := ParseUsage(out.Bytes())
	if err != nil {
		return events.Usage{}, false
	}
	return since(total, base), true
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

// ParseCall reads the output of one call made with IsolationArgs outside a
// session: the answer, or an error wrapping one of harness's failure classes.
func ParseCall(stdout []byte, code int, stderr string) (string, error) {
	p := newParser("", nil, func(harness.Event) {})
	perr := p.run(bytes.NewReader(stdout))
	res, err := classify(context.Background(), p, code, nil, perr, stderr)
	return res.FinalMessage, err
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
		return res, fmt.Errorf("running Copilot CLI: %w", execErr)
	}
	stderr = strings.TrimSpace(stderr)
	if p.gotResult && code == 0 && p.exitCode == 0 {
		return res, nil
	}
	detail := p.errText
	if detail == "" {
		detail = stderr
	}
	if detail == "" {
		detail = "no details"
	}
	switch {
	case strings.Contains(stderr, "No session, task, or name matched"):
		return res, fmt.Errorf("%w: %s", harness.ErrResumeFailed, detail)
	case rateLimited(p, stderr):
		return res, fmt.Errorf("%w: Copilot CLI was rate limited (%s); your plan's usage or credit limit may be reached, try again later", harness.ErrRateLimit, detail)
	case authFailed(p, stderr):
		d := descriptor()
		return res, fmt.Errorf("%w: Copilot CLI could not sign in with the token (%s); it may be expired or revoked, or lack the Copilot Requests permission: %s", harness.ErrAuth, detail, d.Login())
	case !p.gotResult:
		more := ""
		if parseErr != nil {
			more += " (reading its output: " + parseErr.Error() + ")"
		}
		if stderr != "" {
			more += "; stderr: " + stderr
		}
		return res, fmt.Errorf("%w: Copilot CLI exited %d without a result%s", harness.ErrNoResult, code, more)
	}
	res.IsError = true
	return res, fmt.Errorf("%w: %s", harness.ErrFailed, detail)
}

func rateLimited(p *parser, stderr string) bool {
	switch p.errType {
	case "rate_limit", "quota", "session_limits":
		return true
	}
	return p.errStatus == 429 || strings.Contains(strings.ToLower(stderr), "rate limit")
}

func authFailed(p *parser, stderr string) bool {
	switch p.errType {
	case "authentication", "authorization":
		return true
	}
	if strings.Contains(stderr, "No authentication information found") || strings.Contains(stderr, "Classic Personal Access Tokens") {
		return true
	}
	// "could not be validated" is also how a network failure reads; only
	// GitHub's refusal is the token's fault.
	return strings.Contains(stderr, "could not be validated") &&
		(strings.Contains(stderr, "(401)") || strings.Contains(stderr, "(403)") || strings.Contains(stderr, "Bad credentials"))
}
