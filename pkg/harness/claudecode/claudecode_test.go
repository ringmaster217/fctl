package claudecode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

func recording(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", Version, name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// replayBox is a sandbox whose Exec writes a recording to stdout.
type replayBox struct {
	mu     sync.Mutex
	stream []byte
	code   int
	stderr string
	req    sandbox.ExecRequest
	stdin  string
	copied []sandbox.File
}

func (b *replayBox) ID() string { return "replay" }

func (b *replayBox) Exec(_ context.Context, req sandbox.ExecRequest) (int, error) {
	in, _ := io.ReadAll(req.Stdin)
	b.mu.Lock()
	b.req, b.stdin = req, string(in)
	b.mu.Unlock()
	_, _ = req.Stdout.Write(b.stream)
	_, _ = io.WriteString(req.Stderr, b.stderr)
	return b.code, nil
}

func (b *replayBox) CopyIn(_ context.Context, dir string, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	for _, f := range []string{"system-prompt.md", "mcp.json"} {
		p := strings.TrimPrefix(fctlDir, sandbox.Home+"/") + "/" + f
		got, err := sandbox.ReadTarFile(io.NopCloser(bytes.NewReader(data)), p, 1<<20)
		if err != nil {
			return err
		}
		b.copied = append(b.copied, sandbox.File{Path: dir + "/" + p, Data: got})
	}
	return nil
}

func (b *replayBox) CopyOut(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not supported")
}
func (b *replayBox) Remove(context.Context) error { return nil }

func run(t *testing.T, box *replayBox, req harness.SessionRequest) ([]harness.Event, harness.Result, error) {
	t.Helper()
	if req.Credential == "" {
		req.Credential = "sk-ant-oat01-test"
	}
	s, err := New().Start(context.Background(), box, req)
	if err != nil {
		t.Fatal(err)
	}
	var evs []harness.Event
	for e := range s.Events() {
		evs = append(evs, e)
	}
	res, err := s.Wait()
	return evs, res, err
}

func kinds(evs []harness.Event) []harness.EventKind {
	var out []harness.EventKind
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

func TestPlain(t *testing.T) {
	box := &replayBox{stream: recording(t, "plain")}
	var tr bytes.Buffer
	evs, res, err := run(t, box, harness.SessionRequest{Prompt: "say ok", SystemPrompt: "be brief", WorkDir: "/workspace/widget", Transcript: &tr})
	if err != nil {
		t.Fatal(err)
	}
	if res.FinalMessage != "ok" || res.Turns != 1 || res.IsError || res.SessionID != "0ec68f4d-464c-4e81-b32c-03560163504c" {
		t.Fatalf("result = %+v", res)
	}
	if res.Usage.CostUSD == 0 || res.Usage.OutputTokens != 4 {
		t.Fatalf("usage = %+v", res.Usage)
	}
	want := []harness.EventKind{harness.EventInit, harness.EventMessage, harness.EventUsage, harness.EventUsage}
	if !slices.Equal(kinds(evs), want) {
		t.Fatalf("events = %v, want %v", kinds(evs), want)
	}
	if evs[1].Text != "ok" || evs[1].Role != "assistant" {
		t.Fatalf("message = %+v", evs[1])
	}
	if tr.String() != string(recording(t, "plain")) {
		t.Fatal("transcript is not the raw stream")
	}
	if box.stdin != "say ok" || box.req.WorkDir != "/workspace/widget" {
		t.Fatalf("stdin %q workdir %q", box.stdin, box.req.WorkDir)
	}
	if box.req.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "sk-ant-oat01-test" || box.req.Env["CLAUDE_CONFIG_DIR"] != ConfigDir {
		t.Fatalf("env = %v", box.req.Env)
	}
	if len(box.copied) != 2 || string(box.copied[0].Data) != "be brief" {
		t.Fatalf("copied = %+v", box.copied)
	}
}

func TestTools(t *testing.T) {
	evs, res, err := run(t, &replayBox{stream: recording(t, "tools")}, harness.SessionRequest{Prompt: "count"})
	if err != nil {
		t.Fatal(err)
	}
	if res.FinalMessage != "2" || res.Turns != 2 {
		t.Fatalf("result = %+v", res)
	}
	var started, finished *harness.Event
	for i := range evs {
		switch evs[i].Kind {
		case harness.EventToolStarted:
			started = &evs[i]
		case harness.EventToolFinished:
			finished = &evs[i]
		}
	}
	if started == nil || started.Tool.Name != "Bash" || started.Tool.Input != "ls" {
		t.Fatalf("started = %+v", started)
	}
	if finished == nil || finished.Tool.Name != "Bash" || finished.Tool.ID != started.Tool.ID || finished.Tool.Output != "one.txt\ntwo.txt" || finished.Tool.IsError {
		t.Fatalf("finished = %+v", finished)
	}
	// Usage events carry a running total across API messages.
	var last harness.Event
	for _, e := range evs {
		if e.Kind == harness.EventUsage && e.Turns == 2 && e.Usage.CostUSD == 0 {
			last = e
		}
	}
	if last.Usage.OutputTokens != 23 {
		t.Fatalf("running usage = %+v", last.Usage)
	}
}

func TestMaxTurns(t *testing.T) {
	_, res, err := run(t, &replayBox{stream: recording(t, "error"), code: 1}, harness.SessionRequest{Prompt: "x"})
	if !errors.Is(err, harness.ErrFailed) || !strings.Contains(err.Error(), "Reached maximum number of turns") {
		t.Fatalf("err = %v", err)
	}
	if !res.IsError || res.Turns != 2 || res.FinalMessage != "" {
		t.Fatalf("result = %+v", res)
	}
}

func TestAuth(t *testing.T) {
	_, _, err := run(t, &replayBox{stream: recording(t, "auth"), code: 1}, harness.SessionRequest{Prompt: "x"})
	if !errors.Is(err, harness.ErrAuth) || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
}

func TestResumeNotFound(t *testing.T) {
	box := &replayBox{stream: recording(t, "resume-not-found"), code: 1,
		stderr: "No conversation found with session ID: 00000000-0000-4000-8000-000000000000\n"}
	_, res, err := run(t, box, harness.SessionRequest{Prompt: "x", ResumeID: "00000000-0000-4000-8000-000000000000"})
	if !errors.Is(err, harness.ErrResumeFailed) || errors.Is(err, harness.ErrFailed) || !strings.Contains(err.Error(), "No conversation found") {
		t.Fatalf("err = %v", err)
	}
	if res.Turns != 0 || res.Usage.Total() != 0 {
		t.Fatalf("result = %+v", res)
	}
	if !slices.Contains(box.req.Cmd, "--resume") {
		t.Fatalf("args %q", box.req.Cmd)
	}
}

func TestRateLimited(t *testing.T) {
	stream := `{"type":"system","subtype":"init","session_id":"s1"}
{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}
{"type":"result","subtype":"success","is_error":true,"num_turns":1,"result":"limit reached","session_id":"s1","api_error_status":429}
`
	_, _, err := run(t, &replayBox{stream: []byte(stream), code: 1}, harness.SessionRequest{})
	if !errors.Is(err, harness.ErrRateLimit) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoResult(t *testing.T) {
	stream := `{"type":"system","subtype":"init","session_id":"s1"}
not json at all
{"type":"brand_new_type","x":1}
{"type":"assistant","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"partial"}],"usage":{"output_tokens":7}}}
`
	var tr bytes.Buffer
	evs, res, err := run(t, &replayBox{stream: []byte(stream), code: 137, stderr: "Killed"}, harness.SessionRequest{Transcript: &tr})
	if !errors.Is(err, harness.ErrNoResult) || !strings.Contains(err.Error(), "137") || !strings.Contains(err.Error(), "Killed") {
		t.Fatalf("err = %v", err)
	}
	if res.SessionID != "s1" || res.FinalMessage != "partial" || res.Usage.OutputTokens != 7 {
		t.Fatalf("result = %+v", res)
	}
	if tr.String() != stream {
		t.Fatalf("unknown lines must stay in the transcript:\n%s", tr.String())
	}
	want := []harness.EventKind{harness.EventInit, harness.EventMessage, harness.EventUsage}
	if !slices.Equal(kinds(evs), want) {
		t.Fatalf("events = %v", kinds(evs))
	}
}

func TestTranscriptRedaction(t *testing.T) {
	const token = "sk-ant-oat01-SECRETSECRET"
	stream := `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"the token is ` + token + `"}]}}
{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"done","session_id":"s"}
`
	var tr bytes.Buffer
	m := secrets.NewMasker([]secrets.Secret{{Name: "fctl.claude-code-token", Value: token}})
	red := m.Writer(&tr)
	_, _, err := run(t, &replayBox{stream: []byte(stream)}, harness.SessionRequest{Transcript: red, Credential: token})
	if err != nil {
		t.Fatal(err)
	}
	if err := red.Close(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(tr.String(), token) || !strings.Contains(tr.String(), "[redacted:fctl.claude-code-token]") {
		t.Fatalf("transcript = %s", tr.String())
	}
}

func TestStartRefusals(t *testing.T) {
	box := &replayBox{}
	if _, err := New().Start(context.Background(), box, harness.SessionRequest{}); !errors.Is(err, harness.ErrAuth) {
		t.Fatalf("no credential: %v", err)
	}
	_, err := New().Start(context.Background(), box, harness.SessionRequest{Credential: "x", Env: map[string]string{"ANTHROPIC_API_KEY": "k"}})
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("reserved env: %v", err)
	}
	if _, err := New().Start(context.Background(), box, harness.SessionRequest{Credential: "x", Reasoning: "huge"}); err == nil {
		t.Fatal("bad reasoning level accepted")
	}
	_, err = New().Start(context.Background(), box, harness.SessionRequest{Credential: "x", Skills: []harness.SkillDir{{Name: "../x"}}})
	if err == nil {
		t.Fatal("bad skill name accepted")
	}
}

func TestCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s, err := New().Start(ctx, &replayBox{stream: recording(t, "plain")}, harness.SessionRequest{Credential: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	if _, err := s.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestArgs(t *testing.T) {
	args, err := Args(harness.SessionRequest{Model: "claude-sonnet-5-5", Reasoning: "maximum", ResumeID: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	for _, want := range []string{Binary + " -p", "--output-format stream-json", "--verbose", "--dangerously-skip-permissions",
		"--append-system-prompt-file " + fctlDir + "/system-prompt.md", "--mcp-config " + fctlDir + "/mcp.json", "--strict-mcp-config",
		"--model claude-sonnet-5-5", "--effort max", "--resume abc"} {
		if !strings.Contains(got, want) {
			t.Errorf("args %q lack %q", got, want)
		}
	}
	if strings.Contains(got, "--bare") {
		t.Error("--bare skips the OAuth token")
	}
	args, _ = Args(harness.SessionRequest{})
	if got := strings.Join(args, " "); strings.Contains(got, "--model") || strings.Contains(got, "--effort") || strings.Contains(got, "--resume") {
		t.Errorf("optional flags present: %q", got)
	}
}

func TestEffort(t *testing.T) {
	for in, want := range map[string]string{"": "", "minimal": "low", "low": "low", "Medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max", "maximum": "max"} {
		got, err := Effort(in)
		if err != nil || got != want {
			t.Errorf("Effort(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := Effort("ultra"); err == nil {
		t.Error("Effort(ultra) succeeded")
	}
}

func TestMCPConfig(t *testing.T) {
	b, err := MCPConfig([]harness.MCPServer{
		{Name: "docs", URL: "https://mcp.example.com", Headers: map[string]string{"Authorization": "Bearer x"}},
		{Name: "local", Command: "node", Args: []string{"server.js"}, Env: map[string]string{"A": "1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]map[string]map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	s := cfg["mcpServers"]
	if s["docs"]["type"] != "http" || s["docs"]["url"] != "https://mcp.example.com" || s["local"]["type"] != "stdio" || s["local"]["command"] != "node" {
		t.Fatalf("config = %s", b)
	}
	b, _ = MCPConfig(nil)
	if !strings.Contains(string(b), `"mcpServers": {}`) {
		t.Fatalf("empty config = %s", b)
	}
}

func TestReservedEnv(t *testing.T) {
	for _, n := range []string{"ANTHROPIC_API_KEY", "anthropic_base_url", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR"} {
		if !ReservedEnv(n) {
			t.Errorf("%s not reserved", n)
		}
	}
	for _, n := range []string{"GITHUB_TOKEN", "CLAUDE", "NPM_TOKEN"} {
		if ReservedEnv(n) {
			t.Errorf("%s reserved", n)
		}
	}
}

func TestFiles(t *testing.T) {
	fs, err := files(harness.SessionRequest{SystemPrompt: "p", Skills: []harness.SkillDir{{Name: "lint", Files: []sandbox.File{{Path: "SKILL.md", Data: []byte("s")}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range fs {
		paths = append(paths, f.Path)
	}
	want := []string{".claude/fctl/system-prompt.md", ".claude/fctl/mcp.json", ".claude/skills/lint/SKILL.md"}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths = %v", paths)
	}
}

func TestDistPlatform(t *testing.T) {
	for in, want := range map[string]string{"linux/amd64": "linux-x64", "linux/arm64": "linux-arm64"} {
		if got, err := distPlatform(in); err != nil || got != want {
			t.Errorf("distPlatform(%s) = %s, %v", in, got, err)
		}
	}
	if _, err := distPlatform("linux/s390x"); err == nil {
		t.Error("s390x accepted")
	}
	if ToolsVolume("linux-x64") != "fctl-tools-claude-code-2-1-353-linux-x64" {
		t.Error(ToolsVolume("linux-x64"))
	}
}

func TestEnsureTools(t *testing.T) {
	b := fake.New(t.TempDir())
	var specs []sandbox.Spec
	b.BeforeRun = func(spec sandbox.Spec, _ []string, _ sandbox.Streams) (bool, int, error) {
		specs = append(specs, spec)
		return true, 0, nil
	}
	inst, err := New().Prepare(context.Background(), b, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || specs[0].Image != workspace.HelperImage || specs[0].Role != sandbox.RoleTools || specs[0].RunID != "" {
		t.Fatalf("specs = %+v", specs)
	}
	script := specs[0].Cmd[len(specs[0].Cmd)-1]
	for _, want := range []string{checksums["linux-x64"], "/" + Version + "/linux-x64/claude", "sha256sum -c"} {
		if !strings.Contains(script, want) {
			t.Errorf("install script lacks %q", want)
		}
	}
	if len(inst.Mounts) != 1 || !inst.Mounts[0].ReadOnly || inst.Mounts[0].Target != ToolsDir || inst.Binary != Binary || inst.Env["DISABLE_AUTOUPDATER"] != "1" {
		t.Fatalf("install = %+v", inst)
	}
	if !slices.Contains(b.Volumes(), ToolsVolume("linux-x64")) {
		t.Fatalf("volumes = %v", b.Volumes())
	}

	b.BeforeRun = func(sandbox.Spec, []string, sandbox.Streams) (bool, int, error) { return true, exitChecksum, nil }
	if _, err := EnsureTools(context.Background(), b, "linux/amd64"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("checksum mismatch: %v", err)
	}
	b.BeforeRun = func(_ sandbox.Spec, _ []string, s sandbox.Streams) (bool, int, error) {
		_, _ = io.WriteString(s.Stderr, "wget: bad address")
		return true, 1, nil
	}
	if _, err := EnsureTools(context.Background(), b, "linux/amd64"); err == nil || !strings.Contains(err.Error(), "bad address") {
		t.Fatalf("download failure: %v", err)
	}
}

// TestInstallScript runs the install script with a stub wget against a local
// "download", checking both the happy path and a checksum mismatch.
func TestInstallScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the install script runs in the Linux helper image")
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no sh")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("no sha256sum")
	}
	dir := t.TempDir()
	tools := filepath.Join(dir, "tools")
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{tools, bin} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	payload := []byte("#!/bin/sh\necho claude\n")
	sum := sha256hex(payload)
	src := filepath.Join(dir, "payload")
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	// wget -q -O dst url -> copy the payload.
	wget := "#!/bin/sh\ncp " + src + " \"$3\"\n"
	if err := os.WriteFile(filepath.Join(bin, "wget"), []byte(wget), 0o755); err != nil {
		t.Fatal(err)
	}
	old := checksums["linux-x64"]
	t.Cleanup(func() { checksums["linux-x64"] = old })

	script := func() string {
		return strings.ReplaceAll(installScript("linux-x64"), "/tools", tools)
	}
	checksums["linux-x64"] = sum
	if code := shell(t, bin, script()); code != 0 {
		t.Fatalf("install exit %d", code)
	}
	got, err := os.ReadFile(filepath.Join(tools, "claude"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("installed %q, %v", got, err)
	}
	// Second run is a no-op even without wget.
	if err := os.Remove(filepath.Join(bin, "wget")); err != nil {
		t.Fatal(err)
	}
	if code := shell(t, bin, script()); code != 0 {
		t.Fatalf("reinstall exit %d", code)
	}
	// A mismatch leaves nothing behind.
	if err := os.WriteFile(filepath.Join(bin, "wget"), []byte(wget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(tools, "claude")); err != nil {
		t.Fatal(err)
	}
	checksums["linux-x64"] = strings.Repeat("0", 64)
	if code := shell(t, bin, script()); code != exitChecksum {
		t.Fatalf("mismatch exit %d", code)
	}
	ents, _ := os.ReadDir(tools)
	if len(ents) != 0 {
		t.Fatalf("left behind: %v", ents)
	}
}

func sha256hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// shell runs script with bin first on PATH and returns its exit code.
func shell(t *testing.T, bin, script string) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		t.Logf("output: %s", out)
		return ee.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

// armDaemon is a fake backend whose daemon runs arm64 images.
type armDaemon struct{ *fake.Backend }

func (armDaemon) DefaultPlatform(context.Context) (string, error) { return "linux/arm64", nil }

// TestEnsureToolsDaemonPlatform: with no platform, the tools match the
// daemon's architecture, not fctl's (an amd64 fctl under Rosetta drives an
// arm64 daemon).
func TestEnsureToolsDaemonPlatform(t *testing.T) {
	b := armDaemon{fake.New(t.TempDir())}
	var specs []sandbox.Spec
	b.BeforeRun = func(spec sandbox.Spec, _ []string, _ sandbox.Streams) (bool, int, error) {
		specs = append(specs, spec)
		return true, 0, nil
	}
	vol, err := EnsureTools(context.Background(), b, "")
	if err != nil {
		t.Fatal(err)
	}
	if vol != ToolsVolume("linux-arm64") || len(specs) != 1 || specs[0].Platform != "linux/arm64" ||
		!strings.Contains(specs[0].Cmd[len(specs[0].Cmd)-1], checksums["linux-arm64"]) {
		t.Fatalf("volume %s, specs %+v", vol, specs)
	}
}
