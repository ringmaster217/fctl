package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// Script tail limits: the last ScriptTailLines lines, at most ScriptTailBytes.
const (
	ScriptTailLines = 50
	ScriptTailBytes = 4 << 10
)

// ExitTimedOut is the exit code a script that ran out of time gets, as with
// timeout(1).
const ExitTimedOut = 124

// ScriptDir is where a {file} script is copied in, outside every git tree.
const ScriptDir = StateRoot + "/scripts"

// ScriptRequest is one script to run in a started sandbox, after setup.
type ScriptRequest struct {
	Sandbox sandbox.Sandbox
	// Inline is a shell command, run with sh -c. Otherwise File is the
	// content of a {file} script named Name, copied in and run directly.
	Inline string
	File   []byte
	Name   string
	// Mode is the {file} script's permission bits; 0 means 0755.
	Mode    int64
	WorkDir string
	Env     map[string]string
	// Timeout bounds the script; 0 means spec.ScriptTimeoutDefault.
	Timeout time.Duration
	// Log receives every output line, prefixed with the stream.
	Log io.Writer
	// OnLine, when set, is called for each output line.
	OnLine func(stream, line string)
}

// ScriptResult is a finished script.
type ScriptResult struct {
	ExitCode int
	// Tail is the end of the output: the last ScriptTailLines lines, at most
	// ScriptTailBytes, with a note when the script timed out.
	Tail     string
	TimedOut bool
	Duration time.Duration
}

// RunScript runs a script and returns its exit code and output tail. A
// script that runs past its timeout is stopped and gets ExitTimedOut. The
// error is for a script that could not run, or a cancelled ctx.
func RunScript(ctx context.Context, req ScriptRequest) (ScriptResult, error) {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = spec.ScriptTimeoutDefault
	}
	cmd := []string{"sh", "-c", req.Inline}
	if req.Inline == "" {
		name := path.Base(req.Name)
		if name == "." || name == "/" || name == "" {
			name = "script"
		}
		mode := req.Mode
		if mode == 0 {
			mode = 0o755
		}
		if code, err := req.Sandbox.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"mkdir", "-p", ScriptDir}}); err != nil {
			return ScriptResult{}, fmt.Errorf("creating %s: %w", ScriptDir, err)
		} else if code != 0 {
			return ScriptResult{}, fmt.Errorf("creating %s: exit %d", ScriptDir, code)
		}
		tr, err := sandbox.Tar([]sandbox.File{{Path: name, Data: req.File, Mode: mode}})
		if err != nil {
			return ScriptResult{}, err
		}
		if err := req.Sandbox.CopyIn(ctx, ScriptDir, tr); err != nil {
			return ScriptResult{}, fmt.Errorf("copying in the script %s: %w", req.Name, err)
		}
		cmd = []string{ScriptDir + "/" + name}
	}
	if req.Log != nil {
		label := req.Inline
		if label == "" {
			label = req.Name
		}
		_, _ = fmt.Fprintf(req.Log, "$ %s\n", label)
	}
	t := &lineTail{lines: ScriptTailLines}
	var mu sync.Mutex
	mk := func(stream string) io.Writer {
		return &lineWriter{fn: func(line string) {
			mu.Lock()
			defer mu.Unlock()
			t.add(line)
			if req.Log != nil {
				_, _ = fmt.Fprintf(req.Log, "[%s] %s\n", stream, line)
			}
			if req.OnLine != nil {
				req.OnLine(stream, line)
			}
		}}
	}
	stdout, stderr := mk("stdout"), mk("stderr")
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	code, err := req.Sandbox.Exec(sctx, sandbox.ExecRequest{Cmd: cmd, Env: req.Env, WorkDir: req.WorkDir,
		Streams: sandbox.Streams{Stdout: stdout, Stderr: stderr}})
	flush(stdout, stderr)
	res := ScriptResult{ExitCode: code, Duration: time.Since(start)}
	switch {
	case ctx.Err() != nil:
		return res, ctx.Err()
	case errors.Is(sctx.Err(), context.DeadlineExceeded):
		res.ExitCode, res.TimedOut = ExitTimedOut, true
		note := fmt.Sprintf("fctl: the script timed out after %s and was stopped", timeout)
		t.add(note)
		if req.Log != nil {
			_, _ = fmt.Fprintln(req.Log, note)
		}
	case err != nil:
		return res, fmt.Errorf("running the script: %w", err)
	}
	res.Tail = t.String()
	return res, nil
}

// lineTail keeps the last lines of output, then trims to ScriptTailBytes.
type lineTail struct {
	lines int
	buf   []string
}

func (t *lineTail) add(line string) {
	t.buf = append(t.buf, line)
	if len(t.buf) > t.lines {
		t.buf = t.buf[len(t.buf)-t.lines:]
	}
}

func (t *lineTail) String() string {
	s := strings.Join(t.buf, "\n")
	if len(s) > ScriptTailBytes {
		s = s[len(s)-ScriptTailBytes:]
		if i := strings.IndexByte(s, '\n'); i >= 0 && i < len(s)-1 {
			s = s[i+1:]
		}
	}
	return s
}
