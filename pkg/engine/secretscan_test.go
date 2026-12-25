package engine

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/internal/gittest"
	"github.com/ringmaster217/fctl/pkg/events"
	hfake "github.com/ringmaster217/fctl/pkg/harness/fake"
	"github.com/ringmaster217/fctl/pkg/store"
)

const diffSecret = "sup3r-s3cret-value"

// secretEnv is a foreman with the API_KEY secret.
func secretEnv(t *testing.T, extra map[string]string) *env {
	t.Helper()
	files := map[string]string{"factory.yaml": strings.Replace(factoryYAML, "  runner: linux\n", "  runner: linux\n  secrets:\n    - API_KEY\n", 1)}
	for k, v := range extra {
		files[k] = v
	}
	e := newEnv(t, files)
	if err := e.secrets.Set("API_KEY", diffSecret); err != nil {
		t.Fatal(err)
	}
	return e
}

// writesFile is fix() that also writes path with content.
func writesFile(path, content string) hfake.Script {
	s := fix()
	s.Files = append(s.Files, hfake.File{Path: path, Content: content})
	return s
}

func blockedEvents(evs []events.Event) []events.DeliveryBlockedData {
	return eventsOf[events.DeliveryBlockedData](evs)
}

func TestSecretInDiffBlocks(t *testing.T) {
	for name, content := range map[string]string{
		"added file":  "key=" + diffSecret + "\n",
		"base64 blob": base64.StdEncoding.EncodeToString([]byte("user:"+diffSecret)) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			e := secretEnv(t, nil)
			e.harness.Script = writesFile("config.txt", content)
			rec, evs, err := e.run(TaskRequest{})
			if err == nil || rec.Status != store.StatusFailed || rec.Reason != ReasonSecretInDiff {
				t.Fatalf("%v %+v", err, rec)
			}
			if !strings.Contains(rec.Error, "API_KEY in acme/widget: config.txt:1") || strings.Contains(rec.Error, diffSecret) || strings.Contains(err.Error(), diffSecret) {
				t.Errorf("error %q", rec.Error)
			}
			branches := gittest.Git(t, "", "--git-dir", e.remote.Bare, "branch", "--list")
			if len(e.forge.Created) != 0 || strings.Contains(branches, "fctl/") {
				t.Errorf("pushed or opened: %d PRs, branches %q", len(e.forge.Created), branches)
			}
			b := blockedEvents(evs)
			if len(b) != 1 || b[0].Mode != "draft-pr" || len(b[0].Findings) != 1 || b[0].Findings[0].Secret != "API_KEY" || b[0].Findings[0].File != "config.txt" {
				t.Errorf("delivery.blocked %+v", b)
			}
			if !rec.Status.Resumable() {
				t.Error("a blocked run must be resumable")
			}
			// The session's home volume is kept for the resume.
			if e.backend.Live() != 0 {
				t.Errorf("%d containers left", e.backend.Live())
			}
		})
	}
}

func TestSecretInDeletedLineNotBlocked(t *testing.T) {
	e := secretEnv(t, nil)
	e.remote = gittest.NewRemote(t, map[string]string{"README.md": "hi\n", "test.sh": "exit 1\n", "old.env": "KEY=" + diffSecret + "\n"})
	s := fix()
	s.Commands = []string{"rm old.env"}
	e.harness.Script = s
	rec, evs, err := e.run(TaskRequest{})
	if err != nil || rec.Status != store.StatusSucceeded || len(e.forge.Created) != 1 || len(blockedEvents(evs)) != 0 {
		t.Fatalf("%v %+v, %d PRs", err, rec, len(e.forge.Created))
	}
}

func TestSecretInDiffCleanAndLocal(t *testing.T) {
	e := secretEnv(t, nil)
	e.harness.Script = fix()
	if rec, _, err := e.run(TaskRequest{}); err != nil || rec.Status != store.StatusSucceeded {
		t.Fatalf("clean diff: %v %+v", err, rec)
	}
	// A local export warns instead.
	e.harness.Script = writesFile("config.txt", "key="+diffSecret+"\n")
	out := filepath.Join(t.TempDir(), "out")
	rec, evs, err := e.run(TaskRequest{Deliver: "local", OutDir: out})
	if err != nil || rec.Status != store.StatusSucceeded || rec.Delivery.Outcome != "exported" {
		t.Fatalf("local: %v %+v", err, rec)
	}
	if !strings.Contains(rec.Delivery.Note, "warning: the exported changes contain the value of API_KEY in acme/widget: config.txt:1") {
		t.Errorf("note %q", rec.Delivery.Note)
	}
	if len(blockedEvents(evs)) != 0 {
		t.Error("local emitted delivery.blocked")
	}
	if _, err := os.Stat(filepath.Join(out, store.ArtifactBundle)); err != nil {
		t.Errorf("no bundle exported: %v", err)
	}
}

func TestSecretInDiffResume(t *testing.T) {
	e := secretEnv(t, nil)
	e.harness.Scripts = []hfake.Script{writesFile("config.txt", "key="+diffSecret+"\n"), writesFile("config.txt", "key=${API_KEY}\n")}
	rec, _, err := e.run(TaskRequest{})
	if err == nil || rec.Reason != ReasonSecretInDiff {
		t.Fatalf("%v %+v", err, rec)
	}
	rec, err = e.engine.Resume(context.Background(), rec.ID, ResumeOptions{})
	if err != nil || rec.Status != store.StatusSucceeded || len(e.forge.Created) != 1 {
		t.Fatalf("resume: %v %+v, %d PRs", err, rec, len(e.forge.Created))
	}
	reqs := e.harness.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d sessions", len(reqs))
	}
	p := reqs[1].Prompt
	if !strings.Contains(p, "Your previous attempt was not delivered") || !strings.Contains(p, "API_KEY in acme/widget: config.txt (line 1)") || strings.Contains(p, diffSecret) {
		t.Errorf("restart prompt:\n%s", p)
	}
	// The restart started from the code before the blocked attempt: the
	// pushed history never held the secret.
	if pr := e.forge.Created[0]; strings.Contains(pr.Body, diffSecret) {
		t.Errorf("PR %+v", pr)
	}
	evs, _ := e.store.Events(context.Background(), rec.ID, 0)
	var restarts []int
	for _, ev := range evs {
		if d, ok := ev.Data.(events.StageStartedData); ok {
			restarts = append(restarts, d.Restarts)
		}
	}
	if len(restarts) != 2 || restarts[1] != 1 {
		t.Errorf("stage starts (restarts) %v", restarts)
	}
	e.noLeftovers()
}
