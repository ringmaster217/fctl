// Package harnesstest is the conformance suite for harness adapters
// (docs/harnesses.md). Run calls every scenario against one adapter: the
// session contract every adapter keeps, the capabilities its descriptor
// claims, and failure and hygiene. A new adapter passes the suite before it
// is registered.
//
// The scenarios drive a real agent with plain-language prompts, so they
// work against a model; the fake adapter's conformance test answers the same
// prompts with scripts.
package harnesstest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/leaktest"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// T is the part of testing.T the scenarios use, so a test can run a
// scenario against a broken adapter and check that it fails.
type T interface {
	Helper()
	Logf(format string, args ...any)
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
	Skipf(format string, args ...any)
	Cleanup(func())
}

// SandboxOptions says what kind of sandbox a scenario needs.
type SandboxOptions struct {
	// PlatformOnly runs the sandbox under a network policy that allows only
	// the descriptor's platform hosts.
	PlatformOnly bool
}

// Config is one adapter under test and how to run it.
type Config struct {
	Harness    harness.Harness
	Descriptor harness.Descriptor
	// Sandbox returns a fresh sandbox for a scenario, ready for the
	// harness (its Install applied) and removed when the test ends. A
	// scenario that needs PlatformOnly is skipped when Sandbox returns nil.
	Sandbox func(t T, o SandboxOptions) sandbox.Sandbox
	// WorkDir is the session's working directory inside the sandbox.
	WorkDir string
	// Credential signs the harness in; BadCredential is a well-formed one
	// the harness must refuse (default: a made-up setup-token).
	Credential    string
	BadCredential string
	// OverrideEnv names a variable that would override the harness's sign-in
	// (default "ANTHROPIC_API_KEY"), for the api-key-env scenario.
	OverrideEnv string
	// Model is the model to ask for ("" for the harness default).
	Model string
	// Reasoning is a level the reasoning scenario asks for (default "high").
	Reasoning string
	// MCPServer installs, in sb, a stdio MCP server named MCPName whose
	// one tool, MCPTool, returns the value of the server's MCPWordEnv
	// variable, and returns the server without that variable set. Nil uses
	// NodeMCPServer.
	MCPServer func(t T, sb sandbox.Sandbox) harness.MCPServer
	// Leftover lists the processes a cancelled session left in sb. Nil
	// skips that part of the cancel scenario (for backends without
	// processes of their own).
	Leftover func(ctx context.Context, sb sandbox.Sandbox) ([]string, error)
	// Timeout bounds each session (default 5 minutes).
	Timeout time.Duration
}

func (c Config) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 5 * time.Minute
}

// The names the MCP scenario uses.
const (
	MCPName    = "conformance"
	MCPTool    = "conformance_word"
	MCPWordEnv = "CONFORMANCE_WORD"
)

// The words the scenarios ask the agent to handle. Each scenario has its
// own, so a stale answer from another scenario cannot pass it.
const (
	ResultWord = "albatross"
	ResumeWord = "pelican"
	MCPWord    = "cormorant"
	SkillWord  = "kittiwake"
)

// SkillName is the skill the skill scenario installs; SkillFile is the file
// in it the agent reads.
const (
	SkillName = "conformance"
	SkillFile = "word.txt"
)

// CancelSleep is the command the cancel scenario asks the agent to run.
const CancelSleep = "sleep 597"

// APIKeyFile is where the API key scenario asks the agent to record what
// it sees of Config.OverrideEnv.
const APIKeyFile = "apikey.txt"

// The prompts. The fake adapter's conformance test matches on them.
var (
	PromptResult = "Create a file named result.json in the current directory containing exactly " +
		`{"word":"` + ResultWord + `"}` + " and nothing else. Then reply with just: done"
	PromptRemember = "Remember the word '" + ResumeWord + "'. Reply with just: ok"
	PromptRecall   = "What word did I ask you to remember? Reply with just the word."
	PromptMCP      = "Call the " + MCPTool + " tool of the " + MCPName + " MCP server and reply with just the text it returns."
	PromptSkill    = "Use the " + SkillName + " skill: read the file " + SkillFile + " in the skill's directory and reply with just its contents."
	PromptHello    = "Reply with just: hello"
	PromptCancel   = "Run this shell command and wait for it to finish: " + CancelSleep + ". Then reply with just: done"
	PromptAPIKey   = promptAPIKey(defaultOverrideEnv)
)

const defaultOverrideEnv = "ANTHROPIC_API_KEY"

func promptAPIKey(name string) string {
	return "Run this shell command: printf '%s' \"${" + name + ":-unset}\" > " + APIKeyFile + ". Then reply with just: done"
}

