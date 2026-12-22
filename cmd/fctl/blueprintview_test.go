package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

// The stores in testdata/stores are runs of the engine's tests (README
// branches with a revision, a run paused at a gate and then resumed, a
// parallel scope, a script loop), written by
// `FCTL_UPDATE_STORES=1 go test ./pkg/engine/`.
var blueprintStores = []string{"readme", "paused", "resumed", "parallel", "script"}

type storeDump struct {
	Run    *store.Run     `json:"run"`
	Events []events.Event `json:"events"`
}

func readDump(t *testing.T, name string) storeDump {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "stores", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var d storeDump
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

// blueprintStateDir fills a store in a new state directory with the
// blueprint runs.
func blueprintStateDir(t *testing.T) string {
	t.Helper()
	old := displayLoc
	displayLoc = time.UTC
	t.Cleanup(func() { displayLoc = old })
	dir := t.TempDir()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for _, name := range blueprintStores {
		d := readDump(t, name)
		if err := st.CreateRun(ctx, d.Run); err != nil {
			t.Fatal(err)
		}
		if err := st.AppendEvents(ctx, d.Events...); err != nil {
			t.Fatal(err)
		}
	}
	writeArtifact(t, st, "1readme000000000", store.AttemptArtifact(2, "spec", store.KindTranscript),
		`{"type":"system","subtype":"init","session_id":"child"}`+"\n"+`{"type":"result","subtype":"success"}`+"\n")
	return dir
}

func TestBlueprintRunsGolden(t *testing.T) {
	dir := blueprintStateDir(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"list", []string{"runs", "list"}},
		{"list-awaiting", []string{"runs", "list", "--status", "awaiting_gate"}},
		{"show-readme", []string{"runs", "show", "1readme"}},
		{"show-paused", []string{"runs", "show", "1gate00"}},
		{"show-resumed", []string{"runs", "show", "1back00"}},
		{"show-parallel", []string{"runs", "show", "1fan000"}},
		{"show-script", []string{"runs", "show", "1test00"}},
		{"logs-readme", []string{"runs", "logs", "1readme"}},
		{"logs-spec", []string{"runs", "logs", "1readme", "--stage", "spec"}},
		{"logs-attempt", []string{"runs", "logs", "1readme", "--attempt", "2"}},
	} {
		for _, format := range []string{"text", "json"} {
			if strings.HasPrefix(c.name, "logs") && format == "json" && c.name != "logs-spec" {
				continue
			}
			t.Run(c.name+"-"+format, func(t *testing.T) {
				code, out, errs := runIn(t, "", append([]string{"--state-dir", dir, "--output", format}, c.args...)...)
				if code != 0 {
					t.Fatalf("exit %d: %s", code, errs)
				}
				ext := ".txt"
				if format == "json" {
					ext = ".json"
				}
				golden.Assert(t, filepath.Join("testdata", "runs", "bp-"+c.name+ext), []byte(out))
			})
		}
	}
}

func TestBlueprintRunsLogsPicks(t *testing.T) {
	dir := blueprintStateDir(t)
	code, out, errs := runIn(t, "", "--state-dir", dir, "runs", "logs", "1readme", "--stage", "spec", "--attempt", "2", "--raw")
	if code != 0 || !strings.Contains(out, `"session_id":"child"`) {
		t.Fatalf("exit %d: %q %q", code, out, errs)
	}
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"--stage", "deploy"}, 1, "stage deploy did not run in run 1readme (stages that ran: triage, spec, implement, handoff)"},
		{[]string{"--attempt", "9"}, 1, "run 1readme has no attempt 9"},
		{[]string{"--stage", "triage", "--attempt", "2"}, 1, "has no attempt 2 of stage triage"},
		{[]string{"--stage", "triage", "--raw"}, 1, "attempt 1 of run 1readme has no transcript"},
		{[]string{"--stage", "spec", "-f"}, 2, "cannot be used with -f"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--state-dir", dir, "runs", "logs", "1readme"}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q", c.args, code, errs)
		}
	}
}

// liveOutput renders the live view's output readably: every redraw of the
// status line starts a "| " line.
func liveOutput(evs []events.Event) string {
	var buf bytes.Buffer
	n := 0
	start := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	v := startLiveView(&buf, func() time.Time { n++; return start.Add(time.Duration(n) * time.Second) }, 0)
	for _, ev := range evs {
		v.event(ev)
	}
	v.done()
	return strings.ReplaceAll(buf.String(), "\r\x1b[K", "\n| ") + "\n"
}

func TestBlueprintViewsGolden(t *testing.T) {
	for _, name := range blueprintStores {
		t.Run(name, func(t *testing.T) {
			evs := readDump(t, name).Events
			var lines bytes.Buffer
			lv := &lineView{w: &lines}
			for _, ev := range evs {
				lv.event(ev)
			}
			golden.Assert(t, filepath.Join("testdata", "run", "bp-"+name+".lines"), lines.Bytes())
			golden.Assert(t, filepath.Join("testdata", "run", "bp-"+name+".live"), []byte(liveOutput(evs)))
			if name == "readme" {
				var js bytes.Buffer
				jv := &jsonView{w: &js}
				for _, ev := range evs {
					jv.event(ev)
				}
				golden.Assert(t, filepath.Join("testdata", "run", "bp-"+name+".ndjson"), js.Bytes())
			}
		})
	}
}
