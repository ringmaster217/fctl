package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/internal/leaktest"
	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/forge"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/score"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// The redaction audit (docs/security.md#channels): canaries of every kind
// go through every channel of real runs on the fake backend, and nothing
// fctl writes or prints may hold one in any encoding.

const leakFactory = `schemaVersion: "0.2.0"
name: leak factory
codeForges:
  - github
repositories:
  - owner: acme
    name: widget
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-5-5
  runner: linux
  secrets: [WORKER_API_KEY, MCP_ENV_TOKEN, MCP_HEADER_TOKEN, SCRIPT_TOKEN]
  mcpServers:
    tracker:
      command: tracker-mcp
      env: {TRACKER_TOKEN: "${MCP_ENV_TOKEN}"}
    docs:
      url: https://docs.example.com/mcp
      headers: {Authorization: "Bearer ${MCP_HEADER_TOKEN}"}
networkPolicy:
  allowedHosts: [docs.example.com]
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Implement the change.
      gates:
        review:
          prompt: Approve the change.
          outputs: approve or reject
      to:
        - {stage: check, when: the change is approved}
        - {stage: end, when: the change is rejected}
    check:
      worker: foreman
      prompt: Run the checks.
      x-fctl: {script: 'echo "script sees $SCRIPT_TOKEN"; echo "and $WORKER_API_KEY" >&2; exit 0'}
      to:
        - {stage: end, when: the checks pass, x-fctl: {exitCode: 0}}
        - {stage: implement, when: the checks fail, x-fctl: {exitCode: any}}
`

const leakRunner = `description: test
setupCommands:
  - echo "installing with $WORKER_API_KEY and $MCP_HEADER_TOKEN"
platform:
  os: linux
  linux:
    dockerImage: registry.example.com/runner:test
    registryCredentialSecretName: REGISTRY_PASSWORD
`

const leakBrokenRunner = `description: setup fails, printing a secret
setupCommands:
  - echo "npm ERR! bad auth $WORKER_API_KEY" >&2; exit 3
platform:
  os: linux
  linux:
    dockerImage: runner:test
`

const leakForeman = "---\nworkerRole: foreman\n---\nYou are the foreman.\n"

func leakFiles() map[string]string {
	return map[string]string{
		"factory.yaml":              leakFactory,
		"runners/linux.yaml":        leakRunner,
		"runners/broken.yaml":       leakBrokenRunner,
		"workers/foreman/worker.md": leakForeman,
		"workers/setup/worker.md":   "---\nrunner: broken\n---\nYou set up.\n",
		"workers/crash/worker.md":   "---\n---\nYou crash.\n",
		"workers/pull/worker.md":    "---\n---\nYou pull.\n",
		"workers/commit/worker.md":  "---\n---\nYou commit secrets.\n",
		"scorers/quality/scorer.md": "---\nname: Quality\nworkers: [foreman]\nlabels:\n  - value: good\n    score: 1\n  - value: bad\n    score: 0\npassingScore: 0.5\n---\nJudge it.\n",
		"scorers/sandboxed/scorer.md": "---\nname: Sandboxed\nscopeMode: task\nrunner: linux\nsecrets: [SCORER_API_KEY]\nlabels:\n" +
			"  - value: good\n    score: 1\n  - value: bad\n    score: 0\npassingScore: 0.5\n---\nCheck it in a sandbox.\n",
		"benchmarks/leaks/suite.yaml": "name: Leaks\ndescription: Leak checks.\nscopeMode: task\n",
	}
}

// pullBackend fails the image pull of the pull worker's runs with an
// error that quotes the registry password, as a registry error can.
type pullBackend struct {
	*fake.Backend
	failPull bool
}

func (b *pullBackend) EnsureImage(ctx context.Context, img sandbox.Image) error {
	if b.failPull && img.Auth != nil {
		return fmt.Errorf("pulling %s: unauthorized: user %s, password %q rejected", img.Ref, img.Auth.Username, img.Auth.Password)
	}
	return b.Backend.EnsureImage(ctx, img)
}

