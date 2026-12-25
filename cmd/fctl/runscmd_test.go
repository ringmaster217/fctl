package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/internal/golden"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/store/sqlite"
)

const (
	failedRunID  = "0bcdefghjkmnpqrs"
	runningRunID = "0cdefghjkmnpqrst"
)

// fillStore writes three runs to a store in a new state directory: the
// succeeded run of the fctl run goldens, a failed one and a running one.
func fillStore(t *testing.T) string {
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
	start := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	ok := succeededRecord()
	ok.FactoryDir, ok.FactoryCommit, ok.FactoryDirty = "/src/widget-factory", "3dcf3b2a91c04e7f8d2b", true
	ok.SessionID = "5d1c0a8e-2f4b-4c1e-9a77-0e6b1f2d3c4a"
	ok.Bases = []store.Base{{Repo: "acme/widget", Dir: "widget", Branch: "main", SHA: "9f8e7d6c5b4a", Work: "fctl/0abcdef"}}
	ok.Delivery.Report = "Updated the stale fixture."
	add(t, st, ok, scriptedRun(), start)
	writeArtifact(t, st, ok.ID, store.ArtifactSetupLog, "$ npm ci\nadded 12 packages\n")
	writeArtifact(t, st, ok.ID, store.ArtifactTranscript, `{"type":"system","subtype":"init"}`+"\n"+`{"type":"result","subtype":"success"}`+"\n")

	bad := &store.Run{ID: failedRunID, Factory: "widget factory", FactoryDir: "/src/widget-factory", Task: "Upgrade the build\nto Node 24",
		TaskSource: "file task.md", Worker: "builder", Mode: "local", ModeSource: "--deliver", Status: store.StatusFailed, Reason: "setup-failed",
		Error: "setup command 1 (npm ci) exited 7; the egress proxy denied registry.npmjs.org",
		Hint:  "If the stage needs registry.npmjs.org, add it to networkPolicy.allowedHosts, on the worker or the factory. docs/network.md lists the hosts common toolchains need.",
		Docs:  "docs/troubleshooting.md#egress-denied", Phase: "setup", StartedAt: start.Add(time.Hour), EndedAt: start.Add(time.Hour + 21*time.Second)}
	ph := func(t events.Type, p events.Phase, e string) events.Event {
		return events.Event{Type: t, Data: events.PhaseData{Phase: p, Error: e}}
	}
	add(t, st, bad, []events.Event{
		{Type: events.RunStarted, Data: events.RunStartedData{Factory: bad.Factory, Worker: bad.Worker, Mode: bad.Mode, ModeSource: bad.ModeSource, Task: bad.Task}},
		ph(events.PhaseStarted, events.PhasePreflight, ""), ph(events.PhaseFinished, events.PhasePreflight, ""),
		ph(events.PhaseStarted, events.PhaseClone, ""), ph(events.PhaseFinished, events.PhaseClone, ""),
		{Type: events.EgressStarted, Data: events.EgressStartedData{Container: events.EgressAgent, Tag: store.ArtifactEgress, Policy: "5c0ffee1d00d",
			Allowed: []string{"api.anthropic.com", "github.com"}, Source: "workers/builder/worker.md:3:1 (worker builder)", Platform: []string{"api.anthropic.com"}}},
		ph(events.PhaseStarted, events.PhaseSetup, ""),
		{Type: events.SetupOutput, Data: events.OutputData{Index: 0, Command: "npm ci", Stream: "stderr", Line: "npm ERR! missing lockfile"}},
		{Type: events.EgressDenied, Data: events.EgressDeniedData{Container: events.EgressAgent, Tag: store.ArtifactEgress, Host: "registry.npmjs.org", Port: 443, Rule: "not-listed", Count: 2}},
		ph(events.PhaseFailed, events.PhaseSetup, bad.Error),
		{Type: events.RunFinished, Data: events.RunFinishedData{Status: "failed", Reason: bad.Reason, Error: bad.Error}},
	}, bad.StartedAt)
	var log strings.Builder
	for i := 1; i <= 14; i++ {
		log.WriteString("npm verbose line " + string(rune('a'+i-1)) + "\n")
	}
	log.WriteString("npm ERR! missing lockfile\n")
	writeArtifact(t, st, bad.ID, store.ArtifactSetupLog, log.String())
	writeArtifact(t, st, bad.ID, store.ArtifactEgress, strings.Join([]string{
		`{"time":"2026-12-21T11:00:09Z","tag":"egress.jsonl","role":"agent","policy":"5c0ffee1d00d","method":"CONNECT","host":"api.anthropic.com","port":443,"allowed":true,"rule":"platform"}`,
		`{"time":"2026-12-21T11:00:10Z","tag":"egress.jsonl","role":"agent","policy":"5c0ffee1d00d","method":"CONNECT","host":"registry.npmjs.org","port":443,"allowed":false,"rule":"not-listed"}`,
		`{"time":"2026-12-21T11:00:11Z","tag":"egress.jsonl","role":"agent","policy":"5c0ffee1d00d","method":"CONNECT","host":"registry.npmjs.org","port":443,"allowed":false,"rule":"not-listed"}`,
	}, "\n")+"\n")

	live := &store.Run{ID: runningRunID, Factory: "widget factory", Task: "Answer a question", TaskSource: "stdin", Worker: "foreman",
		Mode: "report", ModeSource: "worker x-fctl.delivery", Status: store.StatusRunning, Phase: "agent", StartedAt: start.Add(2 * time.Hour)}
	add(t, st, live, []events.Event{
		{Type: events.RunStarted, Data: events.RunStartedData{Factory: live.Factory, Worker: live.Worker, Mode: live.Mode, ModeSource: live.ModeSource, Task: live.Task}},
		ph(events.PhaseStarted, events.PhaseAgent, ""),
	}, live.StartedAt)
	return dir
}

