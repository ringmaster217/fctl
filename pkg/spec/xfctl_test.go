package spec_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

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
	if empty.StageXFctl(&spec.Stage{}) != (spec.DeliveryXFctl{}) {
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
