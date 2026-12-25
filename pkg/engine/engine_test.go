package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/forge"
	forgefake "github.com/ringmaster217/fctl/pkg/forge/fake"
	"github.com/ringmaster217/fctl/pkg/harness"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/fake"
	"github.com/ringmaster217/fctl/pkg/secrets"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

const factoryYAML = `schemaVersion: "0.2.0"
name: test factory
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
`

const runnerYAML = `description: test
setupCommands:
  - echo installing
platform:
  os: linux
  linux:
    dockerImage: runner:test
`

const workerMD = `---
workerRole: foreman
---
You are the foreman. Fix what you are asked to fix.
`

type env struct {
	t       *testing.T
	dir     string
	backend *fake.Backend
	harness *hfake.Harness
	store   store.Store
	forge   *forgefake.Forge
	remote  *gittest.Remote
	bus     *events.Bus
	engine  *Engine
	model   *fakeModel
	secrets secrets.FileProvider
}

type fakeModel struct {
	err   error
	calls int
}

func (m *fakeModel) Complete(context.Context, llm.Request) (llm.Response, error) {
	m.calls++
	return llm.Response{Text: "ok"}, m.err
}

// boxedModel holds a utility container, as the real Claude Code completer
// does, and removes it on Close.
type boxedModel struct {
	*fakeModel
	sb sandbox.Sandbox
}

func (m boxedModel) Close(ctx context.Context) error { return m.sb.Remove(ctx) }

// Complete fails once the utility container is gone, as the real
// completer's exec does.
func (m boxedModel) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if _, err := m.sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"true"}}); err != nil {
		return llm.Response{}, err
	}
	return m.fakeModel.Complete(ctx, req)
}

// modelRouter asks the run's model before each decision, as the real
// router does, so a test fails when the router's utility container is
// gone.
type modelRouter struct {
	m llm.Completer
	router.Router
}

func (r modelRouter) Choose(ctx context.Context, d router.EdgeDecision) (router.Choice, error) {
	if _, err := r.m.Complete(ctx, llm.Request{}); err != nil {
		return router.Choice{}, err
	}
	return r.Router.Choose(ctx, d)
}

func (r modelRouter) GateOpens(ctx context.Context, d router.GateDecision) (router.Verdict, error) {
	if _, err := r.m.Complete(ctx, llm.Request{}); err != nil {
		return router.Verdict{}, err
	}
	return r.Router.GateOpens(ctx, d)
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func newEnv(t *testing.T, extra map[string]string) *env {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "factory")
	files := map[string]string{"factory.yaml": factoryYAML, "runners/linux.yaml": runnerYAML, "workers/foreman/worker.md": workerMD}
	for k, v := range extra {
		files[k] = v
	}
	write(t, dir, files)
	st, err := sqlite.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sp := secrets.FileProvider{Path: filepath.Join(t.TempDir(), "secrets.yaml")}
	if err := sp.Set(secrets.ClaudeCodeToken, "sk-ant-oat01-testtoken"); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, backend: fake.New(t.TempDir()), store: st, secrets: sp,
		harness: &hfake.Harness{}, forge: forgefake.New(forgefake.Repo("acme", "widget")),
		remote: gittest.NewRemote(t, map[string]string{"README.md": "hi\n", "test.sh": "exit 1\n"}),
		bus:    events.NewBus(), model: &fakeModel{}}
	reg := harness.NewRegistry()
	if err := reg.Register(e.harness); err != nil {
		t.Fatal(err)
	}
	e.engine = &Engine{
		Backend: e.backend, Harnesses: reg, Store: st, Secrets: sp, Bus: e.bus,
		Forge: e.forge, GitHubToken: "ghp_testtoken",
		Model: func(ctx context.Context, mr ModelRequest) (llm.Completer, error) {
			runID, r := mr.RunID, mr.Runner
			sb, err := e.backend.Start(ctx, sandbox.Spec{RunID: runID, Role: sandbox.RoleUtility, Image: r.Image, Egress: mr.Egress})
			if err != nil {
				return nil, err
			}
			return boxedModel{e.model, sb}, nil
		},
		Identity: func(context.Context) (workspace.Identity, error) {
			return workspace.Identity{Name: "Dev Person", Email: "dev@example.com"}, nil
		},
		Getenv:  func(string) string { return "" },
		RepoURL: func(string, string) string { return e.remote.URL },
	}
	return e
}