func add(t *testing.T, st store.Store, r *store.Run, evs []events.Event, start time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := st.CreateRun(ctx, r); err != nil {
		t.Fatal(err)
	}
	for i := range evs {
		evs[i].RunID, evs[i].Seq, evs[i].Time = r.ID, int64(i+1), start.Add(time.Duration(i)*3*time.Second)
	}
	if err := st.AppendEvents(ctx, evs...); err != nil {
		t.Fatal(err)
	}
}

func writeArtifact(t *testing.T, st store.Store, id, name, body string) {
	t.Helper()
	w, err := st.CreateArtifact(context.Background(), id, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRunsGolden(t *testing.T) {
	dir := fillStore(t)
	for _, c := range []struct {
		name string
		args []string
	}{
		{"list", []string{"runs", "list"}},
		{"list-failed", []string{"runs", "list", "--status", "failed,cancelled"}},
		{"list-limit", []string{"runs", "list", "--limit", "1"}},
		{"show", []string{"runs", "show", "0ab"}},
		{"show-failed", []string{"runs", "show", "0bcdefg"}},
		{"show-running", []string{"runs", "show", runningRunID}},
		{"logs", []string{"runs", "logs", "0abc"}},
		{"logs-failed", []string{"runs", "logs", "0b"}},
		{"logs-raw", []string{"runs", "logs", "0a", "--raw"}},
		{"logs-egress", []string{"runs", "logs", "0b", "--egress"}},
	} {
		for _, format := range []string{"text", "json"} {
			if c.name == "logs-raw" && format == "json" {
				continue // --raw prints the transcript as it is
			}
			t.Run(c.name+"/"+format, func(t *testing.T) {
				code, out, errs := runIn(t, "", append([]string{"--state-dir", dir, "--output", format}, c.args...)...)
				if code != 0 || errs != "" {
					t.Fatalf("exit %d: %s", code, errs)
				}
				if format == "json" {
					for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
						if !json.Valid([]byte(l)) && !json.Valid([]byte(out)) {
							t.Fatalf("not JSON: %s", l)
						}
					}
				}
				ext := ".txt"
				if format == "json" {
					ext = ".json"
				}
				golden.Assert(t, filepath.Join("testdata", "runs", c.name+ext), []byte(out))
			})
		}
	}
}

func TestRunsErrors(t *testing.T) {
	dir := fillStore(t)
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"runs", "show", "zzz"}, 1, `no run "zzz"`},
		{[]string{"runs", "show", "0"}, 2, "matches several runs"},
		{[]string{"runs", "logs", "0b", "--raw"}, 1, "has no transcript"},
		{[]string{"runs", "logs", "0a", "--raw", "-f"}, 2, "cannot be used together"},
		{[]string{"runs", "list", "--status", "done"}, 2, "use running, awaiting_gate, succeeded"},
		{[]string{"runs", "show"}, 2, "accepts 1 arg"},
	} {
		code, _, errs := runIn(t, "", append([]string{"--state-dir", dir}, c.args...)...)
		if code != c.code || !strings.Contains(errs, c.err) {
			t.Errorf("%v: exit %d %q", c.args, code, errs)
		}
	}
	empty := t.TempDir()
	if code, out, _ := runIn(t, "", "--state-dir", empty, "runs", "list"); code != 0 || out != "no runs\n" {
		t.Errorf("empty list: %d %q", code, out)
	}
	if code, out, _ := runIn(t, "", "--state-dir", empty, "--output", "json", "runs", "list"); code != 0 || !strings.Contains(out, `"runs": []`) {
		t.Errorf("empty list json: %d %q", code, out)
	}
}

// TestRunsLogsFollow follows a running run while another goroutine finishes it.
func TestRunsLogsFollow(t *testing.T) {
	dir := fillStore(t)
	old := followInterval
	followInterval = 10 * time.Millisecond
	t.Cleanup(func() { followInterval = old })
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(50 * time.Millisecond)
		ctx := context.Background()
		st, err := sqlite.Open(ctx, dir)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = st.Close() }()
		at := time.Date(2026, 12, 21, 12, 1, 0, 0, time.UTC)
		err = st.AppendEvents(ctx,
			events.Event{RunID: runningRunID, Seq: 3, Time: at, Type: events.HarnessMessage, Data: events.MessageData{Role: "assistant", Text: "42"}},
			events.Event{RunID: runningRunID, Seq: 4, Time: at, Type: events.RunFinished, Data: events.RunFinishedData{Status: "succeeded"}})
		if err != nil {
			t.Error(err)
		}
	}()
	code, out, errs := runIn(t, "", "--state-dir", dir, "runs", "logs", "-f", "0c")
	<-done
	if code != 0 || !strings.Contains(out, "12:01:00  assistant: 42") || !strings.Contains(out, "succeeded") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
}
