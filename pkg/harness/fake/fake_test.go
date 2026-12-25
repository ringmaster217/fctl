package fake

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	sbfake "github.com/ringmaster217/fctl/pkg/sandbox/fake"
)

func TestScript(t *testing.T) {
	ctx := context.Background()
	b := sbfake.New(t.TempDir())
	for _, v := range []string{"ws", "out"} {
		if err := b.CreateVolume(ctx, sandbox.Volume{Name: v, RunID: "r"}); err != nil {
			t.Fatal(err)
		}
	}
	sb, err := b.Start(ctx, sandbox.Spec{RunID: "r", Mounts: []sandbox.Mount{{Volume: "ws", Target: "/workspace"}, {Volume: "out", Target: OutDir}}})
	if err != nil {
		t.Fatal(err)
	}
	h := &Harness{Script: Script{
		Events:     []harness.Event{{Kind: harness.EventInit, SessionID: "s1"}, {Kind: harness.EventMessage, Role: "assistant", Text: "hi"}},
		Files:      []File{{Path: "sub/a.txt", Content: "A"}},
		Commands:   []string{"cat sub/a.txt > b.txt; echo $X >> b.txt"},
		ResultJSON: `{"summary":"ok"}`,
		Transcript: []string{`{"type":"system"}`},
		Result:     harness.Result{FinalMessage: "done", SessionID: "s1"},
	}}
	var tr bytes.Buffer
	s, err := h.Start(ctx, sb, harness.SessionRequest{WorkDir: "/workspace", Env: map[string]string{"X": "x"}, Transcript: &tr})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []harness.EventKind
	for e := range s.Events() {
		kinds = append(kinds, e.Kind)
	}
	res, err := s.Wait()
	if err != nil || res.FinalMessage != "done" || len(kinds) != 2 {
		t.Fatalf("%v %v %v", res, err, kinds)
	}
	got, _ := os.ReadFile(filepath.Join(b.VolumePath("ws"), "b.txt"))
	if string(got) != "Ax\n" {
		t.Errorf("b.txt %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(b.VolumePath("out"), "result.json")); string(got) != `{"summary":"ok"}` {
		t.Errorf("result.json %q", got)
	}
	if tr.String() != "{\"type\":\"system\"}\n" || len(h.Requests()) != 1 {
		t.Errorf("transcript %q", tr.String())
	}

	h2 := &Harness{Script: Script{Block: true}}
	cctx, cancel := context.WithCancel(ctx)
	s2, _ := h2.Start(cctx, sb, harness.SessionRequest{WorkDir: "/workspace"})
	cancel()
	if _, err := s2.Wait(); !errors.Is(err, context.Canceled) {
		t.Errorf("blocked session: %v", err)
	}
	h3 := &Harness{Scripts: []Script{{StartErr: errors.New("nope")}, {}}}
	if _, err := h3.Start(ctx, sb, harness.SessionRequest{}); err == nil {
		t.Error("StartErr ignored")
	}
	if _, err := h3.Start(ctx, sb, harness.SessionRequest{}); err != nil {
		t.Error("second script not used")
	}
}
