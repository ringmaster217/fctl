package spec_test

import (
	"slices"
	"testing"

	"github.com/ringmaster217/fctl/pkg/spec"
)

func stageOf(t *testing.T, ss spec.Map[*spec.Stage], name string) *spec.Stage {
	t.Helper()
	s, ok := ss.Get(name)
	if !ok {
		t.Fatalf("no stage %q in %v", name, ss.Keys())
	}
	return s
}

func TestKitchenSink(t *testing.T) {
	f, _ := load(t, validDir+"/kitchen-sink")

	bp, ok := f.Blueprint()
	if !ok || bp.IsExtends() {
		t.Fatalf("Blueprint = %v, %v", bp, ok)
	}
	stages := bp.Stages.Value()
	if got := stages.Keys(); !slices.Equal(got, []string{"triage", "build", "handoff"}) {
		t.Errorf("stage order = %v", got)
	}
	triage, build, handoff := stageOf(t, stages, "triage"), stageOf(t, stages, "build"), stageOf(t, stages, "handoff")
	nested := build.Stages.Value()
	if got := nested.Keys(); !slices.Equal(got, []string{"plan", "code"}) {
		t.Errorf("nested stage order = %v", got)
	}
	plan, code := stageOf(t, nested, "plan"), stageOf(t, nested, "code")
	for _, tt := range []struct {
		s    *spec.Stage
		kind spec.StageKind
	}{{triage, spec.StageLeaf}, {build, spec.StageScope}, {handoff, spec.StageLeaf}, {plan, spec.StageLeaf}} {
		if tt.s.Kind != tt.kind {
			t.Errorf("stage %s kind = %d, want %d", tt.s.Name, tt.s.Kind, tt.kind)
		}
	}
	if build.NamePos.Line != build.Pos.Line-1 || build.NamePos.Pointer != "/blueprint/stages/build" {
		t.Errorf("build NamePos = %+v, Pos = %+v", build.NamePos, build.Pos)
	}

	if p := triage.Prompt.Value(); p.Kind != spec.PromptFile || p.File.Value() != "stages/triage.md" {
		t.Errorf("triage prompt = %+v", p)
	}
	if p := plan.Prompt.Value(); p.Kind != spec.PromptInline || p.Text.Value() != "Plan the change." {
		t.Errorf("plan prompt = %+v", p)
	}
	to := triage.To.Value()
	if to.Kind != spec.EdgeConditional || len(to.Targets()) != 2 || to.Targets()[0].Value() != "build" || to.Targets()[1].Value() != "handoff" {
		t.Errorf("triage.to = %+v", to)
	}
	if to := code.To.Value(); to.Kind != spec.EdgeSingle || to.Targets()[0].Value() != "end" {
		t.Errorf("code.to = %+v", to)
	}

	gates := plan.Gates.Value()
	gate, _ := gates.Lookup("plan_signoff")
	if gate.Value.Name != "plan_signoff" || gate.KeyPos.Line == 0 || gate.KeyPos.Line != gate.Value.Pos.Line-1 {
		t.Errorf("gate = %+v", gate)
	}
	if p := gate.Value.Prompt.Pos(); p.Pointer != "/blueprint/stages/build/stages/plan/gates/plan_signoff/prompt" || p.Line != gate.KeyPos.Line+2 {
		t.Errorf("gate prompt pos = %+v", p)
	}

	m := f.Manifest()
	if h := m.WorkerDefaults.Value().Harness.Value(); h.Role != spec.HarnessDefault {
		t.Errorf("workerDefaults harness role = %d", h.Role)
	}
	builder, _ := f.Worker("builder")
	if builder.Harness.Value().Role != spec.HarnessOverride {
		t.Errorf("builder harness role = %d", builder.Harness.Value().Role)
	}
	suite, _ := f.Suite("build")
	cfg := suite.Configurations.Value()[0].Workers.Value()[0]
	if cfg.Harness.Value().Role != spec.HarnessVariant {
		t.Errorf("configuration harness role = %d", cfg.Harness.Value().Role)
	}

	foreman, _ := f.Worker("foreman")
	if !foreman.Runner.IsNull() || !builder.Description.IsNull() || !builder.Harness.Value().Auth.IsNull() {
		t.Error("null fields were not kept as null")
	}
	if !foreman.IsForeman() || builder.Role() != "implement" {
		t.Errorf("roles = %s, %s", foreman.Role(), builder.Role())
	}
	if p := foreman.WorkerRole.Pos(); p.Line != 3 || p.File != "workers/foreman/worker.md" {
		t.Errorf("workerRole pos = %+v", p)
	}
	if foreman.BodyPos.Line != 8 || foreman.Body != "You coordinate the work.\n" {
		t.Errorf("body at line %d: %q", foreman.BodyPos.Line, foreman.Body)
	}

	intake, _ := f.Automation("intake")
	trig := intake.Triggers.Value()[0]
	if _, ok := trig.Filter.Value()["x-not-an-extension"]; !ok {
		t.Errorf("filter = %v", trig.Filter.Value())
	}
	if _, ok := trig.Ext.Get("x-acme"); !ok || len(trig.Ext) != 1 {
		t.Errorf("trigger ext = %v", trig.Ext)
	}
	if intake.Enabled.Or(true) || !intake.DisplayName.IsNull() {
		t.Error("intake enabled/displayName wrong")
	}

	task, _ := f.Task("build", "fix-retry")
	pins := task.StartingRepoRefs.Value()
	sha := "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	if p := pins[0]; p.Form != spec.PinShorthand || p.Host != "github.com" || p.Owner.Value() != "acme" || p.Repo.Value() != "app" || p.Ref.Value() != sha {
		t.Errorf("shorthand pin = %+v", p)
	}
	if p := pins[1]; p.Form != spec.PinObject || p.Owner.Value() != "acme/platform" || len(p.Ext) != 1 {
		t.Errorf("object pin = %+v", p)
	}
	if got := f.Tasks("build"); len(got) != 2 || got[0].Slug != "add-flag" {
		t.Errorf("Tasks = %v", got)
	}

	linux, _ := f.Runner("linux")
	if linux.OS() != "linux" || linux.Platform.Value().Linux.Value().DockerImage.Value() != "node:22-bookworm" {
		t.Errorf("runner = %+v", linux)
	}
	if s, _ := f.Scorer("quality"); s.Target() != spec.TargetStage || s.Body != "# Rubric\n\nApprove only merge-ready diffs.\n" {
		t.Errorf("scorer target %d body %q", s.Target(), s.Body)
	}
	if suite.Target() != spec.TargetStage {
		t.Errorf("suite target = %d", suite.Target())
	}

	var skills []string
	for _, e := range f.Skills() {
		skills = append(skills, e.Path)
	}
	if !slices.Equal(skills, []string{"skills/lint/SKILL.md", "workers/builder/skills/go/SKILL.md"}) {
		t.Errorf("Skills = %v", skills)
	}
	if !f.Exists(spec.KindRunner, "linux") || f.Exists(spec.KindRunner, "nope") || !f.Complete(spec.KindWorker) || len(f.Missing()) != 0 {
		t.Error("Exists/Complete/Missing wrong")
	}
	if got := f.StagePrompts(); len(got) != 1 {
		t.Errorf("StagePrompts = %v", got)
	}
}