// fix is a script that fixes the test and leaves a result.json.
func fix() hfake.Script {
	return hfake.Script{
		Events: []harness.Event{
			{Kind: harness.EventInit, SessionID: "sess-1"},
			{Kind: harness.EventToolStarted, Tool: harness.ToolCall{ID: "t1", Name: "Bash", Input: "sh test.sh"}},
			{Kind: harness.EventToolFinished, Tool: harness.ToolCall{ID: "t1", Name: "Bash", Output: "exit 1", IsError: true}},
			{Kind: harness.EventMessage, Role: "assistant", Text: "Fixed it."},
			{Kind: harness.EventUsage, Usage: events.Usage{InputTokens: 10, OutputTokens: 5, CostUSD: 0.01}, Turns: 2},
		},
		Files:      []hfake.File{{Path: "test.sh", Content: "exit 0\n"}},
		ResultJSON: `{"summary":"Fixed the failing test.","pr":{"title":"Fix the failing test","body":"test.sh exits 0 now."}}`,
		Result:     harness.Result{FinalMessage: "Fixed it.", SessionID: "sess-1", Turns: 2, Usage: events.Usage{InputTokens: 10, OutputTokens: 5, CostUSD: 0.01}},
	}
}

func (e *env) run(req TaskRequest) (*store.Run, []events.Event, error) {
	e.t.Helper()
	if req.FactoryDir == "" {
		req.FactoryDir = e.dir
	}
	if req.Task == "" {
		req.Task = "Fix the failing test"
	}
	req.TaskSource = "argument"
	rec, err := e.engine.Run(context.Background(), req)
	var evs []events.Event
	if rec != nil {
		evs, _ = e.store.Events(context.Background(), rec.ID, 0)
	}
	return rec, evs, err
}

func types(evs []events.Event) []string {
	var out []string
	for _, ev := range evs {
		s := string(ev.Type)
		if pd, ok := ev.Data.(events.PhaseData); ok {
			s += ":" + string(pd.Phase)
		}
		out = append(out, s)
	}
	return out
}

func phases(evs []events.Event) []string {
	var out []string
	for _, s := range types(evs) {
		if strings.HasPrefix(s, "phase.") || strings.HasPrefix(s, "run.") {
			out = append(out, s)
		}
	}
	return out
}

var successPhases = []string{
	"run.started", "phase.started:preflight", "phase.finished:preflight",
	"phase.started:clone", "phase.finished:clone",
	"phase.started:setup", "phase.finished:setup",
	"phase.started:agent", "phase.finished:agent",
	"phase.started:commit", "phase.finished:commit",
	"phase.started:deliver", "phase.finished:deliver",
	"run.finished",
}

func (e *env) noLeftovers() {
	e.t.Helper()
	if e.backend.Live() != 0 || len(e.backend.Volumes()) != 0 {
		e.t.Fatalf("left behind: %d containers, volumes %v", e.backend.Live(), e.backend.Volumes())
	}
}

