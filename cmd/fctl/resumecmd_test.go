package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/engine"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/store"
)

func TestRunsResumeFlags(t *testing.T) {
	dir := fillStore(t)
	file := filepath.Join(t.TempDir(), "answer.md")
	if err := os.WriteFile(file, []byte("\n  from a file  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		stdin string
		args  []string
		want  engine.ResumeOptions
	}{
		{"plain", "", nil, engine.ResumeOptions{}},
		{"answer", "", []string{"--answer", "yes, ship it"}, engine.ResumeOptions{Answer: &engine.Answer{Text: "yes, ship it", Source: events.AnswerFlag}}},
		{"file", "", []string{"--answer-file", file}, engine.ResumeOptions{Answer: &engine.Answer{Text: "from a file", Source: events.AnswerFile}}},
		{"stdin", "  piped answer\n", []string{"--answer-file", "-"}, engine.ResumeOptions{Answer: &engine.Answer{Text: "piped answer", Source: events.AnswerFile}}},
		{"others", "", []string{"--allow-factory-change", "--timeout", "5m", "--keep-sandbox"},
			engine.ResumeOptions{AllowFactoryChange: true, Timeout: 5 * time.Minute, KeepSandbox: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeRunner{rec: succeededRecord()}
			useRunner(t, f)
			args := append([]string{"--state-dir", dir, "runs", "resume", "0bc"}, c.args...)
			code, _, errs := runIn(t, c.stdin, args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errs)
			}
			if f.resumed != failedRunID {
				t.Fatalf("resumed %q", f.resumed)
			}
			got := f.opts
			if (got.Answer == nil) != (c.want.Answer == nil) || got.Answer != nil && *got.Answer != *c.want.Answer {
				t.Fatalf("answer %+v, want %+v", got.Answer, c.want.Answer)
			}
			got.Answer, c.want.Answer = nil, nil
			if got != c.want {
				t.Fatalf("options %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestRunsResumeErrors(t *testing.T) {
	dir := fillStore(t)
	empty := filepath.Join(t.TempDir(), "empty.md")
	if err := os.WriteFile(empty, []byte("\n \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	paused := succeededRecord()
	paused.Status, paused.Gate = store.StatusAwaitingGate, "spec.schema_signoff"
	failedRec := succeededRecord()
	failedRec.Status, failedRec.Reason = store.StatusFailed, "agent-failed"
	for _, c := range []struct {
		name string
		args []string
		f    *fakeRunner
		code int
		want string
	}{
		{"both answers", []string{"0bc", "--answer", "a", "--answer-file", empty}, &fakeRunner{}, 2, "none of the others can be"},
		{"empty answer", []string{"0bc", "--answer", "  "}, &fakeRunner{}, 2, "--answer is empty"},
		{"empty file", []string{"0bc", "--answer-file", empty}, &fakeRunner{}, 2, "is empty"},
		{"unknown run", []string{"zzz"}, &fakeRunner{}, 1, "no run"},
		{"no id", nil, &fakeRunner{}, 2, "accepts 1 arg"},
		{"not resumable", []string{"0ab"}, &fakeRunner{err: errors.Join(engine.ErrNotResumable, errors.New("run 0abcdef succeeded; there is nothing to resume"))}, 1, "nothing to resume"},
		{"factory changed", []string{"0bc"}, &fakeRunner{err: errors.Join(engine.ErrFactoryChanged, errors.New("the factory changed since run 0bcdefg started"))}, 1, "factory changed"},
		{"locked", []string{"0cd"}, &fakeRunner{err: errors.Join(engine.ErrUsage, errors.New("run 0cdefgh is still running in another fctl process"))}, 2, "still running"},
		{"paused again", []string{"0bc"}, &fakeRunner{rec: paused, err: engine.ErrPaused}, 3, "fctl runs resume 0abcdef --answer"},
		{"fails again", []string{"0bc"}, &fakeRunner{rec: failedRec, err: errors.New("agent exited 1")}, 1, "failed (agent-failed)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			useRunner(t, c.f)
			code, _, errs := runIn(t, "", append([]string{"--state-dir", dir, "runs", "resume"}, c.args...)...)
			if code != c.code || !strings.Contains(errs, c.want) {
				t.Fatalf("exit %d, want %d; stderr %q does not contain %q", code, c.code, errs, c.want)
			}
		})
	}
}

func TestRunsCancel(t *testing.T) {
	dir := fillStore(t)
	cancelled := succeededRecord()
	cancelled.ID, cancelled.Status, cancelled.Reason = runningRunID, store.StatusCancelled, engine.ReasonCancelledByUser
	f := &fakeRunner{rec: cancelled}
	useRunner(t, f)
	code, out, errs := runIn(t, "", "--state-dir", dir, "runs", "cancel", "0cd")
	if code != 0 || f.cancelled != runningRunID || out != "run 0cdefgh is cancelled; its volumes are removed\n" {
		t.Fatalf("exit %d, cancelled %q, out %q, err %q", code, f.cancelled, out, errs)
	}

	f = &fakeRunner{err: errors.Join(engine.ErrUsage, errors.New("run 0abcdef succeeded; there is nothing to cancel"))}
	useRunner(t, f)
	if code, _, errs := runIn(t, "", "--state-dir", dir, "runs", "cancel", "0ab"); code != 1 || !strings.Contains(errs, "nothing to cancel") {
		t.Fatalf("exit %d: %q", code, errs)
	}
	if code, _, errs := runIn(t, "", "--state-dir", dir, "runs", "cancel", "zzz"); code != 1 || !strings.Contains(errs, "no run") {
		t.Fatalf("exit %d: %q", code, errs)
	}
}