// leakRouter routes to the first candidate with a reason that quotes the
// stage's summary, as a model's reason can.
type leakRouter struct{ cs []leaktest.Canary }

func (r leakRouter) Choose(_ context.Context, d router.EdgeDecision) (router.Choice, error) {
	return router.Choice{Target: d.Candidates[0].Target, Reason: "because " + r.cs[2].Value + " and " + r.cs[0].Value, Model: "fake"}, nil
}

func (r leakRouter) GateOpens(context.Context, router.GateDecision) (router.Verdict, error) {
	return router.Verdict{Opens: true, Reason: "open: " + r.cs[1].Value, Model: "fake"}, nil
}

// leakGates answers every gate with a canary and keeps the questions it
// was asked, which a terminal shows a person.
type leakGates struct {
	cs  []leaktest.Canary
	got []engine.GateQuestion
}

func (g *leakGates) Ask(_ context.Context, q engine.GateQuestion) (engine.Answer, error) {
	g.got = append(g.got, q)
	return engine.Answer{Text: "approved; use " + g.cs[3].Value, Source: events.AnswerTerminal}, nil
}

// leakModel answers every model call with canaries.
type leakModel struct{ cs []leaktest.Canary }

func (m leakModel) Complete(context.Context, llm.Request) (llm.Response, error) {
	return llm.Response{Text: "ok " + m.cs[0].Value}, nil
}

// leakScript is an agent session that echoes every canary through each of
// its channels.
func leakScript(cs []leaktest.Canary, all string) hfake.Script {
	return hfake.Script{
		Events: []harness.Event{
			{Kind: harness.EventInit, SessionID: "sess-leak"},
			{Kind: harness.EventToolStarted, Tool: harness.ToolCall{ID: "t1", Name: "Bash", Input: "curl -H 'Authorization: " + all + "'"}},
			{Kind: harness.EventToolFinished, Tool: harness.ToolCall{ID: "t1", Name: "Bash", Output: "server said " + all}},
			{Kind: harness.EventMessage, Role: "assistant", Text: "I found " + all},
			{Kind: harness.EventUsage, Usage: events.Usage{InputTokens: 10, OutputTokens: 5}, Turns: 1},
		},
		// The notes are outside the repository, so they are not delivered.
		Commands:   []string{`echo "work done" > work.txt`, "printf '%s' '" + all + "' > /workspace/notes.md"},
		Transcript: transcriptLines(cs),
		ResultJSON: resultJSON("Done; key "+all, cs[1].Value, all),
		Result:     harness.Result{FinalMessage: "Done " + all, SessionID: "sess-leak", Turns: 1},
	}
}

func transcriptLines(cs []leaktest.Canary) []string {
	var out []string
	for _, c := range cs {
		b, _ := json.Marshal(map[string]string{"type": "assistant", "text": c.Value})
		out = append(out, string(b))
	}
	return out
}

// resultJSON keeps the title to one canary: a title over the schema's limit
// makes fctl reject the whole file.
func resultJSON(summary, title, all string) string {
	b, _ := json.Marshal(map[string]any{"summary": summary, "pr": map[string]string{"title": "Fix " + title, "body": "Body: " + summary},
		"questions": []map[string]any{{"question": "Use " + all, "context": all, "options": []string{all}, "recommendation": all}},
		"artifacts": map[string]string{"notes": "/workspace/notes.md", "value": all}})
	return string(b)
}

