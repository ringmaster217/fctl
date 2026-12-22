//go:build live

package claudecode

// Live tests start the utility container in Docker and call the API:
//
//	CLAUDE_CODE_OAUTH_TOKEN=... go test -tags live ./pkg/llm/claudecode
//
// TestLiveBadToken needs only Docker and network access.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	hcc "github.com/ringmaster217/fctl/pkg/harness/claudecode"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
)

const liveImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

func liveClient(t *testing.T, token string) (context.Context, *Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	b, err := docker.New()
	if err != nil {
		t.Skipf("docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	plat, err := sandbox.PlatformFor(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.EnsureImage(ctx, sandbox.Image{Ref: liveImage, Platform: plat}); err != nil {
		t.Fatal(err)
	}
	inst, err := hcc.New().Prepare(ctx, b, plat)
	if err != nil {
		t.Fatal(err)
	}
	runID := events.NewRunID(time.Now())
	t.Cleanup(func() { _ = b.Sweep(context.Background(), runID) })
	c, err := Start(ctx, b, Options{RunID: runID, Image: liveImage, Platform: plat, Install: inst, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, c
}

func TestLiveBadToken(t *testing.T) {
	ctx, c := liveClient(t, "sk-ant-oat01-invalid")
	if _, err := c.Complete(ctx, llm.Request{Prompt: "Say ok."}); !errors.Is(err, llm.ErrAuth) {
		t.Fatalf("err = %v", err)
	}
}

func TestLiveSchema(t *testing.T) {
	token := os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
	if token == "" {
		t.Skip("set CLAUDE_CODE_OAUTH_TOKEN")
	}
	ctx, c := liveClient(t, token)
	res, err := c.Complete(ctx, llm.Request{System: "Classify the ticket.", Prompt: "The app crashes on save.",
		Schema: json.RawMessage(`{"type":"object","properties":{"label":{"type":"string","enum":["bug","feature"]}},"required":["label"],"additionalProperties":false}`)})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.JSON) != `{"label":"bug"}` || res.Cost == 0 {
		t.Fatalf("%+v", res)
	}
}
