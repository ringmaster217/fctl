// Package copilot is the llm.Completer that runs GitHub Copilot CLI with no
// tools in a utility container that has the tools volume and nothing else: no
// workspace, no repositories. The container stays up for the length of a run;
// the token goes into each call's environment, not the container's.
//
// Copilot CLI takes no schema, so a schema goes into the prompt and the JSON
// is read out of the answer, which llm.CompleteChecked validates.
package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"sync"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcp "github.com/ringmaster217/fctl/pkg/harness/copilot"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// DefaultModel is used when a request names none: a small, fast model.
const DefaultModel = "claude-haiku-5.5"

// Paths in the utility container, which has no home volume: Copilot CLI keeps
// its files under /tmp.
const (
	home        = "/tmp/fctl-llm"
	copilotHome = home + "/.copilot"
	usageFile   = copilotHome + "/usage.json"
)

// preamble precedes a request's system prompt, in place of the coding
// agent's assumption that it has tools.
const preamble = "This is a single question, and you have no tools. Answer it directly."

// Options configure Start.
type Options struct {
	RunID    string
	Image    string // a glibc image with sh, such as the runner's
	Platform string
	Install  harness.Install // from the Copilot adapter's Prepare: the tools mount and environment
	Token    string          // the Copilot token for every call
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
		return nil, fmt.Errorf("%w: no Copilot token", llm.ErrAuth)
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
		bin = hcp.Binary
	}
	env := map[string]string{}
	maps.Copy(env, inst.Env)
	env["HOME"] = home
	env["COPILOT_HOME"] = copilotHome
	env["COPILOT_AUTO_UPDATE"] = "false"
	env["COPILOT_ALLOW_ALL"] = "false"
	env[hcp.TokenEnv] = token
	return &Client{sb: sb, bin: bin, env: env}
}

// Close removes the container.
func (c *Client) Close(ctx context.Context) error { return c.sb.Remove(ctx) }

// Args returns the copilot command line for req. The prompt goes in on stdin
// and the system prompt as Copilot CLI's instructions. The model is offered
// no tool, and no permission to run one.
func Args(bin string, req llm.Request) []string {
	model := req.Model
	if model == "" {
		model = DefaultModel
	}
	args := append([]string{bin}, hcp.IsolationArgs()...)
	return append(args, "--available-tools=", "--usage-output-file", usageFile, "--model", model)
}

// Prompt is what goes to the model for req.
func Prompt(req llm.Request) string {
	if req.Schema == nil {
		return req.Prompt
	}
	return req.Prompt + "\n\nAnswer with only a JSON value that matches this JSON Schema, with no other text and no code fence:\n" + string(req.Schema)
}

// Complete implements llm.Completer. A schema answer that does not match is
// retried once.
func (c *Client) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	return llm.CompleteChecked(ctx, req, c.once)
}

// prepare writes the instructions from stdin and clears the last call's
// usage.
const prepare = `set -eu
mkdir -p "$1"
rm -f "$2"
cat > "$1/copilot-instructions.md"`

func (c *Client) once(ctx context.Context, req llm.Request) (llm.Response, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	system := preamble
	if req.System != "" {
		system += "\n\n" + req.System
	}
	var errb bytes.Buffer
	code, err := c.sb.Exec(ctx, sandbox.ExecRequest{
		Cmd: []string{"sh", "-c", prepare, "sh", copilotHome, usageFile}, Env: c.env,
		Streams: sandbox.Streams{Stdin: strings.NewReader(system), Stdout: io.Discard, Stderr: &errb},
	})
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(errb.String()))
	}
	if err != nil {
		return llm.Response{}, fmt.Errorf("preparing the model call: %w", err)
	}
	var out bytes.Buffer
	stderr := &harness.Tail{Max: 4096}
	code, err = c.sb.Exec(ctx, sandbox.ExecRequest{
		Cmd: Args(c.bin, req), Env: c.env, WorkDir: "/tmp",
		Streams: sandbox.Streams{Stdin: strings.NewReader(Prompt(req)), Stdout: &out, Stderr: stderr},
	})
	if err != nil {
		return llm.Response{}, fmt.Errorf("running Copilot CLI: %w", err)
	}
	return Parse(out.Bytes(), c.usage(ctx), code, stderr.String(), req.Schema != nil)
}

// usage is the last call's: each call is its own session. A call that wrote
// none has an unknown cost.
func (c *Client) usage(ctx context.Context) events.Usage {
	var out bytes.Buffer
	code, err := c.sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"cat", usageFile},
		Streams: sandbox.Streams{Stdout: &out, Stderr: io.Discard}})
	if err != nil || code != 0 {
		return events.Usage{CostUnknown: true}
	}
	u, err := hcp.ParseUsage(out.Bytes())
	if err != nil {
		return events.Usage{CostUnknown: true}
	}
	return u
}

// networkErrors are how Copilot CLI reports that it could not reach GitHub
// or the model.
var networkErrors = []string{"network fetch failed", "error sending request", "fetch failed", "ECONN", "ENOTFOUND", "ETIMEDOUT"}

// Parse reads one call's output and classifies failures. wantJSON reads the
// JSON value out of the answer.
func Parse(out []byte, u events.Usage, code int, stderr string, wantJSON bool) (llm.Response, error) {
	text, err := hcp.ParseCall(out, code, stderr)
	res := llm.Response{Text: text, Usage: u, Cost: u.CostUSD}
	if err == nil {
		if wantJSON {
			res.JSON = findJSON(text)
		}
		return res, nil
	}
	class, from := llm.ErrFailed, harness.ErrFailed
	switch {
	case errors.Is(err, harness.ErrAuth):
		class, from = llm.ErrAuth, harness.ErrAuth
	case errors.Is(err, harness.ErrRateLimit):
		class, from = llm.ErrRateLimit, harness.ErrRateLimit
	default:
		if errors.Is(err, harness.ErrNoResult) {
			from = harness.ErrNoResult
		}
		for _, s := range networkErrors {
			if strings.Contains(err.Error(), s) {
				class = llm.ErrNetwork
			}
		}
	}
	return res, fmt.Errorf("%w: %s", class, strings.TrimPrefix(err.Error(), from.Error()+": "))
}

// findJSON returns the JSON value in an answer, which may wrap it in a code
// fence or prose; nil when there is none.
func findJSON(text string) json.RawMessage {
	compact := func(raw []byte) json.RawMessage {
		var c bytes.Buffer
		if json.Compact(&c, raw) != nil {
			return nil
		}
		return c.Bytes()
	}
	if v := compact([]byte(strings.TrimSpace(text))); v != nil {
		return v
	}
	for i := range len(text) {
		if text[i] != '{' && text[i] != '[' {
			continue
		}
		var v json.RawMessage
		if json.NewDecoder(strings.NewReader(text[i:])).Decode(&v) == nil {
			return compact(v)
		}
	}
	return nil
}
