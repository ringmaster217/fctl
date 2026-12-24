// Package claudecode is the llm.Completer that runs Claude Code in print
// mode with JSON output, one turn and no tools, in a utility container that
// has the tools volume and nothing else: no workspace, no repositories. The
// container stays up for the length of a run; the token goes into each call's
// environment, not the container's.
package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// DefaultModel is used when a request names none: a small, fast model.
const DefaultModel = "haiku"

// home is HOME for calls: the container has no home volume, so Claude Code
// keeps its (session-less) config under /tmp.
const home = "/tmp/fctl-llm"

// Options configure Start.
type Options struct {
	RunID    string
	Image    string // a glibc image with sh, such as the runner's: Claude Code's binary needs glibc
	Platform string
	Install  harness.Install // from the Claude Code adapter's Prepare: the tools mount and environment
	Token    string          // the Claude Code token for every call
	// Egress holds the container to platform hosts when the run has a
	// network policy (docs/network.md); nil means full egress.
	Egress *sandbox.Egress
}

// Client is a running utility container.
type Client struct {
	sb  sandbox.Sandbox
	bin string
	env map[string]string
	mu  sync.Mutex
}

var _ llm.Completer = (*Client)(nil)

// Start starts the utility container.
func Start(ctx context.Context, b sandbox.Backend, o Options) (*Client, error) {
	if o.Token == "" {
		return nil, fmt.Errorf("%w: no Claude Code token", llm.ErrAuth)
	}
	sb, err := b.Start(ctx, sandbox.Spec{
		RunID: o.RunID, Role: sandbox.RoleUtility, Image: o.Image, Platform: o.Platform,
		Mounts: o.Install.Mounts, Env: o.Install.Env, Egress: o.Egress,
	})
	if err != nil {
		return nil, fmt.Errorf("model-call container: %w", err)
	}
	return New(sb, o.Token, o.Install), nil
}

// New wraps a started sandbox that has the tools mounted.
func New(sb sandbox.Sandbox, token string, inst harness.Install) *Client {
	bin := inst.Binary
	if bin == "" {
		bin = hcc.Binary
	}
	env := map[string]string{}
	maps.Copy(env, inst.Env)
	env["HOME"] = home
	env["CLAUDE_CONFIG_DIR"] = home + "/.claude"
	env["CLAUDE_CODE_OAUTH_TOKEN"] = token
	return &Client{sb: sb, bin: bin, env: env}
}

// Close removes the container.
func (c *Client) Close(ctx context.Context) error { return c.sb.Remove(ctx) }

// Args returns the claude command line for req (the prompt goes in on stdin).
func Args(bin string, req llm.Request) []string {
	model := req.Model
	if model == "" {
		model = DefaultModel
	}
	turns := 1
	args := []string{bin, "-p", "--output-format", "json", "--tools", "",
		"--no-session-persistence", "--setting-sources", "", "--strict-mcp-config", "--disable-slash-commands",
		"--model", model}
	if req.System != "" {
		args = append(args, "--system-prompt", req.System)
	}
	if req.Schema != nil {
		// Structured output is a tool call and its result: two turns.
		turns = 2
		args = append(args, "--json-schema", string(req.Schema))
	}
	return append(args, "--max-turns", strconv.Itoa(turns))
}

// Complete implements llm.Completer. A schema answer that does not match is
// retried once.
func (c *Client) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	return llm.CompleteChecked(ctx, req, c.once)
}

func (c *Client) once(ctx context.Context, req llm.Request) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out, errb bytes.Buffer
	code, err := c.sb.Exec(ctx, sandbox.ExecRequest{
		Cmd: Args(c.bin, req), Env: c.env, WorkDir: "/tmp",
		Streams: sandbox.Streams{Stdin: strings.NewReader(req.Prompt), Stdout: &out, Stderr: &errb},
	})
	if err != nil {
		return llm.Response{}, fmt.Errorf("running Claude Code: %w", err)
	}
	return Parse(out.Bytes(), code, errb.String())
}

// result is Claude Code's --output-format json object.
type result struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           *string         `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Errors           []string        `json:"errors"`
	CostUSD          float64         `json:"total_cost_usd"`
	Status           int             `json:"api_error_status"`
	APIErrorType     string          `json:"api_error_type"`
	APIError         string          `json:"api_error"`
	Usage            struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

// Parse reads one call's output and classifies failures.
func Parse(out []byte, code int, stderr string) (llm.Response, error) {
	var r result
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil || r.Type != "result" {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if len(msg) > 500 {
			msg = msg[:500] + "…"
		}
		return llm.Response{}, fmt.Errorf("%w: Claude Code exited %d without a result: %s", llm.ErrFailed, code, msg)
	}
	u := events.Usage{InputTokens: r.Usage.InputTokens, OutputTokens: r.Usage.OutputTokens,
		CacheReadTokens: r.Usage.CacheReadInputTokens, CacheWriteTokens: r.Usage.CacheCreationInputTokens, CostUSD: r.CostUSD}
	res := llm.Response{Usage: u, Cost: u.CostUSD}
	if r.Result != nil {
		res.Text = *r.Result
	}
	if len(r.StructuredOutput) > 0 && string(r.StructuredOutput) != "null" {
		var c bytes.Buffer
		if json.Compact(&c, r.StructuredOutput) == nil {
			res.JSON = c.Bytes()
		}
	}
	if !r.IsError {
		return res, nil
	}
	text := res.Text
	if len(r.Errors) > 0 {
		text = strings.Join(r.Errors, "; ")
	}
	if text == "" {
		text = r.Subtype
	}
	switch {
	case r.Status == 401 || r.Status == 403 || r.APIErrorType == "authentication_error" || r.APIErrorType == "permission_error":
		return res, fmt.Errorf("%w: %s", llm.ErrAuth, text)
	case r.Status == 429 || r.APIErrorType == "rate_limit_error":
		return res, fmt.Errorf("%w: %s", llm.ErrRateLimit, text)
	case r.APIError == "connection_failed" || r.APIError == "timeout" || strings.Contains(text, "ECONN") || strings.Contains(text, "ENOTFOUND") || strings.Contains(text, "ETIMEDOUT"):
		return res, fmt.Errorf("%w: %s", llm.ErrNetwork, text)
	}
	return res, fmt.Errorf("%w: %s", llm.ErrFailed, text)
}