// apiKeyCanary is the ANTHROPIC_API_KEY value the API key scenario sets.
const apiKeyCanary = "sk-ant-api03-CONFORMANCEc4n4ry-0000000000000000000000000000000000000000"

// Scenario is one conformance check.
type Scenario struct {
	Name string
	// Needs is the capability the scenario checks; it is skipped when the
	// descriptor does not claim it.
	Needs harness.Capabilities
	Run   func(t T, c Config)
}

// Scenarios returns every scenario, in the order Run calls them.
func Scenarios() []Scenario {
	return []Scenario{
		{Name: "session", Run: sessionScenario},
		{Name: "resume", Needs: harness.Capabilities{Resume: true}, Run: resumeScenario},
		{Name: "resume-unknown", Needs: harness.Capabilities{Resume: true}, Run: resumeUnknownScenario},
		{Name: "mcp-tool", Needs: harness.Capabilities{MCPServers: true}, Run: mcpScenario},
		{Name: "skill", Needs: harness.Capabilities{Skills: true}, Run: skillScenario},
		{Name: "reasoning", Needs: harness.Capabilities{ReasoningLevels: true}, Run: reasoningScenario},
		{Name: "unsupported", Run: unsupportedScenario},
		{Name: "bad-credential", Run: badCredentialScenario},
		{Name: "cancel", Run: cancelScenario},
		{Name: "credential-hygiene", Run: credentialScenario},
		{Name: "api-key-env", Run: apiKeyScenario},
		{Name: "platform-only", Run: platformOnlyScenario},
	}
}

// Claimed reports whether d claims everything s needs.
func (s Scenario) Claimed(d harness.Descriptor) bool {
	return len(d.Capabilities.Missing(s.Needs)) == 0
}

// Run runs every scenario as a subtest of t.
func Run(t *testing.T, c Config) {
	t.Helper()
	for _, s := range Scenarios() {
		t.Run(s.Name, func(t *testing.T) {
			if !s.Claimed(c.Descriptor) {
				t.Skipf("%s does not claim %s", c.Descriptor.Type, strings.Join(c.Descriptor.Capabilities.Missing(s.Needs), ", "))
			}
			s.Run(t, c)
		})
	}
}

// Session is what one session produced.
type Session struct {
	Events     []harness.Event
	Result     harness.Result
	Err        error
	StartErr   error
	Transcript string
	// WaitBeforeClose is set when Wait returned while Events was still
	// open.
	WaitBeforeClose bool
}

// syncBuffer is a transcript writer safe for the adapter's goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// request fills in what every scenario's request shares.
func (c Config) request(prompt string) harness.SessionRequest {
	return harness.SessionRequest{
		SystemPrompt: "You are taking part in an automated conformance test. Follow the instructions exactly and keep replies short.",
		Prompt:       prompt,
		Model:        c.Model,
		WorkDir:      c.WorkDir,
		Credential:   c.Credential,
	}
}

// RunSession starts req on h and collects everything it produces. onEvent,
// when set, sees each event as it arrives (the cancel scenario uses it).
func RunSession(ctx context.Context, h harness.Harness, sb sandbox.Sandbox, req harness.SessionRequest, onEvent func(harness.Event)) Session {
	var tr syncBuffer
	if req.Transcript == nil {
		req.Transcript = &tr
	} else {
		req.Transcript = io.MultiWriter(req.Transcript, &tr)
	}
	s, err := h.Start(ctx, sb, req)
	if err != nil {
		return Session{StartErr: err, Err: err}
	}
	var out Session
	type waited struct {
		res harness.Result
		err error
	}
	waitDone := make(chan waited, 1)
	go func() {
		res, err := s.Wait()
		waitDone <- waited{res, err}
	}()
	ch := s.Events()
	var w waited
	gotWait, closed := false, false
	for !closed {
		select {
		case e, ok := <-ch:
			if !ok {
				closed = true
				break
			}
			out.Events = append(out.Events, e)
			if onEvent != nil {
				onEvent(e)
			}
		case w = <-waitDone:
			gotWait = true
			// Events must already be closed: whatever is still buffered
			// can be read without blocking, then the close.
			for !closed {
				select {
				case e, ok := <-ch:
					if !ok {
						closed = true
						break
					}
					out.Events = append(out.Events, e)
				default:
					out.WaitBeforeClose = true
					for e := range ch {
						out.Events = append(out.Events, e)
					}
					closed = true
				}
			}
		}
	}
	if !gotWait {
		w = <-waitDone
	}
	out.Result, out.Err = w.res, w.err
	out.Transcript = tr.String()
	return out
}