func TestSpecOnly(t *testing.T) {
	f, _ := load(t, decodeDir+"/spec-only")
	m := f.Manifest()

	if _, ok := m.MCPServers.Value().Get("x-internal"); !ok {
		t.Error("server x-internal is not a server")
	}
	if _, ok := m.Ext.Get("x-internal"); ok {
		t.Error("server x-internal leaked into Manifest.Ext")
	}
	bp, _ := f.Blueprint()
	stages := bp.Stages.Value()
	if _, ok := stages.Get("x-review"); !ok {
		t.Error("stage x-review is missing")
	}
	if _, ok := bp.Ext.Get("x-review"); ok || len(bp.Ext) != 1 {
		t.Errorf("blueprint ext = %v", bp.Ext)
	}
	eng := stageOf(t, stages, "engineering")
	if eng.Kind != spec.StageImport {
		t.Errorf("engineering kind = %d", eng.Kind)
	}
	notes, _ := eng.Params.Value().Get("triage")
	n, _ := notes.Get("notes")
	if n.Kind != spec.ParamText || !n.Value.IsSet() || n.Value.Value() != "" {
		t.Errorf("params.triage.notes = %+v", n)
	}
	if mode, _ := notes.Get("mode"); mode.Kind != spec.ParamString || mode.Value.Value() != "fast" {
		t.Errorf("params.triage.mode = %+v", mode)
	}
	spec1, _ := eng.GateOverrides.Value().Get("spec")
	if so, _ := spec1.Get("signoff"); !so.IsNull() {
		t.Errorf("signoff = %v", so.State())
	}
	if extra, _ := spec1.Get("extra"); !extra.IsSet() || !extra.Value().When.IsSet() || extra.Value().When.Value() != "" {
		t.Errorf("extra = %+v", extra)
	}
	if v, _ := eng.Staffing.Value().Get("foreman"); v.Value() != "reviewer" {
		t.Errorf("staffing = %v", eng.Staffing.Value())
	}

	mac, _ := f.Runner("mac")
	shape := mac.InstanceShape.Value()
	if shape.VCPUs.Value() != 4 || shape.MemoryGB.Value() != 16 {
		t.Errorf("shape = %+v", shape)
	}
	if cmds := mac.SetupCommands.Value(); len(cmds) != 2 || !cmds[1].IsNull() || cmds[0].Value() != "brew update" {
		t.Errorf("setupCommands = %v", cmds)
	}
	if mac.OS() != "macos" || !mac.Capabilities.Value().ComputerUse.Value() {
		t.Error("mac runner wrong")
	}
	if win, _ := f.Runner("windows"); win.OS() != "windows" {
		t.Error("windows runner wrong")
	}

	reviewer, _ := f.Worker("reviewer")
	if reviewer.Body != "" || reviewer.Role() != "custom" || !reviewer.WorkerRole.IsNull() {
		t.Errorf("reviewer body %q role %q", reviewer.Body, reviewer.Role())
	}
	if !reviewer.NetworkPolicy.IsNull() || !reviewer.Hooks.IsSet() || len(reviewer.Hooks.Value()) != 0 {
		t.Error("reviewer networkPolicy/hooks wrong")
	}
	builder, _ := f.Worker("builder")
	if builder.Role() != "custom" || !builder.WorkerRole.IsAbsent() {
		t.Errorf("builder role %q", builder.Role())
	}
	foreman, _ := f.Worker("foreman")
	if !foreman.SpawnableBy.IsSet() || len(foreman.SpawnableBy.Value()) != 0 {
		t.Errorf("foreman spawnableBy = %v", foreman.SpawnableBy.State())
	}
	if !foreman.Harness.Value().Type.IsNull() {
		t.Error("foreman harness.type is not null")
	}

	hook := m.Hooks.Value()[1]
	if x, ok := hook.Ext.Get("x-acme"); !ok || !x.IsNull() {
		t.Errorf("hook x-acme = %v, %v", x, ok)
	}
	if !m.NetworkPolicy.IsSet() {
		t.Error("networkPolicy: {} is not set")
	}
	if !m.Description.IsNull() {
		t.Error("description is not null")
	}

	task, _ := f.Suite("task")
	if task.Target() != spec.TargetTask {
		t.Errorf("suite target = %d", task.Target())
	}
	if s, _ := f.Scorer("task"); s.Target() != spec.TargetTask || s.SamplingRate.Value() != 0 {
		t.Errorf("scorer = %+v", s.Target())
	}
	auto, _ := f.Automation("defaults")
	if auto.Body != "" || !auto.Model.IsNull() || !auto.RequiredRepos.IsSet() {
		t.Error("defaults automation wrong")
	}
}

