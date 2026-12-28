package spec_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
)

func TestDeliveryModes(t *testing.T) {
	got := spec.DeliveryModes()
	want := []spec.DeliveryMode{"report", "local", "draft-pr", "pr", "update-pr"}
	if !slices.Equal(got, want) {
		t.Errorf("DeliveryModes = %v", got)
	}
	if c := spec.ConfigurableDeliveryModes(); !slices.Equal(c, want[:4]) {
		t.Errorf("ConfigurableDeliveryModes = %v", c)
	}
	for _, m := range want {
		if p, ok := spec.ParseDeliveryMode(string(m)); !ok || p != m {
			t.Errorf("ParseDeliveryMode(%q) = %q, %v", m, p, ok)
		}
	}
	for _, s := range []string{"Draft-PR", "", "push"} {
		if _, ok := spec.ParseDeliveryMode(s); ok {
			t.Errorf("ParseDeliveryMode(%q) accepted", s)
		}
	}
	if spec.DeliveryUpdatePR.Configurable() || spec.DeliveryMode("push").Configurable() || !spec.DeliveryPR.Configurable() {
		t.Error("Configurable is wrong")
	}
}

func stageNamed(m spec.Map[*spec.Stage], name string) *spec.Stage {
	for _, e := range m {
		if e.Key == name {
			return e.Value
		}
		if s := stageNamed(e.Value.Stages.Value(), name); s != nil {
			return s
		}
	}
	return nil
}

func TestXFctlAccessors(t *testing.T) {
	f, _ := load(t, filepath.Join(validDir, "x-fctl"))
	x := f.XFctl()
	if x.DeliveryDefault.Value() != spec.DeliveryDraftPR || x.MaxStageVisits.Value() != 100 {
		t.Fatalf("factory x-fctl = %+v", x)
	}
	if x.DeliveryDefault.Pos().Line != 12 || x.DeliveryDefault.KeyPos().Line != 12 || x.MaxStageVisits.Pos().Line != 13 || x.Pos.Line != 11 {
		t.Errorf("positions: %+v", x)
	}
	if x.Delivery() != spec.DeliveryDraftPR || x.StageVisitLimit() != 100 {
		t.Error("Delivery or StageVisitLimit wrong")
	}
	for name, want := range map[string]spec.DeliveryMode{"foreman": "report", "builder": "draft-pr", "reviewer": ""} {
		w, ok := f.Worker(name)
		if !ok {
			t.Fatalf("no worker %s", name)
		}
		wx := f.WorkerXFctl(w)
		if wx.Delivery.Value() != want || wx.Delivery.IsSet() != (want != "") {
			t.Errorf("worker %s delivery = %v", name, wx.Delivery.Value())
		}
		if name == "reviewer" && wx.Pos != (diag.Pos{}) {
			t.Errorf("reviewer Pos = %+v, want zero", wx.Pos)
		}
	}
	bp, _ := f.Blueprint()
	for name, want := range map[string]spec.DeliveryMode{"triage": "report", "build": "pr", "implement": "local", "review": ""} {
		s := stageNamed(bp.Stages.Value(), name)
		if s == nil {
			t.Fatalf("no stage %s", name)
		}
		sx := f.StageXFctl(s)
		if sx.Delivery.Value() != want {
			t.Errorf("stage %s delivery = %q, want %q", name, sx.Delivery.Value(), want)
		}
		if sx.Pos.Line == 0 {
			t.Errorf("stage %s has no Pos", name)
		}
	}
}

