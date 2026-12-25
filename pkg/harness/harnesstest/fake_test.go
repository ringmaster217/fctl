package harnesstest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/harness/harnesstest"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	sbfake "github.com/ringmaster217/fctl/pkg/sandbox/fake"
)

const credential = "sk-ant-oat01-fake-conformance-credential-000000000000000000000000000000"

// conforming returns a fake adapter whose scripts answer the suite's
// prompts the way a real agent would.
func conforming() *fake.Harness {
	var mu sync.Mutex
	remembered := map[string]string{} // session ID -> remembered word
	n := 0
	h := &fake.Harness{}
	h.Choose = func(req harness.SessionRequest) fake.Script {
		mu.Lock()
		defer mu.Unlock()
		for k := range req.Env {
			if strings.HasPrefix(strings.ToUpper(k), "ANTHROPIC_") {
				return fake.Script{StartErr: fmt.Errorf("worker variable %s would override the harness's sign-in", k)}
			}
		}
		if req.Credential != credential {
			return fake.Script{Transcript: []string{`{"type":"error","error":"authentication_failed"}`},
				WaitErr: fmt.Errorf("%w: the fake rejects this credential", harness.ErrAuth)}
		}
		word := ""
		if req.ResumeID != "" {
			w, ok := remembered[req.ResumeID]
			if !ok {
				return fake.Script{WaitErr: fmt.Errorf("%w: no session %s", harness.ErrResumeFailed, req.ResumeID)}
			}
			word = w
		}
		n++
		id := fmt.Sprintf("fake-session-%d", n)
		remembered[id] = word
		sc := fake.Script{}
		reply := "hello"
		var tool *harness.ToolCall
		switch req.Prompt {
		case harnesstest.PromptResult:
			sc.Files = []fake.File{{Path: "result.json", Content: `{"word":"` + harnesstest.ResultWord + `"}`}}
			tool = &harness.ToolCall{ID: "t1", Name: "Write", Input: "result.json"}
			reply = "done"
		case harnesstest.PromptRemember:
			remembered[id] = harnesstest.ResumeWord
			reply = "ok"
		case harnesstest.PromptRecall:
			reply = word
		case harnesstest.PromptMCP:
			for _, s := range req.MCPServers {
				if s.Name == harnesstest.MCPName {
					reply = s.Env[harnesstest.MCPWordEnv]
				}
			}
			tool = &harness.ToolCall{ID: "t1", Name: "mcp__" + harnesstest.MCPName + "__" + harnesstest.MCPTool}
		case harnesstest.PromptSkill:
			for _, s := range req.Skills {
				for _, f := range s.Files {
					if s.Name == harnesstest.SkillName && f.Path == harnesstest.SkillFile {
						reply = strings.TrimSpace(string(f.Data))
					}
				}
			}
		case harnesstest.PromptCancel:
			sc.Commands = []string{harnesstest.CancelSleep}
			tool = &harness.ToolCall{ID: "t1", Name: "Bash", Input: harnesstest.CancelSleep}
			reply = "done"
		case harnesstest.PromptAPIKey:
			sc.Commands = []string{`printf '%s' "${ANTHROPIC_API_KEY:-unset}" > ` + harnesstest.APIKeyFile}
			reply = "done"
		}
		usage := events.Usage{InputTokens: 10, OutputTokens: 2}
		sc.Events = append(sc.Events, harness.Event{Kind: harness.EventInit, SessionID: id})
		if tool != nil {
			sc.Events = append(sc.Events, harness.Event{Kind: harness.EventToolStarted, Tool: *tool})
		}
		sc.Events = append(sc.Events,
			harness.Event{Kind: harness.EventMessage, Role: "assistant", Text: reply},
			harness.Event{Kind: harness.EventUsage, Usage: usage, Turns: 1})
		line, _ := json.Marshal(map[string]string{"type": "result", "session_id": id, "result": reply})
		sc.Transcript = []string{`{"type":"system","subtype":"init","session_id":"` + id + `"}`, string(line)}
		sc.Result = harness.Result{FinalMessage: reply, SessionID: id, Turns: 1, Usage: usage}
		return sc
	}
	return h
}

func fakeConfig(t *testing.T, h harness.Harness) harnesstest.Config {
	d, _ := harness.Builtin.Describe(harness.ClaudeCode)
	b := sbfake.New(t.TempDir())
	return harnesstest.Config{
		Harness:    h,
		Descriptor: d,
		Sandbox:    harnesstest.BackendSandbox(b, "fake-image", harness.Install{}, d.PlatformHosts),
		WorkDir:    harnesstest.Workspace,
		Credential: credential,
		Timeout:    30 * time.Second,
	}
}

func TestFakeConformance(t *testing.T) {
	harnesstest.Run(t, fakeConfig(t, conforming()))
}

// probe is a harnesstest.T that records failures instead of failing the
// test, so a scenario can be run against a broken adapter.
type probe struct {
	mu       sync.Mutex
	failed   bool
	skipped  bool
	msgs     []string
	cleanups []func()
}

func (p *probe) Helper() {}
func (p *probe) Logf(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.msgs = append(p.msgs, fmt.Sprintf(format, args...))
}

func (p *probe) Errorf(format string, args ...any) {
	p.Logf(format, args...)
	p.mu.Lock()
	p.failed = true
	p.mu.Unlock()
}

func (p *probe) Fatalf(format string, args ...any) {
	p.Errorf(format, args...)
	runtime.Goexit()
}