func TestDraftPR(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Script = fix()
	rec, evs, err := e.run(TaskRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(phases(evs), successPhases) {
		t.Fatalf("phases:\n%s", strings.Join(types(evs), "\n"))
	}
	for _, want := range []string{"setup.output", "harness.tool.started", "harness.tool.finished", "harness.message", "harness.usage", "result.collected", "delivery.done"} {
		if !slices.Contains(types(evs), want) {
			t.Errorf("no %s event", want)
		}
	}
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d", i, ev.Seq)
		}
	}
	if rec.Status != store.StatusSucceeded || rec.Mode != "draft-pr" || rec.ModeSource != "default" || rec.Worker != "foreman" || rec.Factory != "test factory" {
		t.Fatalf("record %+v", rec)
	}
	if rec.SessionID != "sess-1" || rec.Turns != 2 || rec.Usage.CostUSD != 0.01 || rec.ResultSource != "result.json" || len(rec.Bases) != 1 {
		t.Fatalf("record %+v", rec)
	}
	if rec.Delivery.Outcome != "opened" || len(rec.Delivery.PRs) != 1 || !rec.Delivery.Changed {
		t.Fatalf("delivery %+v", rec.Delivery)
	}
	branch := rec.Bases[0].Work
	if !strings.HasPrefix(branch, "fctl/"+events.ShortID(rec.ID)+"-fix-the-failing-test") || e.remote.SHA("refs/heads/"+branch) == "" {
		t.Fatalf("branch %q not pushed", branch)
	}
	pr := e.forge.Created[0]
	if !pr.Draft || pr.Title != "Fix the failing test" || !strings.Contains(pr.Body, rec.ID) {
		t.Fatalf("pr %+v", pr)
	}
	// The session request.
	req := e.harness.Requests()[0]
	if req.Credential != "sk-ant-oat01-testtoken" || req.Model != "claude-sonnet-5-5" || req.WorkDir != "/workspace/widget" ||
		!strings.Contains(req.SystemPrompt, "You are the foreman") || !strings.Contains(req.Prompt, "<task>\nFix the failing test\n</task>") ||
		!strings.Contains(req.Prompt, "/factory/out/result.json") {
		t.Fatalf("request %+v", req)
	}
	// Artifacts.
	arts, _ := e.store.Artifacts(context.Background(), rec.ID)
	var names []string
	for _, a := range arts {
		names = append(names, a.Name)
	}
	for _, want := range []string{"setup.log", "transcript.jsonl", "result.json", "final.bundle", "changes.patch"} {
		if !slices.Contains(names, want) {
			t.Errorf("no artifact %s (have %v)", want, names)
		}
	}
	if e.model.calls != 1 {
		t.Errorf("%d preflight model calls", e.model.calls)
	}
	e.noLeftovers()
}

func TestEachMode(t *testing.T) {
	for _, mode := range []string{"report", "local", "pr"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, nil)
			e.harness.Script = fix()
			out := filepath.Join(t.TempDir(), "out")
			rec, evs, err := e.run(TaskRequest{Deliver: mode, OutDir: out})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(phases(evs), successPhases) || rec.ModeSource != "--deliver" {
				t.Fatalf("phases %v", types(evs))
			}
			switch mode {
			case "report":
				if rec.Delivery.Outcome != "reported" || rec.Delivery.Report != "Fixed the failing test." || len(e.forge.Created) != 0 {
					t.Fatalf("%+v", rec.Delivery)
				}
			case "local":
				if rec.Delivery.Outcome != "exported" || rec.Delivery.PatchDir != out {
					t.Fatalf("%+v", rec.Delivery)
				}
				if _, err := os.Stat(filepath.Join(out, "final.bundle")); err != nil {
					t.Fatal(err)
				}
			case "pr":
				if rec.Delivery.Outcome != "opened" || e.forge.Created[0].Draft {
					t.Fatalf("%+v", rec.Delivery)
				}
			}
			e.noLeftovers()
		})
	}
}