func TestXFctlAccessorsBlueprint(t *testing.T) {
	f, _ := load(t, filepath.Join(validDir, "x-fctl"))
	bp, _ := f.Blueprint()
	stages := bp.Stages.Value()
	triage, lint, build, review := stageNamed(stages, "triage"), stageNamed(stages, "lint"), stageNamed(stages, "build"), stageNamed(stages, "review")

	bx := f.StageXFctl(build)
	if !bx.IsParallel() || bx.Parallel.Pos().Line != 75 || bx.IsReadOnly() || bx.Script.IsSet() {
		t.Errorf("build = %+v", bx)
	}
	if rx := f.StageXFctl(review); !rx.IsReadOnly() || rx.Parallel.IsSet() || rx.ReadOnly.KeyPos().Line != 68 {
		t.Errorf("review = %+v", rx)
	}
	lx := f.StageXFctl(lint)
	if lx.Script.Kind != spec.ScriptFile || lx.Script.File.Value() != "scripts/lint.sh" || lx.Script.File.Pos().Line != 52 || lx.Script.Pos.Line != 52 {
		t.Errorf("lint script = %+v", lx.Script)
	}
	if lx.ScriptTimeout() != spec.ScriptTimeoutDefault || lx.Timeout.IsSet() {
		t.Errorf("lint timeout = %v", lx.Timeout)
	}

	gates := triage.Gates.Value()
	gx := f.GateXFctl(gates[0].Value)
	if gx.Script.Kind != spec.ScriptInline || gx.Script.Command.Value() != "make smoke" || gx.Script.Command.KeyPos().Line != 28 {
		t.Errorf("smoke script = %+v", gx.Script)
	}
	if gx.ScriptTimeout() != 5*time.Minute || gx.Timeout.Pos().Line != 29 || gx.Pos.Line != 28 {
		t.Errorf("smoke = %+v", gx)
	}
	if ax := f.GateXFctl(build.Gates.Value()[0].Value); ax.Script.IsSet() || ax.Pos.Line != 73 {
		t.Errorf("approve = %+v", ax)
	}

	want := []struct {
		codes string
		line  int
		match []int
		miss  []int
	}{
		{"0", 33, []int{0}, []int{1, 255}},
		{"2, 3", 36, []int{2, 3}, []int{0, 4}},
		{"any", 39, []int{0, 7, 255}, nil},
	}
	for i, e := range triage.To.Value().Conditional {
		ex := f.EdgeXFctl(e)
		got, ok := ex.ExitCode.Get()
		if !ok || got.String() != want[i].codes || ex.ExitCode.Pos().Line != want[i].line {
			t.Errorf("edge %d = %+v", i, ex)
		}
		for _, c := range want[i].match {
			if !got.Match(c) {
				t.Errorf("edge %d does not match %d", i, c)
			}
		}
		for _, c := range want[i].miss {
			if got.Match(c) {
				t.Errorf("edge %d matches %d", i, c)
			}
		}
		if of := spec.EdgeXFctlOf(e.Ext); of.ExitCode.Value().String() != want[i].codes || of.ExitCode.Pos() != (diag.Pos{}) {
			t.Errorf("EdgeXFctlOf %d = %+v", i, of)
		}
	}

	// The value-only readers agree with the Factory accessors, without positions.
	if of := spec.StageXFctlOf(build.Ext); !of.IsParallel() || of.Delivery.Value() != spec.DeliveryPR || of.Parallel.Pos() != (diag.Pos{}) {
		t.Errorf("StageXFctlOf(build) = %+v", of)
	}
	if of := spec.StageXFctlOf(lint.Ext); of.Script.Kind != spec.ScriptFile || of.Script.Pos != (diag.Pos{}) {
		t.Errorf("StageXFctlOf(lint) = %+v", of)
	}
	if of := spec.GateXFctlOf(gates[0].Value.Ext); of.ScriptTimeout() != 5*time.Minute {
		t.Errorf("GateXFctlOf = %+v", of)
	}
	if of := spec.StageXFctlOf(nil); of != (spec.StageXFctl{}) {
		t.Errorf("StageXFctlOf(nil) = %+v", of)
	}
}

func TestParseExitCodes(t *testing.T) {
	for _, tc := range []struct {
		in   any
		want string
		ok   bool
	}{
		{"any", "any", true},
		{json.Number("0"), "0", true},
		{json.Number("255"), "255", true},
		{json.Number("4.0"), "4", true},
		{[]any{json.Number("1"), json.Number("2")}, "1, 2", true},
		{"ANY", "", false},
		{"0", "", false},
		{json.Number("256"), "", false},
		{json.Number("-1"), "", false},
		{json.Number("1.5"), "", false},
		{[]any{}, "", false},
		{[]any{json.Number("1"), json.Number("1")}, "", false},
		{[]any{json.Number("1"), "2"}, "", false},
		{true, "", false},
		{nil, "", false},
	} {
		got, ok := spec.ParseExitCodes(tc.in)
		if ok != tc.ok || (ok && got.String() != tc.want) {
			t.Errorf("ParseExitCodes(%#v) = %v, %v", tc.in, got, ok)
		}
	}
}

func TestParseTimeout(t *testing.T) {
	for in, want := range map[string]time.Duration{"90s": 90 * time.Second, "1h30m": 90 * time.Minute, "0s": 0, "-5m": 0, "soon": 0, "": 0, "30": 0} {
		got, ok := spec.ParseTimeout(in)
		if ok != (want > 0) || (ok && got != want) {
			t.Errorf("ParseTimeout(%q) = %v, %v", in, got, ok)
		}
	}
}