func (p *probe) Skipf(format string, args ...any) {
	p.Logf(format, args...)
	p.mu.Lock()
	p.skipped = true
	p.mu.Unlock()
	runtime.Goexit()
}

func (p *probe) Cleanup(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cleanups = append(p.cleanups, f)
}

// runScenario runs the named scenario against c and returns how it went.
func runScenario(t *testing.T, name string, c harnesstest.Config) *probe {
	t.Helper()
	for _, s := range harnesstest.Scenarios() {
		if s.Name != name {
			continue
		}
		p := &probe{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				for i := len(p.cleanups) - 1; i >= 0; i-- {
					p.cleanups[i]()
				}
			}()
			s.Run(p, c)
		}()
		<-done
		return p
	}
	t.Fatalf("no scenario %q", name)
	return nil
}

// broken wraps an adapter and rewrites each session.
type broken struct {
	harness.Harness
	wrap func(harness.SessionRequest, harness.Session) harness.Session
}

func (b broken) Start(ctx context.Context, sb sandbox.Sandbox, req harness.SessionRequest) (harness.Session, error) {
	s, err := b.Harness.Start(ctx, sb, req)
	if err != nil {
		return nil, err
	}
	return b.wrap(req, s), nil
}

// lateSession lets Wait return first and delivers the events afterwards.
type lateSession struct {
	inner harness.Session
	ch    chan harness.Event
	ready chan struct{}
}

func late(_ harness.SessionRequest, inner harness.Session) harness.Session {
	s := &lateSession{inner: inner, ch: make(chan harness.Event), ready: make(chan struct{})}
	go func() {
		var buf []harness.Event
		for e := range inner.Events() {
			buf = append(buf, e)
		}
		close(s.ready)
		time.Sleep(50 * time.Millisecond)
		for _, e := range buf {
			s.ch <- e
		}
		close(s.ch)
	}()
	return s
}

func (s *lateSession) Events() <-chan harness.Event { return s.ch }
func (s *lateSession) Wait() (harness.Result, error) {
	<-s.ready
	return s.inner.Wait()
}

// mapSession rewrites each event into zero or more.
type mapSession struct {
	inner harness.Session
	ch    chan harness.Event
	done  chan struct{}
}

func mapped(f func(harness.SessionRequest, harness.Event) []harness.Event) func(harness.SessionRequest, harness.Session) harness.Session {
	return func(req harness.SessionRequest, inner harness.Session) harness.Session {
		s := &mapSession{inner: inner, ch: make(chan harness.Event), done: make(chan struct{})}
		go func() {
			defer close(s.done)
			for e := range inner.Events() {
				for _, o := range f(req, e) {
					s.ch <- o
				}
			}
			close(s.ch)
		}()
		return s
	}
}

func (s *mapSession) Events() <-chan harness.Event { return s.ch }
func (s *mapSession) Wait() (harness.Result, error) {
	<-s.done
	return s.inner.Wait()
}

// TestBrokenFakes checks that the suite catches the faults it exists for.
func TestBrokenFakes(t *testing.T) {
	cases := []struct {
		name     string
		wrap     func(harness.SessionRequest, harness.Session) harness.Session
		scenario string
		want     string
	}{
		{"events after Wait", late, "session", "Wait returned before Events was closed"},
		{"missing session ID", mapped(func(_ harness.SessionRequest, e harness.Event) []harness.Event {
			if e.Kind == harness.EventInit {
				e.SessionID = ""
			}
			return []harness.Event{e}
		}), "session", "the init event has no session ID"},
		{"leaked credential", mapped(func(req harness.SessionRequest, e harness.Event) []harness.Event {
			if e.Kind == harness.EventInit {
				return []harness.Event{e, {Kind: harness.EventMessage, Role: "system", Text: "signed in with " + req.Credential}}
			}
			return []harness.Event{e}
		}), "credential-hygiene", "the credential appears in the events"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := runScenario(t, tc.scenario, fakeConfig(t, broken{Harness: conforming(), wrap: tc.wrap}))
			if !p.failed {
				t.Fatalf("scenario %s passed against a broken adapter", tc.scenario)
			}
			if !strings.Contains(strings.Join(p.msgs, "\n"), tc.want) {
				t.Errorf("failures = %q, want one containing %q", p.msgs, tc.want)
			}
		})
	}
}

// TestUnsupportedGuard checks the registry's guard directly: a request that
// needs a capability the descriptor lacks fails with ErrUnsupported.
func TestUnsupportedGuard(t *testing.T) {
	reg := harness.NewRegistry()
	reg.Declare(harness.Descriptor{Type: "limited", Capabilities: harness.Capabilities{Resume: true}})
	if err := reg.Register(&fake.Harness{TypeName: "limited"}); err != nil {
		t.Fatal(err)
	}
	h, err := reg.Lookup("limited")
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.Start(context.Background(), nil, harness.SessionRequest{Skills: []harness.SkillDir{{Name: "x"}}, Reasoning: "high"})
	if !errors.Is(err, harness.ErrUnsupported) || !strings.Contains(err.Error(), "skills, reasoning levels") {
		t.Fatalf("err = %v", err)
	}
	s, err := h.Start(context.Background(), nil, harness.SessionRequest{ResumeID: "abc"})
	if err != nil {
		t.Fatalf("a claimed capability was refused: %v", err)
	}
	for range s.Events() {
	}
}