func TestUpdatePR(t *testing.T) {
	e := newEnv(t, nil)
	e.remote.Branch("feature", map[string]string{"f.txt": "f"})
	e.forge.AddPR("acme", "widget", forge.PR{Number: 5, State: "open", HeadRef: "feature", HeadOwner: "acme", HeadRepo: "widget", BaseRef: "main"})
	e.harness.Script = fix()
	rec, _, err := e.run(TaskRequest{Deliver: "update-pr", PR: "5"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Delivery.Outcome != "pushed" || rec.TargetPR != 5 || rec.Bases[0].Branch != "feature" {
		t.Fatalf("%+v", rec)
	}
	if e.remote.SHA("refs/heads/feature") == "" || len(e.forge.Created) != 0 {
		t.Fatal("not pushed to the PR branch")
	}
	if !strings.Contains(e.harness.Requests()[0].Prompt, "update-pr") {
		t.Fatal("prompt does not mention update-pr")
	}
}

func TestSetupFailure(t *testing.T) {
	e := newEnv(t, map[string]string{"runners/linux.yaml": strings.Replace(runnerYAML, "echo installing", "echo boom >&2; exit 7", 1)})
	e.harness.Script = fix()
	rec, evs, err := e.run(TaskRequest{})
	if err == nil || rec.Status != store.StatusFailed || rec.Reason != ReasonSetup || !strings.Contains(rec.Error, "exited 7") || !strings.Contains(rec.Error, "boom") {
		t.Fatalf("%v %+v", err, rec)
	}
	ph := phases(evs)
	if ph[len(ph)-2] != "phase.failed:setup" || ph[len(ph)-1] != "run.finished" {
		t.Fatalf("phases %v", ph)
	}
	if len(e.harness.Requests()) != 0 {
		t.Fatal("agent ran after setup failed")
	}
	e.noLeftovers()
}

func TestHarnessFailure(t *testing.T) {
	e := newEnv(t, nil)
	sc := fix()
	sc.WaitErr = harness.ErrAuth
	e.harness.Script = sc
	rec, evs, err := e.run(TaskRequest{})
	if !errors.Is(err, harness.ErrAuth) || rec.Status != store.StatusFailed || rec.Reason != ReasonAuth {
		t.Fatalf("%v %+v", err, rec)
	}
	if !slices.Contains(types(evs), "phase.failed:agent") || slices.Contains(types(evs), "phase.started:commit") {
		t.Fatalf("events %v", types(evs))
	}
	if len(e.forge.Created) != 0 {
		t.Fatal("delivered after a failed agent")
	}
	e.noLeftovers()
}

func TestMissingResultJSON(t *testing.T) {
	e := newEnv(t, nil)
	sc := fix()
	sc.ResultJSON = ""
	e.harness.Script = sc
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.ResultSource != "final-message" || !strings.Contains(rec.ResultNote, "did not write") || rec.Delivery.Report != "Fixed it." {
		t.Fatalf("%+v", rec)
	}
	for _, ev := range evs {
		if d, ok := ev.Data.(events.ResultData); ok && d.Source != "final-message" {
			t.Fatalf("%+v", d)
		}
	}
}

func TestCancelDuringAgent(t *testing.T) {
	e := newEnv(t, nil)
	sc := fix()
	sc.Block = true
	sc.Started = make(chan struct{})
	e.harness.Script = sc
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-sc.Started
		cancel()
	}()
	rec, err := e.engine.Run(ctx, TaskRequest{FactoryDir: e.dir, Task: "Fix it", TaskSource: "argument"})
	if err == nil || rec.Status != store.StatusCancelled || rec.Phase != "agent" {
		t.Fatalf("%v %+v", err, rec)
	}
	evs, _ := e.store.Events(context.Background(), rec.ID, 0)
	last := evs[len(evs)-1]
	if d, ok := last.Data.(events.RunFinishedData); !ok || d.Status != "cancelled" {
		t.Fatalf("last event %+v", last)
	}
	got, _ := e.store.GetRun(context.Background(), rec.ID)
	if got.Status != store.StatusCancelled {
		t.Fatalf("stored %+v", got)
	}
	e.noLeftovers()
}

func TestTimeout(t *testing.T) {
	e := newEnv(t, nil)
	sc := fix()
	sc.Block = true
	e.harness.Script = sc
	rec, _, err := e.run(TaskRequest{Timeout: 500 * time.Millisecond})
	if err == nil || rec.Status != store.StatusFailed || rec.Reason != ReasonTimeout {
		t.Fatalf("%v %+v", err, rec)
	}
}

func TestWorkerOnBlueprintFactory(t *testing.T) {
	bp := factoryYAML + `blueprint:
  worker: foreman
  start:
    to: triage
  stages:
    triage:
      worker: foreman
      prompt:
        file: prompts/triage.md
      to: end
`
	e := newEnv(t, map[string]string{"factory.yaml": bp, "prompts/triage.md": "Triage it.\n"})
	e.harness.Script = fix()
	// --worker runs that worker alone.
	rec, _, err := e.run(TaskRequest{Worker: "foreman", Deliver: "report"})
	if err != nil || rec.Status != store.StatusSucceeded || rec.Blueprint {
		t.Fatalf("%v %+v", err, rec)
	}
	if p := e.harness.Requests()[0].Prompt; strings.Contains(p, "Triage it.") {
		t.Errorf("--worker got the blueprint's stage prompt:\n%s", p)
	}
}

func TestPreflightFailure(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Script = fix()
	e.model.err = llm.ErrAuth
	rec, _, err := e.run(TaskRequest{})
	var pe *PreflightError
	if !errors.As(err, &pe) || rec != nil || !strings.Contains(err.Error(), "refused the token") {
		t.Fatalf("%v %+v", err, rec)
	}
	runs, _ := e.store.ListRuns(context.Background(), store.ListOptions{})
	if len(runs) != 0 {
		t.Fatal("a failed preflight created a run")
	}
	// The live view still saw it.
	e.noLeftovers()
}

func TestInvalidFactoryAndUsage(t *testing.T) {
	e := newEnv(t, nil)
	_, _, err := e.run(TaskRequest{Deliver: "carrier-pigeon"})
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("%v", err)
	}
	_, _, err = e.run(TaskRequest{Worker: "nobody"})
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("%v", err)
	}
	write(t, e.dir, map[string]string{"factory.yaml": "schemaVersion: 7\n"})
	_, _, err = e.run(TaskRequest{})
	var ife *InvalidFactoryError
	if !errors.As(err, &ife) {
		t.Fatalf("%v", err)
	}
}

