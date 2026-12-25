package score

import (
	"context"
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/store"
)

// AgentRequest is one read-only judge session on a stored run's code. The
// engine runs it (pkg/engine implements AgentRunner), so this package does
// not import the engine.
type AgentRequest struct {
	// Run is the judged run: its bases, bundles and artifacts.
	Run *store.Run
	// From is the bundle artifact holding the code to judge; "" starts
	// from the bases.
	From string
	// Runner names the factory runner the session runs on.
	Runner     string
	Model      string
	Secrets    []string // the scorer's secret names; never the GitHub token
	MCPServers []resolve.MCPServer
	System     string
	Prompt     string
	// Artifact prefixes the judge's stored artifacts (transcript, setup
	// log, answer) in the judged run; see JudgePrefix.
	Artifact string
	// Check validates the answer the session wrote to result.json (nil
	// when it wrote none). A failing check resumes the session once with
	// Fix.
	Check func(answer []byte, readErr error) error
	// Fix is the prompt that resumes the session after a failed check.
	Fix func(error) string
}

// AgentResult is what a judge session left.
type AgentResult struct {
	Answer  []byte // the last result.json; nil when there was none
	ReadErr error  // why result.json could not be read
	Usage   events.Usage
	Turns   int
	Retried bool // the session was resumed after a bad answer
}

// AgentRunner runs judge sessions. The code the session changes is always
// discarded.
type AgentRunner interface {
	RunAgent(ctx context.Context, req AgentRequest) (AgentResult, error)
}

// JudgePrefix is the name prefix of a judge's artifacts in the judged run:
// the pass, the scorer and the target ("task", or the attempt number), such
// as "score-3-quality-a005". store.Attempts skips these names.
func JudgePrefix(pass int64, slug string, t Target) string {
	target := "task"
	if t.Kind != store.TargetTask {
		target = fmt.Sprintf("a%03d", t.Attempt)
	}
	if len(slug) > 40 {
		slug = slug[:40]
	}
	return fmt.Sprintf("score-%d-%s-%s", pass, slug, target)
}

// JudgeArtifact names one of a judge's artifacts: JudgePrefix, then the
// kind, such as "score-3-quality-a005.transcript.jsonl".
func JudgeArtifact(pass int64, slug string, t Target, kind string) string {
	return JudgePrefix(pass, slug, t) + "." + kind
}

// ResultPath is where a sandboxed judge writes its answer: the same
// result.json path as a stage's.
const ResultPath = deliver.ResultPath

// SandboxDiffNote replaces the dossier's diff for a sandboxed judge, which
// can read the code itself.
func SandboxDiffNote(run *store.Run) string {
	var b strings.Builder
	b.WriteString("The workspace holds the code as the target left it; the diff is not repeated here. Compare it with where the run started:\n\n")
	for _, base := range run.Bases {
		fmt.Fprintf(&b, "- %s (in %s): git -C %s diff %s\n", base.Repo, base.Dir, base.Dir, base.SHA)
	}
	if len(run.Bases) == 0 {
		b.WriteString("- the run recorded no starting commits\n")
	}
	return b.String()
}

// SandboxPrompt is a sandboxed judge's prompt: the dossier, then what to do.
func SandboxPrompt(r Rubric, dossier string) string {
	var b strings.Builder
	b.WriteString(dossier)
	b.WriteString("\n\n# Your job\n\n")
	b.WriteString("Judge the work above against the rubric in your instructions. The current directory is the workspace with the code the target left. Inspect the code and run what the rubric needs (tests, builds, linters). Do not commit, push or open pull requests; anything you change is thrown away.\n\n")
	fmt.Fprintf(&b, "When you have decided, write your answer to %s as JSON: {\"label\": one of %s, \"reason\": one or two sentences}. Write nothing else there.\n", ResultPath, quoteList(r.Values()))
	return b.String()
}

// FixPrompt resumes a judge session whose answer was missing or invalid.
func FixPrompt(r Rubric, err error) string {
	return fmt.Sprintf("Your answer in %s is not usable: %v. Write it again as JSON with \"label\" set to one of %s and a short \"reason\".", ResultPath, err, quoteList(r.Values()))
}

func quoteList(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(q, ", ")
}

// checkAnswer validates a sandboxed judge's result.json against a rubric.
func checkAnswer(r Rubric, answer []byte, readErr error) error {
	if readErr != nil || answer == nil {
		if readErr == nil {
			readErr = fmt.Errorf("no %s", ResultPath)
		}
		return fmt.Errorf("%s is missing: %w", ResultPath, readErr)
	}
	_, err := ParseAnswer(r, answer)
	return err
}

// Sandboxed judges in a sandbox on the scorer's runner: an agent session
// that can read the code and run tests, answering in result.json.
type Sandboxed struct {
	Runner AgentRunner
}

var _ Judge = Sandboxed{}

// Judge implements Judge. A missing or invalid answer resumes the session
// once with the error; a second bad answer, or a sandbox that fails, is an
// error verdict carrying the usage so far.
func (s Sandboxed) Judge(ctx context.Context, req JudgeRequest) (Verdict, error) {
	r := req.Rubric
	res, err := s.Runner.RunAgent(ctx, AgentRequest{
		Run: req.Run, From: req.From, Runner: req.Runner, Model: req.Model, Secrets: req.Secrets, MCPServers: req.MCPServers,
		System: SystemPrompt(r), Prompt: SandboxPrompt(r, req.Dossier), Artifact: req.Artifact,
		Check: func(answer []byte, readErr error) error { return checkAnswer(r, answer, readErr) },
		Fix:   func(err error) string { return FixPrompt(r, err) },
	})
	v := Verdict{Model: req.Model, Judge: store.JudgeSandboxed, Usage: res.Usage}
	if err != nil {
		return v, fmt.Errorf("the judge's sandbox: %w", err)
	}
	if err := checkAnswer(r, res.Answer, res.ReadErr); err != nil {
		return v, fmt.Errorf("%w: %w", ErrBadAnswer, err)
	}
	a, _ := ParseAnswer(r, res.Answer)
	a.Model, a.Judge, a.Usage = v.Model, v.Judge, v.Usage
	return a, nil
}

// Judges sends each request to the classification judge, or to the
// sandboxed one when the scorer has a runner.
type Judges struct {
	Classification Judge
	Sandboxed      Judge
}

var _ Judge = Judges{}

// Judge implements Judge.
func (j Judges) Judge(ctx context.Context, req JudgeRequest) (Verdict, error) {
	if req.Runner != "" {
		if j.Sandboxed == nil {
			return Verdict{Model: req.Model, Judge: store.JudgeSandboxed}, fmt.Errorf("scorer %s has runner %s, but no sandboxed judge is available", req.Rubric.Name, req.Runner)
		}
		return j.Sandboxed.Judge(ctx, req)
	}
	return j.Classification.Judge(ctx, req)
}
