// Package fake is a scripted agent harness for engine tests. A Script lists
// the events to emit, the shell commands to run and the files to write in the
// workspace (through the sandbox's Exec, as a real agent would), the
// result.json to leave, and the result or failure to return.
package fake

import (
	"context"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// Type is the harness type the fake registers as by default.
const Type = harness.ClaudeCode

// File is a file the fake agent writes. Relative paths are relative to the
// session's working directory.
type File struct {
	Path    string
	Content string
}

// Script says what a session does.
type Script struct {
	Events     []harness.Event
	Commands   []string // run with sh -c in the working directory, in order, after Files
	Files      []File
	ResultJSON string // written to OutDir/result.json when non-empty
	Transcript []string
	Result     harness.Result
	// WaitErr is returned by Wait after the events and files.
	WaitErr error
	// StartErr is returned by Start.
	StartErr error
	// Block makes the session wait for its context to end, then return the
	// context's error, after emitting Events (for cancellation tests).
	Block bool
	// Started, when non-nil, is closed when the session has emitted its events.
	Started chan struct{}
}

// OutDir is where the result contract asks the agent to write result.json.
const OutDir = "/factory/out"

// Harness is the fake adapter.
type Harness struct {
	// TypeName overrides Type.
	TypeName string
	// Script is used for every session unless Scripts is set.
	Script Script
	// Scripts are used in order, one per session.
	Scripts []Script
	// Choose, when set, picks each session's script from its request
	// instead (so a restarted stage gets the same script again).
	Choose func(harness.SessionRequest) Script
	// Install is returned by Prepare.
	Install harness.Install

	mu       sync.Mutex
	requests []harness.SessionRequest
}

var _ harness.Harness = (*Harness)(nil)

// Type implements harness.Harness.
func (h *Harness) Type() string {
	if h.TypeName != "" {
		return h.TypeName
	}
	return Type
}

// Prepare implements harness.Harness.
func (h *Harness) Prepare(context.Context, sandbox.Backend, string) (harness.Install, error) {
	return h.Install, nil
}

// Requests returns every session request so far.
func (h *Harness) Requests() []harness.SessionRequest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]harness.SessionRequest(nil), h.requests...)
}

func (h *Harness) next() Script {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.Scripts) > 0 {
		s := h.Scripts[0]
		h.Scripts = h.Scripts[1:]
		return s
	}
	return h.Script
}

// Start implements harness.Harness.
func (h *Harness) Start(ctx context.Context, sb sandbox.Sandbox, req harness.SessionRequest) (harness.Session, error) {
	h.mu.Lock()
	h.requests = append(h.requests, req)
	h.mu.Unlock()
	var sc Script
	if h.Choose != nil {
		sc = h.Choose(req)
	} else {
		sc = h.next()
	}
	if sc.StartErr != nil {
		return nil, sc.StartErr
	}
	s := &session{ch: make(chan harness.Event, len(sc.Events)+1), done: make(chan struct{})}
	go s.run(ctx, sb, req, sc)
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

func (s *session) run(ctx context.Context, sb sandbox.Sandbox, req harness.SessionRequest, sc Script) {
	defer close(s.done)
	defer close(s.ch)
	for _, l := range sc.Transcript {
		if req.Transcript != nil {
			_, _ = io.WriteString(req.Transcript, l+"\n")
		}
	}
	for _, e := range sc.Events {
		select {
		case s.ch <- e:
		case <-ctx.Done():
			s.err = ctx.Err()
			return
		}
	}
	if err := s.work(ctx, sb, req, sc); err != nil {
		s.err = err
		return
	}
	if sc.Started != nil {
		close(sc.Started)
	}
	if sc.Block {
		<-ctx.Done()
		s.err = ctx.Err()
		return
	}
	s.res, s.err = sc.Result, sc.WaitErr
}

func (s *session) work(ctx context.Context, sb sandbox.Sandbox, req harness.SessionRequest, sc Script) error {
	write := func(p, content string) error {
		if !path.IsAbs(p) {
			p = path.Join(req.WorkDir, p)
		}
		code, err := sb.Exec(ctx, sandbox.ExecRequest{
			Cmd:     []string{"sh", "-c", `mkdir -p "$(dirname "$1")" && cat > "$1"`, "sh", p},
			Streams: sandbox.Streams{Stdin: strings.NewReader(content)},
		})
		if err == nil && code != 0 {
			err = fmt.Errorf("fake harness: writing %s: exit %d", p, code)
		}
		return err
	}
	for _, f := range sc.Files {
		if err := write(f.Path, f.Content); err != nil {
			return err
		}
	}
	for _, c := range sc.Commands {
		var out strings.Builder
		code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", c}, Env: req.Env, WorkDir: req.WorkDir,
			Streams: sandbox.Streams{Stdout: &out, Stderr: &out}})
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("fake harness: %q exited %d: %s", c, code, out.String())
		}
	}
	if sc.ResultJSON != "" {
		return write(OutDir+"/result.json", sc.ResultJSON)
	}
	return nil
}
