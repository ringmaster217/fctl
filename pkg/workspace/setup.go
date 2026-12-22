package workspace

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// SetupCommand is one runner setupCommands item.
type SetupCommand struct {
	Index   int // position in setupCommands, counting null items
	Command string
}

// SetupCommands returns a runner's setupCommands without the null items.
func SetupCommands(r *spec.Runner) []SetupCommand {
	if r == nil {
		return nil
	}
	var out []SetupCommand
	for i, f := range r.SetupCommands.Value() {
		if c, ok := f.Get(); ok && strings.TrimSpace(c) != "" {
			out = append(out, SetupCommand{Index: i, Command: c})
		}
	}
	return out
}

// SetupRequest describes running setup in a started sandbox.
type SetupRequest struct {
	Sandbox  sandbox.Sandbox
	Commands []SetupCommand
	WorkDir  string
	Env      map[string]string
	// Log receives every output line, prefixed with the stream.
	Log io.Writer
	// OnLine, when set, is called for each output line.
	OnLine func(c SetupCommand, stream, line string)
}

// SetupError is a setup command that exited non-zero.
type SetupError struct {
	Command SetupCommand
	Code    int
	Tail    string
}

func (e *SetupError) Error() string {
	msg := fmt.Sprintf("setup command %d (%q) exited %d", e.Command.Index+1, e.Command.Command, e.Code)
	if e.Tail != "" {
		msg += "; last output:\n" + e.Tail
	}
	return msg
}

// RunSetup runs the setup commands in order with sh -c, as the sandbox user,
// in WorkDir. A marker outside every git tree (SetupMarker) records success,
// so setup runs once per workspace: when the marker exists RunSetup does
// nothing and returns skipped=true. A non-zero exit stops at that command and
// returns a *SetupError.
func RunSetup(ctx context.Context, req SetupRequest) (skipped bool, err error) {
	sb := req.Sandbox
	if code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"test", "-f", SetupMarker}}); err != nil {
		return false, err
	} else if code == 0 {
		return true, nil
	}
	for _, c := range req.Commands {
		t := &tail{n: 30}
		var mu sync.Mutex
		mk := func(stream string) io.Writer {
			return &lineWriter{fn: func(line string) {
				mu.Lock()
				defer mu.Unlock()
				_, _ = io.WriteString(t, line+"\n")
				if req.Log != nil {
					_, _ = fmt.Fprintf(req.Log, "[%d %s] %s\n", c.Index+1, stream, line)
				}
				if req.OnLine != nil {
					req.OnLine(c, stream, line)
				}
			}}
		}
		stdout, stderr := mk("stdout"), mk("stderr")
		if req.Log != nil {
			_, _ = fmt.Fprintf(req.Log, "$ %s\n", c.Command)
		}
		code, err := sb.Exec(ctx, sandbox.ExecRequest{
			Cmd:     []string{"sh", "-c", c.Command},
			Env:     req.Env,
			WorkDir: req.WorkDir,
			Streams: sandbox.Streams{Stdout: stdout, Stderr: stderr},
		})
		flush(stdout, stderr)
		if err != nil {
			return false, fmt.Errorf("setup command %d (%q): %w", c.Index+1, c.Command, err)
		}
		if code != 0 {
			return false, &SetupError{Command: c, Code: code, Tail: t.String()}
		}
	}
	if code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", "mkdir -p " + StateRoot + " && touch " + SetupMarker}}); err != nil {
		return false, err
	} else if code != 0 {
		return false, fmt.Errorf("recording that setup finished: exit %d", code)
	}
	return false, nil
}

// lineWriter calls fn for every complete line; flush emits the rest.
type lineWriter struct {
	mu  sync.Mutex
	buf []byte
	fn  func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.fn(strings.TrimSuffix(string(w.buf[:i]), "\r"))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

func flush(ws ...io.Writer) {
	for _, w := range ws {
		lw := w.(*lineWriter)
		lw.mu.Lock()
		if len(lw.buf) > 0 {
			lw.fn(string(lw.buf))
			lw.buf = nil
		}
		lw.mu.Unlock()
	}
}

// Image preflight exit codes.
const (
	preNoGit       = 10
	preNoWorkspace = 11
	preNoHome      = 12
	preNoClaude    = 13
)

// PreflightImage checks, from inside the runner container, what every runner
// image needs: sh, git, write access to /workspace and $HOME for the sandbox
// user, and (when claudePath is set) that Claude Code starts. Each failure
// names the cause and a fix.
func PreflightImage(ctx context.Context, sb sandbox.Sandbox, image, claudePath string) error {
	script := `command -v git >/dev/null 2>&1 || exit 10
probe=` + WorkspaceRoot + `/.fctl-write-test
( : > "$probe" && rm -f "$probe" ) 2>/dev/null || exit 11
mkdir -p "$HOME" 2>/dev/null; ( : > "$HOME/.fctl-write-test" && rm -f "$HOME/.fctl-write-test" ) 2>/dev/null || exit 12
`
	if claudePath != "" {
		script += shq(claudePath) + " --version >/dev/null 2>&1 || exit 13\n"
	}
	var out bytes.Buffer
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", script}, Streams: sandbox.Streams{Stdout: &out, Stderr: &out}})
	if err != nil {
		return fmt.Errorf("checking runner image %s: %w", image, err)
	}
	switch code {
	case 0:
		return nil
	case preNoGit:
		return fmt.Errorf("runner image %s has no git on PATH: install git in the image (docs/sandbox.md)", image)
	case preNoWorkspace:
		return fmt.Errorf("in runner image %s, uid %d cannot write to %s: fctl runs every container as %s, so the image must not mount anything read-only there (docs/sandbox.md)", image, sandbox.UID, WorkspaceRoot, sandbox.User)
	case preNoHome:
		return fmt.Errorf("in runner image %s, uid %d cannot write to $HOME (%s): check that the image does not override HOME or make it read-only (docs/sandbox.md)", image, sandbox.UID, sandbox.Home)
	case preNoClaude:
		return fmt.Errorf("Claude Code does not start in runner image %s: its native binary needs glibc, so Alpine and other musl images do not work; use a Debian- or Ubuntu-based image (docs/sandbox.md)", image) //nolint:staticcheck // product name
	case 126, 127:
		return fmt.Errorf("runner image %s has no sh: fctl needs /bin/sh to run setup commands (docs/sandbox.md)", image)
	}
	return fmt.Errorf("checking runner image %s: exit %d: %s", image, code, strings.TrimSpace(out.String()))
}
