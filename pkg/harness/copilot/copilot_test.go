package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// recording reads a T1 recording of Version; "" when there is none.
func recording(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", Version, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sandboxStub answers the adapter's three calls in a sandbox: preparing
// COPILOT_HOME, running copilot and reading the usage file.
type sandboxStub struct {
	sandbox.Sandbox
	prepareOut  string
	prepareCode int
	stdout      []byte
	stderr      []byte
	code        int
	usage       []byte

	cmds  [][]string
	env   map[string]string
	stdin string
	files []byte
}

func (s *sandboxStub) Exec(_ context.Context, req sandbox.ExecRequest) (int, error) {
	s.cmds = append(s.cmds, req.Cmd)
	switch req.Cmd[0] {
	case "sh":
		_, _ = io.WriteString(req.Stdout, s.prepareOut)
		return s.prepareCode, nil
	case "cat":
		if s.usage == nil {
			return 1, nil
		}
		_, _ = req.Stdout.Write(s.usage)
		return 0, nil
	}
	s.env = req.Env
	in, _ := io.ReadAll(req.Stdin)
	s.stdin = string(in)
	_, _ = req.Stdout.Write(s.stdout)
	_, _ = req.Stderr.Write(s.stderr)
	return s.code, nil
}

func (s *sandboxStub) CopyIn(_ context.Context, _ string, r io.Reader) error {
	b, err := io.ReadAll(r)
	s.files = b
	return err
}

// replay is a sandbox that answers with a recording.
func replay(t *testing.T, name string, code int) *sandboxStub {
	return &sandboxStub{
		stdout: recording(t, name+".jsonl"), stderr: recording(t, name+".stderr"),
		usage: recording(t, name+".usage.json"), code: code,
	}
}

func run(t *testing.T, sb sandbox.Sandbox, req harness.SessionRequest) ([]harness.Event, harness.Result, string, error) {
	t.Helper()
	var tr strings.Builder
	req.Transcript = &tr
	if req.Credential == "" {
		req.Credential = "github_pat_test"
	}
	s, err := New().Start(context.Background(), sb, req)
	if err != nil {
		return nil, harness.Result{}, "", err
	}
	var evs []harness.Event
	for e := range s.Events() {
		evs = append(evs, e)
	}
	res, err := s.Wait()
	return evs, res, tr.String(), err
}

func ofKind(evs []harness.Event, k harness.EventKind) []harness.Event {
	return slices.DeleteFunc(slices.Clone(evs), func(e harness.Event) bool { return e.Kind != k })
}

func checkUsage(t *testing.T, got, want events.Usage) {
	t.Helper()
	cost, wantCost := got.CostUSD, want.CostUSD
	got.CostUSD, want.CostUSD = 0, 0
	if got != want || math.Abs(cost-wantCost) > 1e-9 {
		t.Errorf("usage = %+v cost %v, want %+v cost %v", got, cost, want, wantCost)
	}
}

func TestRecordedSession(t *testing.T) {
	sb := replay(t, "success", 0)
	evs, res, tr, err := run(t, sb, harness.SessionRequest{Prompt: "do it", WorkDir: "/workspace/repo", Env: map[string]string{"API_KEY": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	const id = "8e6e2b02-7163-4b7e-aa9a-09347dac599b"
	if evs[0].Kind != harness.EventInit || evs[0].SessionID != id || res.SessionID != id {
		t.Fatalf("first %+v, result %+v", evs[0], res)
	}
	var names []string
	for _, e := range ofKind(evs, harness.EventToolStarted) {
		names = append(names, e.Tool.Name)
	}
	if want := []string{"view", "bash", "edit"}; !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
	done := ofKind(evs, harness.EventToolFinished)
	if len(done) != 3 || done[0].Tool.Name != "view" || done[0].Tool.Output != "hello" {
		t.Errorf("finished %+v", done)
	}
	if !strings.HasPrefix(res.FinalMessage, "I read `greeting.txt`") || res.Turns != 3 || res.IsError {
		t.Errorf("result %+v", res)
	}
	// inputTokens in the file includes the cache's.
	want := events.Usage{InputTokens: 8, OutputTokens: 317, CacheReadTokens: 34675, CacheWriteTokens: 14662, CostUSD: 0.0433085}
	checkUsage(t, res.Usage, want)
	last := evs[len(evs)-1]
	if last.Kind != harness.EventUsage || last.Turns != 3 {
		t.Errorf("last event %+v", last)
	}
	checkUsage(t, last.Usage, want)
	if strings.TrimSpace(tr) != strings.TrimSpace(string(sb.stdout)) {
		t.Error("the transcript is not the stream")
	}
	if sb.stdin != "do it" || sb.env[TokenEnv] != "github_pat_test" || sb.env["API_KEY"] != "v" ||
		sb.env["COPILOT_ALLOW_ALL"] != "false" || sb.env["COPILOT_HOME"] != Home {
		t.Errorf("stdin %q env %v", sb.stdin, sb.env)
	}
}

// TestRecordedResume: a resumed session is a fork, and reports only what it
// added to the one it continues.
func TestRecordedResume(t *testing.T) {
	first := recording(t, "success.usage.json")
	sb := replay(t, "resume", 0)
	sb.prepareOut = `{"type":"session.shutdown","data":{"accountingSnapshot":` + compact(t, first) + `}}` + "\n"
	const id = "8e6e2b02-7163-4b7e-aa9a-09347dac599b"
	evs, res, _, err := run(t, sb, harness.SessionRequest{ResumeID: id})
	if err != nil {
		t.Fatal(err)
	}
	// The recording was not forked, so only its init, which carries no ID,
	// shows the fork's.
	fork := sb.cmds[0][6]
	if evs[0].SessionID != fork || fork == id || !sessionIDRE.MatchString(fork) || sb.cmds[0][5] != id {
		t.Errorf("fork %q of %q, init %+v", fork, sb.cmds[0][5], evs[0])
	}
	if !slices.Contains(sb.cmds[1], "--resume="+fork) {
		t.Errorf("args %v", sb.cmds[1])
	}
	if res.FinalMessage != "greeting.txt" || res.Turns != 1 {
		t.Errorf("result %+v", res)
	}
	checkUsage(t, res.Usage, events.Usage{InputTokens: 4, OutputTokens: 8, CacheReadTokens: 8441, CacheWriteTokens: 8373, CostUSD: 0.0218646})
}

func compact(t *testing.T, b []byte) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRecordedToolsAndSubagents(t *testing.T) {
	evs, _, _, err := run(t, replay(t, "tool-error", 0), harness.SessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if d := ofKind(evs, harness.EventToolFinished); len(d) != 1 || !d[0].Tool.IsError || !strings.Contains(d[0].Tool.Output, "does not exist") {
		t.Errorf("finished %+v", d)
	}

	evs, res, _, err := run(t, replay(t, "mcp", 0), harness.SessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if d := ofKind(evs, harness.EventToolFinished); len(d) != 1 || d[0].Tool.Name != "conformance-conformance_word" || d[0].Tool.Output != "cormorant" {
		t.Errorf("finished %+v", d)
	}
	if res.FinalMessage != "cormorant" {
		t.Errorf("result %+v", res)
	}

	// A subagent's messages and turns are not the session's.
	evs, res, _, err = run(t, replay(t, "subagent", 0), harness.SessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.FinalMessage != "heron" || res.Turns != 2 || len(ofKind(evs, harness.EventMessage)) != 1 {
		t.Errorf("result %+v, messages %+v", res, ofKind(evs, harness.EventMessage))
	}
}

func TestRecordedFailures(t *testing.T) {
	_, res, _, err := run(t, replay(t, "auth-failure", 1), harness.SessionRequest{})
	if !errors.Is(err, harness.ErrAuth) || !strings.Contains(err.Error(), "fctl auth login --harness copilot") {
		t.Errorf("auth: %v", err)
	}
	if res.Usage.Total() != 0 {
		t.Errorf("usage %+v", res.Usage)
	}

	_, res, _, err = run(t, replay(t, "unknown-model", 1), harness.SessionRequest{Model: "no-such-model"})
	if !errors.Is(err, harness.ErrFailed) || !strings.Contains(err.Error(), `Model "no-such-model" is not available`) || !res.IsError {
		t.Errorf("unknown model: %+v %v", res, err)
	}

	stderr := func(s string) *sandboxStub { return &sandboxStub{stderr: []byte(s), code: 1} }
	for _, c := range []struct {
		stderr string
		want   error
	}{
		{"Error: No authentication information found.", harness.ErrAuth},
		{"Error: Classic Personal Access Tokens (ghp_) are not supported.", harness.ErrAuth},
		// A network failure reads much like a refused token.
		{"Error: Authentication token found but could not be validated.\n  Failed to fetch PAT user login: fetch failed", harness.ErrNoResult},
		{"Error: Authentication token found but could not be validated.\n  Failed to fetch PAT user login (403): API rate limit exceeded", harness.ErrRateLimit},
		{string(recording(t, "resume-unknown.stderr")), harness.ErrResumeFailed},
		{`Error: Reasoning effort "minimal" is not supported for model "claude-haiku-5.5".`, harness.ErrNoResult},
	} {
		if _, _, _, err := run(t, stderr(c.stderr), harness.SessionRequest{}); !errors.Is(err, c.want) {
			t.Errorf("%q: %v, want %v", c.stderr, err, c.want)
		}
	}

	for _, typ := range []string{"rate_limit", "quota", "session_limits"} {
		sb := &sandboxStub{code: 1, stdout: []byte(`{"type":"session.error","data":{"errorType":"` + typ + `","message":"slow down"}}` + "\n" +
			`{"type":"result","sessionId":"x","exitCode":1}` + "\n")}
		if _, _, _, err := run(t, sb, harness.SessionRequest{}); !errors.Is(err, harness.ErrRateLimit) {
			t.Errorf("%s: %v", typ, err)
		}
	}
}

func TestStartRefuses(t *testing.T) {
	for _, name := range []string{"COPILOT_PROVIDER_BASE_URL", "copilot_github_token", "GH_TOKEN", "GITHUB_TOKEN", "GH_HOST"} {
		_, _, _, err := run(t, &sandboxStub{}, harness.SessionRequest{Env: map[string]string{name: "v"}})
		if err == nil || !strings.Contains(err.Error(), "rename the secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := New().Start(context.Background(), &sandboxStub{}, harness.SessionRequest{})
	if !errors.Is(err, harness.ErrAuth) {
		t.Errorf("no token: %v", err)
	}
	for _, id := range []string{"$(true)", "../../x", "name"} {
		sb := &sandboxStub{}
		if _, _, _, err := run(t, sb, harness.SessionRequest{ResumeID: id}); !errors.Is(err, harness.ErrResumeFailed) || len(sb.cmds) != 0 {
			t.Errorf("%q: %v after %v", id, err, sb.cmds)
		}
	}
	sb := &sandboxStub{prepareCode: exitNoSession}
	if _, _, _, err := run(t, sb, harness.SessionRequest{ResumeID: "00000000-0000-4000-8000-000000000000"}); !errors.Is(err, harness.ErrResumeFailed) || len(sb.cmds) != 1 {
		t.Errorf("missing session: %v after %v", err, sb.cmds)
	}
}

func TestArgs(t *testing.T) {
	args, err := Args(harness.SessionRequest{Model: "claude-haiku-5.5", Reasoning: "maximum", MCPServers: []harness.MCPServer{{Name: "m", URL: "https://x"}}})
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(args, " ")
	for _, want := range []string{"--model claude-haiku-5.5", "--reasoning-effort max", "--additional-mcp-config @" + mcpFile,
		"--excluded-tools=task,lsp,", "--disable-builtin-mcps", "--sync-session=off", "--secret-env-vars=COPILOT_GITHUB_TOKEN"} {
		if !strings.Contains(line, want) {
			t.Errorf("args lack %q: %s", want, line)
		}
	}
	// Trusting the folder would run what the repository configures.
	if strings.Contains(line, "trust") || strings.Contains(line, "--resume") {
		t.Errorf("args %s", line)
	}
	if _, err := Args(harness.SessionRequest{Reasoning: "bananas"}); err == nil {
		t.Error("unknown reasoning level accepted")
	}
}

func TestPrepareScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the prepare script runs in the Linux sandbox")
	}
	home := filepath.Join(t.TempDir(), ".copilot")
	const old, fresh = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	write := func(path, data string) {
		t.Helper()
		p := filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := func(resume, fork string) (string, int) {
		t.Helper()
		out, err := exec.Command("sh", "-c", prepareScript, "sh", home, resume, fork).Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return string(out), ee.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(out), 0
	}
	// What an earlier agent may have left.
	for _, f := range []string{"config.json", "settings.json", "hooks/h.json", "agents/a.agent.md", "extensions/x.js", "skills/s/SKILL.md", ".hidden"} {
		write(f, "planted")
	}
	start := `{"type":"session.start","data":{"sessionId":"` + old + `"}}`
	write("session-state/"+old+"/events.jsonl", start+"\n"+
		`{"type":"session.shutdown","data":{"n":1}}`+"\n"+`{"type":"session.shutdown","data":{"n":2}}`+"\n")
	write("session-state/"+old+"/inuse.1.lock", "")

	out, code := script(old, fresh)
	if code != 0 || strings.TrimSpace(out) != `{"type":"session.shutdown","data":{"n":2}}` {
		t.Fatalf("exit %d, out %q", code, out)
	}
	left, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range left {
		names = append(names, e.Name())
	}
	if want := []string{"fctl", "session-state"}; !slices.Equal(names, want) {
		t.Errorf("left %v, want %v", names, want)
	}
	forked, err := os.ReadFile(filepath.Join(home, "session-state", fresh, "events.jsonl"))
	if err != nil || !strings.Contains(string(forked), fresh) || strings.Contains(string(forked), old) {
		t.Errorf("fork %q %v", forked, err)
	}
	original, err := os.ReadFile(filepath.Join(home, "session-state", old, "events.jsonl"))
	if err != nil || !strings.HasPrefix(string(original), start) {
		t.Errorf("original changed: %q %v", original, err)
	}
	if _, err := os.Stat(filepath.Join(home, "session-state", fresh, "inuse.1.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the lock was copied: %v", err)
	}

	if _, code := script("33333333-3333-4333-8333-333333333333", fresh); code != exitNoSession {
		t.Errorf("unknown session: exit %d", code)
	}
	// A new session, and a home that is a link elsewhere.
	elsewhere := t.TempDir()
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, home); err != nil {
		t.Fatal(err)
	}
	if _, code := script("", ""); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if st, err := os.Lstat(home); err != nil || !st.IsDir() {
		t.Errorf("home is still a link: %v", err)
	}
}

func TestInstallScript(t *testing.T) {
	for dist, sum := range checksums {
		s := installScript(dist)
		for _, want := range []string{sum, "github-copilot-" + Version + "-" + dist + ".tgz", "prebuilds/" + dist + "/copilot-node"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: the script lacks %q", dist, want)
			}
		}
	}
	if v, err := ToolsVolumeFor("linux/arm64"); err != nil || v != "fctl-tools-copilot-1-0-129-linux-arm64" {
		t.Errorf("%q %v", v, err)
	}
}

// TestCostUnknown: only a complete session has a known cost, and a session
// with no calls cost nothing.
func TestCostUnknown(t *testing.T) {
	const calls = `"modelMetrics":{"m":{"usage":{"inputTokens":5,"outputTokens":1}}}`
	for file, unknown := range map[string]bool{
		`{"totalNanoAiu":1000,"aiCreditsStatus":"complete",` + calls + `}`: false,
		`{"totalNanoAiu":1000,"aiCreditsStatus":"partial",` + calls + `}`:  true,
		`{"totalNanoAiu":0,"aiCreditsStatus":"unavailable",` + calls + `}`: true,
		`{"totalNanoAiu":0,` + calls + `}`:                                 true,
		`{"totalNanoAiu":0,"modelMetrics":{}}`:                             false,
	} {
		u, err := ParseUsage([]byte(file))
		if err != nil || u.CostUnknown != unknown {
			t.Errorf("%s: %+v, %v", file, u, err)
		}
		if got := since(u, events.Usage{}); got.CostUnknown != unknown {
			t.Errorf("since(%s): %+v", file, got)
		}
	}
}