func TestSecretsAndMasking(t *testing.T) {
	e := newEnv(t, map[string]string{"factory.yaml": strings.Replace(factoryYAML, "  runner: linux\n", "  runner: linux\n  secrets:\n    - API_KEY\n", 1)})
	if err := e.secrets.Set("API_KEY", "sup3r-s3cret-value"); err != nil {
		t.Fatal(err)
	}
	sc := fix()
	sc.Events = append(sc.Events, harness.Event{Kind: harness.EventMessage, Role: "assistant", Text: "the key is sup3r-s3cret-value"})
	sc.Commands = []string{`test "$API_KEY" = sup3r-s3cret-value`}
	e.harness.Script = sc
	rec, evs, err := e.run(TaskRequest{Deliver: "report"})
	if err != nil {
		t.Fatal(err)
	}
	if e.harness.Requests()[0].Env["API_KEY"] != "sup3r-s3cret-value" {
		t.Fatal("secret not passed to the session")
	}
	for _, ev := range evs {
		if d, ok := ev.Data.(events.MessageData); ok && strings.Contains(d.Text, "sup3r") {
			t.Fatalf("secret in a stored event: %+v", d)
		}
	}
	_ = rec
	// Missing secret: preflight fails.
	if err := e.secrets.Set("API_KEY", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.secrets.Remove("API_KEY"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.run(TaskRequest{}); err == nil || !strings.Contains(err.Error(), "API_KEY") {
		t.Fatalf("%v", err)
	}
}

func TestKeepSandbox(t *testing.T) {
	e := newEnv(t, nil)
	e.harness.Script = fix()
	rec, _, err := e.run(TaskRequest{Deliver: "report", KeepSandbox: true})
	if err != nil {
		t.Fatal(err)
	}
	if e.backend.Live() != 0 {
		t.Fatalf("%d containers left", e.backend.Live())
	}
	if !slices.Contains(e.backend.Volumes(), workspace.VolumesFor(rec.ID).Workspace) {
		t.Fatalf("volumes %v", e.backend.Volumes())
	}
	// The run's end still sweeps its containers, egress proxies and
	// networks, keeping only the volumes.
	if !slices.ContainsFunc(e.backend.Calls(), func(c fake.Call) bool { return c.Op == "SweepKeepVolumes" && c.Spec.RunID == rec.ID }) {
		t.Error("the run did not sweep its containers and networks")
	}
	_ = e.backend.Sweep(context.Background(), rec.ID)
}