func TestXFctlAccessorsDefaults(t *testing.T) {
	f, _ := load(t, filepath.Join(validDir, "kitchen-sink"))
	x := f.XFctl()
	if x.Pos != (diag.Pos{}) || x.Delivery() != spec.DefaultDeliveryMode || x.StageVisitLimit() != 5 {
		t.Errorf("defaults = %+v", x)
	}
	inv, _, _, _ := pipeline(t, filepath.Join(validDir, "kitchen-sink"))
	empty, err := spec.Assemble(inv, nil)
	if err != nil {
		t.Fatal(err)
	}
	if empty.XFctl() != (spec.FactoryXFctl{}) {
		t.Error("empty factory has x-fctl")
	}
	if empty.StageXFctl(&spec.Stage{}) != (spec.StageXFctl{}) {
		t.Error("empty factory has stage x-fctl")
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		fp := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const lenientBase = `schemaVersion: "0.2.0"
name: fixture
repositories:
  - owner: acme
    name: app
workerDefaults:
  harness:
    type: claude-code
    model: claude-sonnet-4-5
`

func lenientFactory(t *testing.T, factoryX, workerX, stageX string) *spec.Factory {
	t.Helper()
	dir := writeTree(t, map[string]string{
		"factory.yaml": lenientBase + factoryX + `blueprint:
  worker: foreman
  start:
    to: triage
  stages:
    triage:
      worker: foreman
      prompt: Triage.
      to: end
` + stageX,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n" + workerX + "---\nx\n",
	})
	f, _ := load(t, dir)
	return f
}

// triageOf returns the triage stage of a lenientFactory.
func triageOf(t *testing.T, f *spec.Factory) *spec.Stage {
	t.Helper()
	bp, _ := f.Blueprint()
	s := stageNamed(bp.Stages.Value(), "triage")
	if s == nil {
		t.Fatal("no triage stage")
	}
	return s
}

func TestXFctlAccessorsLenient(t *testing.T) {
	f := lenientFactory(t,
		"x-fctl: {delivery: {default: update-pr}, maxStageVisits: 0}\n",
		"x-fctl: {delivery: draft_pr}\n",
		"      x-fctl: {delivery: {default: report}}\n")
	if x := f.XFctl(); x.DeliveryDefault.IsSet() || x.MaxStageVisits.IsSet() || x.Pos.Line == 0 {
		t.Errorf("factory = %+v", x)
	}
	w, _ := f.Worker("foreman")
	if f.WorkerXFctl(w).Delivery.IsSet() {
		t.Error("worker delivery read")
	}
	bp, _ := f.Blueprint()
	if f.StageXFctl(stageNamed(bp.Stages.Value(), "triage")).Delivery.IsSet() {
		t.Error("stage delivery read")
	}

	f = lenientFactory(t, "", "", "      x-fctl: {parallel: \"true\", readOnly: 1, script: {path: x}, timeout: soon}\n")
	if sx := f.StageXFctl(triageOf(t, f)); sx.Parallel.IsSet() || sx.ReadOnly.IsSet() || sx.Script.IsSet() || sx.Timeout.IsSet() || sx.Pos.Line == 0 {
		t.Errorf("invalid stage values read: %+v", sx)
	}
	f = lenientFactory(t, "", "", "      x-fctl: {script: \"  \", timeout: -1m}\n")
	if sx := f.StageXFctl(triageOf(t, f)); sx.Script.IsSet() || sx.Timeout.IsSet() {
		t.Errorf("blank script or negative timeout read: %+v", sx)
	}

	f = lenientFactory(t, "x-fctl: {maxStageVisits: 5.0}\n", "", "")
	if got := f.XFctl().MaxStageVisits; !got.IsSet() || got.Value() != 5 {
		t.Errorf("5.0 read as %v", got)
	}
	f = lenientFactory(t, "x-fctl: {maxStageVisits: 1000000}\n", "", "")
	if got := f.XFctl().StageVisitLimit(); got != 1000000 {
		t.Errorf("1000000 read as %v", got)
	}
	f = lenientFactory(t, "x-fctl:\n", "", "")
	if x := f.XFctl(); x.Pos.Line == 0 || x.DeliveryDefault.IsSet() || x.MaxStageVisits.IsSet() {
		t.Errorf("null = %+v", x)
	}
}

func TestTaskXFctl(t *testing.T) {
	f, _ := load(t, filepath.Join(validDir, "benchmarks"))
	task, ok := f.Task("stage-bench", "signed-off")
	if !ok {
		t.Fatal("no task")
	}
	x := f.TaskXFctl(task)
	if len(x.GateAnswers) != 1 || x.GateAnswers[0].Gate != "signoff" || x.GateAnswers[0].Answer != "approved" || x.GateAnswers[0].KeyPos.Line != 6 || x.Pos.Line != 5 {
		t.Fatalf("task x-fctl = %+v", x)
	}
	if m := x.Answers(); m["signoff"] != "approved" || len(m) != 1 {
		t.Errorf("answers %v", m)
	}
	plain, _ := f.Task("stage-bench", "cache-bug")
	if x := f.TaskXFctl(plain); len(x.GateAnswers) != 0 || x.Answers() != nil {
		t.Errorf("task without x-fctl = %+v", x)
	}
	if n := len(f.AllTasks()); n != 4 {
		t.Errorf("AllTasks = %d", n)
	}
}

func TestBacklogLabelDefault(t *testing.T) {
	if got := (spec.FactoryXFctl{}).Label(); got != spec.BacklogLabelDefault {
		t.Errorf("Label() = %q", got)
	}
}