func TestBlueprintExtends(t *testing.T) {
	f, _ := load(t, decodeDir+"/blueprint-extends")
	bp, ok := f.Blueprint()
	if !ok || !bp.IsExtends() {
		t.Fatalf("Blueprint = %+v, %v", bp, ok)
	}
	if bp.Worker.IsSet() || bp.Start.IsSet() || bp.Stages.IsSet() {
		t.Error("an extends blueprint has an inline scope")
	}
	if got, _ := bp.Workers.Value().Get("warp/core/task-worker"); got.Value() != "foreman" {
		t.Errorf("workers = %v", bp.Workers.Value())
	}
	params, _ := bp.Params.Value().Get("implement")
	if style, _ := params.Get("style"); style.Kind != spec.ParamText || style.Value.Value() != "Small diffs." {
		t.Errorf("params = %+v", style)
	}
	gate, _ := bp.GateOverrides.Value().Get("spec")
	if so, _ := gate.Get("signoff"); !so.IsSet() || so.Value().Prompt.Value() != "Approve the spec?" {
		t.Errorf("gateOverrides = %+v", so)
	}
	h := f.Manifest().WorkerDefaults.Value().Harness.Value()
	if !h.Model.IsSet() || h.Model.Value() != "" || !h.ReasoningLevel.IsNull() {
		t.Errorf("harness = %+v", h)
	}
}

func TestMinimal(t *testing.T) {
	f, _ := load(t, decodeDir+"/minimal")
	w, _ := f.Worker("foreman")
	if w.Body != "" || w.Pos.Line != 1 || w.Extends.IsSet() {
		t.Errorf("empty worker = %+v", w)
	}
	if _, ok := f.Blueprint(); ok {
		t.Error("minimal factory has a blueprint")
	}
	if hook, _ := f.Webhook("hook"); hook.Enabled.Or(true) != true || hook.AuthMode.Or("token") != "token" {
		t.Error("defaults wrong")
	}
}
