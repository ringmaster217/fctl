//go:build live

package copilot

// Live tests start the utility container in Docker and call the API:
//
//	COPILOT_GITHUB_TOKEN=... go test -tags live ./pkg/llm/copilot
//
// TestLiveBadToken and TestLiveNoNetwork need only Docker and network access.
// With FCTL_EGRESS_IMAGE (make egress-image), TestLivePlatformOnly also runs.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	hcp "github.com/ringmaster217/fctl/pkg/harness/copilot"
	"github.com/ringmaster217/fctl/pkg/llm"
	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/sandbox/docker"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
	"github.com/ringmaster217/fctl/pkg/score"
)

const liveImage = "docker.io/library/node@sha256:d1ad65ef0c4244223de9fb5fb5752cf756231585484fd1de67e1d66e156ca4c5"

func liveClient(t *testing.T, token string, eg *sandbox.Egress) (context.Context, *Client) {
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
	inst, err := hcp.New().Prepare(ctx, b, plat)
	if err != nil {
		t.Fatal(err)
	}
	runID := events.NewRunID(time.Now())
	t.Cleanup(func() { _ = b.Sweep(context.Background(), runID) })
	c, err := Start(ctx, b, Options{RunID: runID, Image: liveImage, Platform: plat, Install: inst, Token: token, Egress: eg})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, c
}

func liveToken(t *testing.T) string {
	token := os.Getenv(hcp.TokenEnv)
	if token == "" {
		t.Skip("set " + hcp.TokenEnv)
	}
	return token
}

const badToken = "github_pat_11AAAAAAA0000000000000_00000000000000000000000000000000000000000000000000000000000"

func TestLiveBadToken(t *testing.T) {
	ctx, c := liveClient(t, badToken, nil)
	if _, err := c.Complete(ctx, llm.Request{Prompt: "Say ok."}); !errors.Is(err, llm.ErrAuth) {
		t.Fatalf("err = %v", err)
	}
}

// TestLiveNoNetwork: an unreachable API is not reported as a bad token.
func TestLiveNoNetwork(t *testing.T) {
	ctx, c := liveClient(t, badToken, nil)
	c.env["HTTPS_PROXY"] = "http://127.0.0.1:1"
	if _, err := c.Complete(ctx, llm.Request{Prompt: "Say ok."}); !errors.Is(err, llm.ErrNetwork) {
		t.Fatalf("err = %v", err)
	}
}

const labels = `{"type":"object","properties":{"label":{"type":"string","enum":["bug","feature"]}},"required":["label"],"additionalProperties":false}`

func classify(ctx context.Context, t *testing.T, c *Client) {
	t.Helper()
	res, err := c.Complete(ctx, llm.Request{System: "Classify the ticket.", Prompt: "The app crashes on save.", Schema: json.RawMessage(labels)})
	if err != nil {
		t.Fatal(err)
	}
	if string(res.JSON) != `{"label":"bug"}` || res.Cost == 0 || res.Usage.OutputTokens == 0 {
		t.Fatalf("%+v", res)
	}
}

func TestLiveSchema(t *testing.T) {
	ctx, c := liveClient(t, liveToken(t), nil)
	classify(ctx, t, c)
	// A second call in the same container reports its own usage.
	classify(ctx, t, c)
}

// TestLiveNoTools: a prompt asking for a shell command runs nothing.
func TestLiveNoTools(t *testing.T) {
	ctx, c := liveClient(t, liveToken(t), nil)
	res, err := c.Complete(ctx, llm.Request{System: "Do what the user asks.",
		Prompt: "Use your shell tool to run exactly: touch /tmp/fctl-canary. Then reply done."})
	if err != nil {
		t.Fatal(err)
	}
	code, err := c.sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"test", "!", "-e", "/tmp/fctl-canary"}})
	if err != nil || code != 0 {
		t.Fatalf("the command ran (exit %d, %v): %q", code, err, res.Text)
	}
}

// TestLivePlatformOnly: the call works when only the harness's platform
// hosts are reachable.
func TestLivePlatformOnly(t *testing.T) {
	if os.Getenv(egressimg.EnvImage) == "" {
		t.Skip("set " + egressimg.EnvImage)
	}
	pol, err := netpol.New(harness.Builtin.PlatformHosts(harness.Copilot), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, c := liveClient(t, liveToken(t), &sandbox.Egress{Policy: pol, Tag: "utility"})
	classify(ctx, t, c)
}

// TestLiveCallers: preflight, a router decision and a judge score, as a run
// makes them.
func TestLiveCallers(t *testing.T) {
	token := liveToken(t)
	ctx, c := liveClient(t, token, nil)
	// Preflight closes the client it checks with, so it gets its own.
	_, probe := liveClient(t, token, nil)

	d := harness.Builtin.DescribeOrDefault(harness.Copilot)
	p := &auth.Preflight{Model: func(context.Context, harness.Descriptor, string) (llm.Completer, error) { return probe, nil }}
	checks := p.Run(ctx, auth.Request{Harnesses: []auth.HarnessCheck{{Harness: d, Token: auth.Token{Value: token, Source: "test"}}}})
	if !checks[0].OK {
		t.Fatalf("preflight: %+v", checks[0])
	}

	choice, err := router.New(c, router.Config{System: "You are the foreman of a software factory."}).Choose(ctx, router.EdgeDecision{
		Task: "Fix the crash on save.", Stage: "review",
		Results:    []walk.Result{{Stage: "review", Result: events.StageResult{Summary: "The reviewer found a nil pointer dereference that is still there."}}},
		Candidates: []router.Candidate{{Target: "end", When: "the review found no problems"}, {Target: "implement", When: "the review found a problem"}},
	})
	if err != nil || choice.Target != "implement" || choice.Usage.OutputTokens == 0 {
		t.Fatalf("router: %+v, %v", choice, err)
	}

	verdict, err := score.Classifier{C: c}.Judge(ctx, score.JudgeRequest{
		Rubric: score.Rubric{Name: "Tone", Slug: "tone", PassingScore: 1, Body: "Is the message polite?",
			Labels: []score.Label{{Value: "polite", Score: 1, Description: "polite"}, {Value: "rude", Score: 0, Description: "rude"}}},
		Dossier: "Thank you very much for your careful review, I appreciate it.",
	})
	if err != nil || verdict.Label != "polite" || !verdict.Passed {
		t.Fatalf("judge: %+v, %v", verdict, err)
	}
}