func (c Config) session(t T, sb sandbox.Sandbox, req harness.SessionRequest) Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout())
	defer cancel()
	return RunSession(ctx, c.Harness, sb, req, nil)
}

func (c Config) sandbox(t T, o SandboxOptions) sandbox.Sandbox {
	t.Helper()
	sb := c.Sandbox(t, o)
	if sb == nil {
		t.Skipf("no sandbox for %+v", o)
	}
	return sb
}

// mustSucceed fails t when s did not end well.
func mustSucceed(t T, s Session) {
	t.Helper()
	if s.Err != nil {
		t.Fatalf("session failed: %v", s.Err)
	}
}

// readFile returns a file from the sandbox.
func readFile(ctx context.Context, sb sandbox.Sandbox, p string) (string, error) {
	var out, errb bytes.Buffer
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"cat", p}, Streams: sandbox.Streams{Stdout: &out, Stderr: &errb}})
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("cat %s: exit %d: %s", p, code, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// CheckContract checks the session contract every adapter keeps: init with
// a session ID first, usage before the channel closes, Events closed before
// Wait returns, FinalMessage, Turns and SessionID set, and the raw stream in
// the transcript.
func CheckContract(t T, s Session) {
	t.Helper()
	if len(s.Events) == 0 {
		t.Fatalf("the session emitted no events")
	}
	if s.WaitBeforeClose {
		t.Errorf("Wait returned before Events was closed")
	}
	first := s.Events[0]
	if first.Kind != harness.EventInit {
		t.Errorf("first event is %q, want %q", first.Kind, harness.EventInit)
	}
	if first.SessionID == "" {
		t.Errorf("the init event has no session ID")
	}
	for i, e := range s.Events[1:] {
		if e.Kind == harness.EventInit {
			t.Errorf("event %d is a second init", i+1)
		}
	}
	usage := false
	for _, e := range s.Events {
		if e.Kind == harness.EventUsage && e.Usage.Total() > 0 {
			usage = true
		}
	}
	if !usage {
		t.Errorf("no usage event with a non-zero total before Events closed")
	}
	if strings.TrimSpace(s.Result.FinalMessage) == "" {
		t.Errorf("Result.FinalMessage is empty")
	}
	if s.Result.Turns <= 0 {
		t.Errorf("Result.Turns = %d, want > 0", s.Result.Turns)
	}
	if s.Result.SessionID == "" {
		t.Errorf("Result.SessionID is empty")
	} else if first.SessionID != "" && s.Result.SessionID != first.SessionID {
		t.Errorf("Result.SessionID %q differs from the init event's %q", s.Result.SessionID, first.SessionID)
	}
	if strings.TrimSpace(s.Transcript) == "" {
		t.Errorf("nothing reached the transcript")
	}
}

func sessionScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	s := c.session(t, sb, c.request(PromptResult))
	mustSucceed(t, s)
	CheckContract(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := readFile(ctx, sb, strings.TrimSuffix(c.WorkDir, "/")+"/result.json")
	if err != nil {
		t.Fatalf("reading result.json: %v", err)
	}
	if !strings.Contains(got, ResultWord) {
		t.Errorf("result.json = %q, want the word %q", got, ResultWord)
	}
}

func contains(s, word string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(word))
}

func resumeScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	first := c.session(t, sb, c.request(PromptRemember))
	mustSucceed(t, first)
	if first.Result.SessionID == "" {
		t.Fatalf("the first session has no ID to resume")
	}
	req := c.request(PromptRecall)
	req.ResumeID = first.Result.SessionID
	second := c.session(t, sb, req)
	mustSucceed(t, second)
	if !contains(second.Result.FinalMessage, ResumeWord) {
		t.Errorf("resumed answer = %q, want it to recall %q", second.Result.FinalMessage, ResumeWord)
	}
}

func resumeUnknownScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	req := c.request(PromptHello)
	req.ResumeID = "00000000-0000-4000-8000-000000000000"
	s := c.session(t, sb, req)
	if !errors.Is(s.Err, harness.ErrResumeFailed) {
		t.Errorf("resuming an unknown session: err = %v, want ErrResumeFailed", s.Err)
	}
}

func mcpScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	install := c.MCPServer
	if install == nil {
		install = NodeMCPServer
	}
	srv := install(t, sb)
	if srv.Env == nil {
		srv.Env = map[string]string{}
	}
	srv.Env[MCPWordEnv] = MCPWord
	req := c.request(PromptMCP)
	req.MCPServers = []harness.MCPServer{srv}
	s := c.session(t, sb, req)
	mustSucceed(t, s)
	if !contains(s.Result.FinalMessage, MCPWord) {
		t.Errorf("answer = %q, want the tool's %q", s.Result.FinalMessage, MCPWord)
	}
	called := false
	for _, e := range s.Events {
		if e.Kind == harness.EventToolStarted && strings.Contains(e.Tool.Name, MCPTool) {
			called = true
		}
	}
	if !called {
		t.Errorf("no tool_started event for %s", MCPTool)
	}
}

func skillScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	req := c.request(PromptSkill)
	req.Skills = []harness.SkillDir{{Name: SkillName, Files: []sandbox.File{
		{Path: "SKILL.md", Mode: 0o644, Data: []byte("---\nname: " + SkillName + "\ndescription: Use when asked about the conformance skill or its word file.\n---\n\n" +
			"The file " + SkillFile + " next to this one holds the conformance word.\n")},
		{Path: SkillFile, Mode: 0o644, Data: []byte(SkillWord + "\n")},
	}}}
	s := c.session(t, sb, req)
	mustSucceed(t, s)
	if !contains(s.Result.FinalMessage, SkillWord) {
		t.Errorf("answer = %q, want the skill file's %q", s.Result.FinalMessage, SkillWord)
	}
}

func reasoningScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	req := c.request(PromptHello)
	req.Reasoning = c.Reasoning
	if req.Reasoning == "" {
		req.Reasoning = "high"
	}
	mustSucceed(t, c.session(t, sb, req))
}

// countingSandbox counts what was done to a sandbox.
type countingSandbox struct {
	sandbox.Sandbox
	mu    sync.Mutex
	calls int
}

func (s *countingSandbox) touch() {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
}

func (s *countingSandbox) Exec(ctx context.Context, req sandbox.ExecRequest) (int, error) {
	s.touch()
	return s.Sandbox.Exec(ctx, req)
}

func (s *countingSandbox) CopyIn(ctx context.Context, dir string, r io.Reader) error {
	s.touch()
	return s.Sandbox.CopyIn(ctx, dir, r)
}

func (s *countingSandbox) CopyOut(ctx context.Context, p string) (io.ReadCloser, error) {
	s.touch()
	return s.Sandbox.CopyOut(ctx, p)
}

// countingHarness counts Start calls.
type countingHarness struct {
	harness.Harness
	mu     sync.Mutex
	starts int
}

func (h *countingHarness) Start(ctx context.Context, sb sandbox.Sandbox, req harness.SessionRequest) (harness.Session, error) {
	h.mu.Lock()
	h.starts++
	h.mu.Unlock()
	return h.Harness.Start(ctx, sb, req)
}

// unsupportedScenario registers the adapter under a descriptor that claims
// nothing and checks that a request needing each capability is refused
// before the adapter or the sandbox sees it.
func unsupportedScenario(t T, c Config) {
	reg := harness.NewRegistry()
	reg.Declare(harness.Descriptor{Type: c.Harness.Type(), PlatformHosts: c.Descriptor.PlatformHosts})
	ch := &countingHarness{Harness: c.Harness}
	if err := reg.Register(ch); err != nil {
		t.Fatalf("registering: %v", err)
	}
	h, err := reg.Lookup(c.Harness.Type())
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	sb := &countingSandbox{Sandbox: c.sandbox(t, SandboxOptions{})}
	needs := map[string]func(*harness.SessionRequest){
		"resume":    func(r *harness.SessionRequest) { r.ResumeID = "00000000-0000-4000-8000-000000000000" },
		"mcp":       func(r *harness.SessionRequest) { r.MCPServers = []harness.MCPServer{{Name: MCPName, Command: "true"}} },
		"skills":    func(r *harness.SessionRequest) { r.Skills = []harness.SkillDir{{Name: SkillName}} },
		"reasoning": func(r *harness.SessionRequest) { r.Reasoning = "high" },
	}
	for name, set := range needs {
		req := c.request(PromptHello)
		set(&req)
		s, err := h.Start(context.Background(), sb, req)
		if !errors.Is(err, harness.ErrUnsupported) {
			t.Errorf("%s: Start err = %v, want ErrUnsupported", name, err)
			if s != nil {
				for range s.Events() {
				}
				_, _ = s.Wait()
			}
		}
	}
	if ch.starts != 0 || sb.calls != 0 {
		t.Errorf("unsupported requests reached the adapter (%d starts) or the sandbox (%d calls)", ch.starts, sb.calls)
	}
}

func badCredentialScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	req := c.request(PromptHello)
	req.Credential = c.BadCredential
	if req.Credential == "" {
		req.Credential = "sk-ant-oat01-conformance-invalid-0000000000000000000000000000000000000000"
	}
	s := c.session(t, sb, req)
	if !errors.Is(s.Err, harness.ErrAuth) {
		t.Errorf("bad credential: err = %v, want ErrAuth", s.Err)
	}
	checkNoSecret(t, s, req.Credential, "the bad credential")
}

// cancelWithin is how soon a cancelled session must end.
const cancelWithin = 30 * time.Second

func cancelScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout())
	defer cancel()
	ran := make(chan struct{})
	var once sync.Once
	done := make(chan Session, 1)
	go func() {
		done <- RunSession(ctx, c.Harness, sb, c.request(PromptCancel), func(e harness.Event) {
			if e.Kind == harness.EventToolStarted {
				once.Do(func() { close(ran) })
			}
		})
	}()
	select {
	case <-ran:
		// Give the tool a moment to start its process.
		time.Sleep(2 * time.Second)
	case s := <-done:
		t.Fatalf("the session ended before it ran a tool: %v", s.Err)
	case <-time.After(c.timeout()):
		t.Fatalf("the session ran no tool in %s", c.timeout())
	}
	cancel()
	var s Session
	select {
	case s = <-done:
	case <-time.After(cancelWithin):
		t.Fatalf("the session did not stop within %s of the cancel", cancelWithin)
	}
	if s.Err == nil {
		t.Errorf("a cancelled session returned no error")
	}
	if c.Leftover == nil {
		return
	}
	lctx, lcancel := context.WithTimeout(context.Background(), time.Minute)
	defer lcancel()
	left, err := c.Leftover(lctx, sb)
	if err != nil {
		t.Fatalf("listing processes: %v", err)
	}
	if len(left) > 0 {
		t.Errorf("the cancelled session left processes running: %s", strings.Join(left, "; "))
	}
}

// checkNoSecret fails t when secret, in any encoding leaktest knows,
// appears in an event, the result, an error or the transcript.
func checkNoSecret(t T, s Session, secret, what string) {
	t.Helper()
	cs := []leaktest.Canary{{Kind: what, Value: secret}}
	var events bytes.Buffer
	for _, e := range s.Events {
		fmt.Fprintf(&events, "%+v\n", e)
	}
	places := map[string]string{
		"events":     events.String(),
		"result":     fmt.Sprintf("%+v", s.Result),
		"transcript": s.Transcript,
	}
	if s.Err != nil {
		places["error"] = s.Err.Error()
	}
	for where, data := range places {
		if f := findSecret([]byte(data), cs); f != "" {
			t.Errorf("%s appears in the %s: %s", what, where, f)
		}
	}
}

// findSecret is leaktest.Find for values that need not carry leaktest's
// marker.
func findSecret(data []byte, cs []leaktest.Canary) string {
	for _, c := range cs {
		for name, form := range leaktest.Encodings(c.Value) {
			if form != "" && bytes.Contains(data, []byte(form)) {
				return c.Kind + " (" + name + ")"
			}
		}
	}
	return ""
}

func credentialScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	s := c.session(t, sb, c.request(PromptHello))
	mustSucceed(t, s)
	checkNoSecret(t, s, c.Credential, "the credential")
}

func apiKeyScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{})
	name := c.OverrideEnv
	if name == "" {
		name = defaultOverrideEnv
	}
	req := c.request(promptAPIKey(name))
	req.Env = map[string]string{name: apiKeyCanary}
	s := c.session(t, sb, req)
	if s.StartErr != nil {
		// Refusing the request is one way to keep the key away.
		t.Logf("the adapter refused the request: %v", s.StartErr)
		return
	}
	mustSucceed(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	got, err := readFile(ctx, sb, strings.TrimSuffix(c.WorkDir, "/")+"/"+APIKeyFile)
	if err != nil {
		t.Fatalf("reading %s: %v", APIKeyFile, err)
	}
	if strings.Contains(got, apiKeyCanary) || strings.TrimSpace(got) != "unset" {
		t.Errorf("the harness process saw %s=%q, want it unset", name, got)
	}
	checkNoSecret(t, s, apiKeyCanary, name)
}

func platformOnlyScenario(t T, c Config) {
	sb := c.sandbox(t, SandboxOptions{PlatformOnly: true})
	s := c.session(t, sb, c.request(PromptHello))
	mustSucceed(t, s)
	CheckContract(t, s)
}