func TestRedactionAudit(t *testing.T) {
	var cov leaktest.Coverage
	cs := leaktest.Canaries()
	var parts []string
	for _, c := range cs {
		if c.Kind != leaktest.KindScorer {
			parts = append(parts, c.Value)
		}
	}
	all := strings.Join(parts, " | ")

	state := t.TempDir()
	factory := filepath.Join(t.TempDir(), "factory")
	for p, c := range leakFiles() {
		full := filepath.Join(factory, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sp := secrets.FileProvider{Path: filepath.Join(state, "secrets.yaml")}
	for _, c := range cs {
		v := c.Value
		if c.Kind == leaktest.KindRegistry {
			v = "ci-bot:" + v
		}
		if err := sp.Set(c.Name, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, env := range []string{"GH_TOKEN", "GITHUB_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		t.Setenv(env, "")
	}
	old := displayLoc
	displayLoc = time.UTC
	t.Cleanup(func() { displayLoc = old })

	backend := &pullBackend{Backend: fake.New(t.TempDir())}
	backend.EgressDecisions = func(_ sandbox.Spec, cmd []string) []sandbox.Decision {
		if !strings.Contains(strings.Join(cmd, " "), "installing") {
			return nil
		}
		// A request whose host carries a canary, as a mistyped URL can.
		return []sandbox.Decision{{Method: "CONNECT", Host: cs[2].Value, Port: 443, Rule: "invalid"}}
	}
	h := &hfake.Harness{}
	h.Choose = func(req harness.SessionRequest) hfake.Script {
		switch {
		case strings.Contains(req.SystemPrompt, "You crash."):
			s := leakScript(cs, all)
			s.WaitErr = fmt.Errorf("claude exited 1: invalid token %s for %s", cs[0].Value, cs[1].Value)
			return s
		case strings.Contains(req.SystemPrompt, "You commit secrets."):
			s := leakScript(cs, all)
			s.Commands = []string{`printf '%s\n' "$WORKER_API_KEY" > leaked.txt`}
			return s
		case strings.Contains(req.Prompt, "result.json") && strings.Contains(req.SystemPrompt, "Check it in a sandbox."):
			return hfake.Script{Transcript: transcriptLines(cs), ResultJSON: `{"label":"good","reason":"saw ` + jsonEsc(cs[3].Value) + `"}`,
				Result: harness.Result{SessionID: "judge"}}
		}
		return leakScript(cs, all)
	}
	gates := &leakGates{cs: cs}
	fg := forgefake.New(forgefake.Repo("acme", "widget"))
	remote := gittest.NewRemote(t, map[string]string{"README.md": "hi\n"})
	judge := &score.Fake{Answers: map[string][]score.FakeAnswer{"Quality": {{Label: "good", Reason: "the summary says " + all}, {Label: "good", Reason: "again " + all}}}}

	oldRunner := newTaskRunner
	t.Cleanup(func() { newTaskRunner = oldRunner })
	newTaskRunner = func(ctx context.Context, gf *globalFlags, bus *events.Bus, _ io.Writer, _ engine.GateResponder) (taskRunner, func(), error) {
		st, err := sqlite.Open(ctx, state)
		if err != nil {
			return nil, nil, err
		}
		reg := harness.NewRegistry()
		if err := reg.Register(h); err != nil {
			return nil, nil, err
		}
		chain, _ := secretsChain(gf)
		e := &engine.Engine{Backend: backend, Harnesses: reg, Store: st, Secrets: chain, Bus: bus, Forge: fg, GitHubToken: cs[1].Value,
			Gates: gates, EgressImage: func() (string, error) { return "fctl-egress:test", nil },
			Model: func(context.Context, engine.ModelRequest) (llm.Completer, error) {
				return leakModel{cs}, nil
			},
			Router: func(llm.Completer, router.Config) router.Router { return leakRouter{cs} },
			Judge: func(_ llm.Completer, agents score.AgentRunner) score.Judge {
				return score.Judges{Classification: judge, Sandboxed: score.Sandboxed{Runner: agents}}
			},
			Identity: func(context.Context) (workspace.Identity, error) {
				return workspace.Identity{Name: "Dev", Email: "dev@example.com"}, nil
			},
			Getenv:  func(string) string { return "" },
			RepoURL: func(string, string) string { return remote.URL },
		}
		return e, func() { _ = st.Close() }, nil
	}
	oldForge := newForge
	t.Cleanup(func() { newForge = oldForge })
	newForge = func(string) (forge.Forge, error) { return fg, nil }
	oldJudge := scoreJudge
	t.Cleanup(func() { scoreJudge = oldJudge })
	scoreJudge = func(context.Context, *globalFlags, *loadedFactory, store.Store) (score.Judge, func(), error) {
		return judge, func() {}, nil
	}

	var outputs []string // what fctl printed, for the scan
	task := "Fix the build; the deploy key is " + cs[2].Value
	fctl := func(stdin string, args ...string) (int, string) {
		t.Helper()
		code, out, errs := runIn(t, stdin, append([]string{"--state-dir", state, "--factory", factory}, args...)...)
		label := strings.ReplaceAll(strings.Join(args, " "), task, "<task>")
		outputs = append(outputs, label+"\n"+out+"\n"+errs)
		return code, out
	}
	// The blueprint run: every agent, gate, router, script, delivery,
	// egress and judge channel.
	for _, format := range []string{"text", "json"} {
		if code, out := fctl("", "--output", format, "run", task); code != 0 {
			t.Fatalf("run (%s): exit %d\n%s\n%s", format, code, out, outputs[len(outputs)-1])
		}
	}
	// One of those two, for the steps below that need a run. Taken now: run
	// IDs from one second sort at random, so a later, failed run could sort
	// among them.
	blueprint := listRuns(t, state)[0].ID
	cov.Cover(leaktest.ChanAgentMessage, leaktest.ChanToolInput, leaktest.ChanToolOutput, leaktest.ChanTranscript, leaktest.ChanResultJSON,
		leaktest.ChanPR, leaktest.ChanSetupOutput, leaktest.ChanScriptOutput, leaktest.ChanGatePrompt, leaktest.ChanGateAnswer,
		leaktest.ChanRouterReason, leaktest.ChanJudgeReason, leaktest.ChanTask, leaktest.ChanPrompt, leaktest.ChanProxyLog,
		leaktest.ChanLiveOutput, leaktest.ChanJSONOutput, leaktest.ChanJudgeArtifact)

	// Failing phases: setup, the agent, the image pull, and a delivery
	// blocked because the agent committed a secret.
	for _, w := range []string{"setup", "crash", "pull", "commit"} {
		backend.failPull = w == "pull"
		mode := "report"
		if w == "commit" {
			mode = "draft-pr"
		}
		for _, format := range []string{"text", "json"} {
			if code, _ := fctl("", "--output", format, "run", "--worker", w, "--deliver", mode, task); code == 0 {
				t.Errorf("run --worker %s (%s) succeeded", w, format)
			}
		}
	}
	backend.failPull = false
	cov.Cover(leaktest.ChanPhaseError)

	// Runs for an issue, which report on it: one succeeding with a report,
	// one failing.
	for i, w := range []string{"foreman", "crash"} {
		fg.AddIssue("acme", "widget", forge.Issue{Title: "Fix the build", Body: "It is broken.", Labels: []string{"fctl"}})
		fctl("", "run", "--issue", strconv.Itoa(i+1), "--worker", w, "--deliver", "report")
	}
	comments := 0
	for n := 1; n <= 2; n++ {
		posted, _ := fg.IssueComments(context.Background(), "acme", "widget", n)
		for _, c := range posted {
			comments++
			leaktest.Scan(t, fmt.Sprintf("comment on issue %d", n), []byte(c.Body), cs)
		}
	}
	if comments < 4 {
		t.Errorf("the issue runs wrote %d comments", comments)
	}
	cov.Cover(leaktest.ChanIssueComment)

	// What people read afterwards.
	runs := listRuns(t, state)
	if len(runs) < 10 {
		t.Fatalf("runs %d", len(runs))
	}
	for _, r := range runs {
		for _, format := range []string{"text", "json"} {
			fctl("", "--output", format, "runs", "show", r.ID)
			fctl("", "--output", format, "runs", "logs", r.ID)
			fctl("", "--output", format, "runs", "logs", r.ID, "--egress")
		}
		fctl("", "runs", "logs", r.ID, "--raw")
	}
	for _, format := range []string{"text", "json"} {
		fctl("", "--output", format, "score", blueprint, "--scorer", "Quality")
	}
	if code, out := fctl("", "bench", "add", "leaks", "--from-run", blueprint, "--slug", "leak-task", "--criteria", "It works."); code != 0 {
		t.Errorf("bench add: exit %d\n%s", code, out)
	}
	cov.Cover(leaktest.ChanBenchAdd)
	seedLeakBench(t, state, blueprint)
	for _, format := range []string{"text", "json"} {
		fctl("", "--output", format, "bench", "report", "0b1eak0000000000")
	}
	cov.Cover(leaktest.ChanBenchReport, leaktest.ChanStateDir)

	// The scan.
	for _, o := range outputs {
		head, _, _ := strings.Cut(o, "\n")
		leaktest.Scan(t, "output of fctl "+head, []byte(o), cs)
	}
	scanState(t, state, cs)
	leaktest.ScanDir(t, filepath.Join(factory, "benchmarks"), cs)
	for i, pr := range fg.Created {
		leaktest.Scan(t, fmt.Sprintf("pull request %d", i+1), []byte(pr.Title+"\n"+pr.Body), cs)
	}
	for i, q := range gates.got {
		text := q.Prompt + "\n" + q.Outputs + "\n" + q.Summary + "\n" + events.FormatQuestions(q.Questions)
		for _, f := range q.Files {
			text += "\n" + f.Name + " " + f.Value + "\n" + f.Text
		}
		leaktest.Scan(t, fmt.Sprintf("gate question %d", i+1), []byte(text), cs)
	}
	if !slices.ContainsFunc(gates.got, func(q engine.GateQuestion) bool {
		return len(q.Questions) > 0 && slices.ContainsFunc(q.Files, func(f engine.GateFile) bool { return f.Text != "" })
	}) {
		t.Errorf("no gate showed a question and a file, so neither was scanned: %+v", gates.got)
	}
	if len(gates.got) == 0 || len(fg.Created) == 0 {
		t.Errorf("the blueprint run asked %d gates and opened %d PRs", len(gates.got), len(fg.Created))
	}
	cov.Check(t)
}

func listRuns(t *testing.T, state string) []*store.Run {
	t.Helper()
	st, err := sqlite.Open(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	runs, err := st.ListRuns(context.Background(), store.ListOptions{All: true})
	if err != nil || len(runs) == 0 {
		t.Fatalf("runs %d: %v", len(runs), err)
	}
	return runs
}

// scanState scans the state directory, leaving out the secrets file, the
// one place values belong.
func scanState(t *testing.T, state string, cs []leaktest.Canary) {
	t.Helper()
	entries, err := os.ReadDir(state)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "secrets.yaml" {
			continue
		}
		p := filepath.Join(state, e.Name())
		if e.IsDir() {
			leaktest.ScanDir(t, p, cs)
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		leaktest.Scan(t, e.Name(), b, cs)
	}
}

// seedLeakBench stores a bench run whose one trial is runID, so bench
// report renders that run.
func seedLeakBench(t *testing.T, state, runID string) {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	at := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	b := &store.BenchRun{ID: "0b1eak0000000000", Suite: "leaks", SuiteName: "Leaks", Factory: "leak factory", Configurations: []string{"base"},
		Tasks: []string{"leak-task"}, Trials: 1, Deliver: "report", Status: store.BenchFinished, StartedAt: at, EndedAt: at.Add(time.Minute)}
	if err := st.CreateBenchRun(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := st.AddBenchTrial(ctx, &store.BenchTrial{BenchID: b.ID, Configuration: "base", Task: "leak-task", Trial: 1, Status: store.TrialFailed,
		RunID: runID, StartedAt: at, EndedAt: at.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
}

func jsonEsc(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}
