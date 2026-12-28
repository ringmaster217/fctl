package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/router"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// ErrPaused is returned when a run stops at a gate with nobody to answer
// it. The run is awaiting_gate; `fctl runs resume <id> --answer ...` goes
// on from the gate.
var ErrPaused = errors.New("the run is waiting for a gate answer")

// ErrNoAnswer is returned by a GateResponder when the person gave no
// answer, such as Ctrl-C at the prompt. The run pauses at the gate.
var ErrNoAnswer = errors.New("no answer was given")

// ReasonRoute is a run that failed because the router gave no answer.
const ReasonRoute = "route-failed"

// GateQuestion is what a person is asked when a gate opens.
type GateQuestion struct {
	RunID   string
	Gate    string
	Stage   string
	Attempt int
	Prompt  string // the gate's prompt
	Outputs string // what the answer is expected to say
	Summary string // the stage's result summary
	// Questions are the stage's questions for the person, and Files the
	// artifacts it named.
	Questions []events.Question
	Files     []GateFile
}

// Answer is a person's answer to a gate.
type Answer struct {
	Text   string
	Source string // events.AnswerTerminal, AnswerFlag or AnswerFile
}

// GateResponder asks a person to answer a gate.
type GateResponder interface {
	Ask(ctx context.Context, q GateQuestion) (Answer, error)
}

// router returns the run's router: the foreman's model and system prompt,
// asked through the utility container.
func (r *run) router() router.Router {
	if r.rt == nil {
		cfg := router.Config{Model: r.p.root.w.Config.Harness.Model.Value, System: r.p.root.sw.Body}
		if r.e.Router != nil {
			r.rt = r.e.Router(r.model, cfg)
		} else {
			r.rt = router.New(r.model, cfg)
		}
	}
	return r.rt
}

// addModelUsage adds a router call's usage to the run's totals.
func (r *run) addModelUsage(u events.Usage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usageDone = r.usageDone.Add(u)
	if u.Total() > 0 || u.CostUSD > 0 {
		r.rec.Usage = r.usageDone
	}
}

// gateSpec returns a stage's gate.
func (r *run) gateSpec(stage, gate string) (spec.Gate, bool) {
	for _, e := range r.p.g.Gates(r.stageSpec(stage)) {
		if e.Key == gate {
			return e.Value, true
		}
	}
	return spec.Gate{}, false
}

// decisionContext is what every routing decision sees.
func (r *run) decisionContext() ([]walk.Result, []walk.Answer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.w.Results(), r.w.Answers()
}

// evaluateGate asks the router whether a gate's when holds.
func (r *run) evaluateGate(ctx context.Context, a walk.Action) error {
	g, _ := r.gateSpec(a.Stage, a.Gate)
	results, answers := r.decisionContext()
	v, err := r.router().GateOpens(ctx, router.GateDecision{Task: r.req.Task, Stage: a.Stage, Gate: a.Gate, When: g.When.Value(),
		Results: results, Answers: answers})
	r.addModelUsage(v.Usage)
	if err != nil {
		return fail(ReasonRoute, "", fmt.Errorf("deciding whether gate %s of stage %s opens: %w", a.Gate, a.Stage, err))
	}
	r.emit(ctx, events.GateEvaluated, events.GateData{StageRef: events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: a.Attempt},
		Gate: a.Gate, Opens: v.Opens, Reason: v.Reason, Model: v.Model, Usage: v.Usage})
	r.save(ctx)
	return nil
}

// askGate opens a gate and takes its answer: one supplied on resume, or
// the responder's. With neither, or when the person does not answer, the
// run pauses.
func (r *run) askGate(ctx context.Context, a walk.Action) error {
	g, _ := r.gateSpec(a.Stage, a.Gate)
	ref := events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: a.Attempt}
	r.mu.Lock()
	open, isOpen := r.w.OpenGate()
	latest, _ := r.w.Latest(a.Stage)
	r.rec.Gate = a.Gate
	r.mu.Unlock()
	if !isOpen || open.Gate != a.Gate || open.Attempt != a.Attempt {
		r.emit(ctx, events.GateOpened, events.GateData{StageRef: ref, Gate: a.Gate, Prompt: g.Prompt.Value(), Outputs: g.Outputs.Value()})
	}
	// The answer supplied on resume is for the gate the run paused at.
	r.mu.Lock()
	supplied := r.answer
	if supplied != nil && isOpen && open.Gate == a.Gate && open.Attempt == a.Attempt {
		r.answer = nil
	} else {
		supplied = nil
	}
	r.mu.Unlock()
	var ans Answer
	switch {
	case supplied != nil:
		ans = *supplied
	case r.req.Bench != nil:
		text, ok := r.req.GateAnswers[a.Gate]
		if !ok {
			return &benchGateError{stage: a.Stage, gate: a.Gate}
		}
		ans = Answer{Text: text, Source: events.AnswerBench}
	case r.e.Gates != nil:
		var err error
		r.askMu.Lock()
		ans, err = r.e.Gates.Ask(ctx, GateQuestion{RunID: r.rec.ID, Gate: a.Gate, Stage: a.Stage, Attempt: a.Attempt,
			Prompt: r.masker.String(g.Prompt.Value()), Outputs: r.masker.String(g.Outputs.Value()), Summary: r.masker.String(latest.Result.Summary),
			Questions: events.MaskQuestions(latest.Result.Questions, r.masker.String), Files: r.gateFiles(ctx, latest)})
		r.askMu.Unlock()
		if err != nil && !errors.Is(err, ErrNoAnswer) && !errors.Is(err, context.Canceled) {
			return err
		}
		if err != nil {
			return r.pause(ctx, ref, a.Gate)
		}
	default:
		return r.pause(ctx, ref, a.Gate)
	}
	r.emit(ctx, events.GateAnswered, events.GateData{StageRef: ref, Gate: a.Gate, Answer: strings.TrimSpace(ans.Text), Source: ans.Source})
	r.mu.Lock()
	r.rec.Gate = ""
	r.mu.Unlock()
	r.save(ctx)
	return nil
}

// benchGateError stops a benchmark trial at a gate its task does not
// answer: trials never ask a person.
type benchGateError struct{ stage, gate string }

func (e *benchGateError) Error() string {
	return fmt.Sprintf("gate %s of stage %s opened, and the benchmark task's x-fctl.gateAnswers has no answer for it", e.gate, e.stage)
}

// pause stops the run at an open gate.
func (r *run) pause(ctx context.Context, ref events.StageRef, gate string) error {
	r.emit(context.WithoutCancel(ctx), events.RunPaused, events.RunPausedData{StageRef: ref, Gate: gate})
	return ErrPaused
}

// route follows a stage's edges: the one its exit code matched, or the
// router's choice.
func (r *run) route(ctx context.Context, a walk.Action) error {
	d := events.RouteData{StageRef: events.StageRef{Stage: a.Stage, Scope: a.Scope, Attempt: a.Attempt}, ExitCode: a.ExitCode, Skipped: a.Skipped}
	var cands []router.Candidate
	for _, e := range a.Edges {
		d.Candidates = append(d.Candidates, e.Target.Value())
		cands = append(cands, router.Candidate{Target: e.Target.Value(), When: e.When.Value()})
	}
	if a.Target != "" {
		d.Target = a.Target
		if a.ExitCode != nil {
			d.Reason = fmt.Sprintf("the script exited %d", *a.ExitCode)
		}
	} else {
		results, answers := r.decisionContext()
		stage := a.Stage
		if stage == "" {
			stage = "start"
		}
		c, err := r.router().Choose(ctx, router.EdgeDecision{Task: r.req.Task, Stage: stage, Skipped: a.Skipped,
			Results: results, Answers: answers, Candidates: cands})
		r.addModelUsage(c.Usage)
		if err != nil {
			return fail(ReasonRoute, "", fmt.Errorf("choosing the edge after %s: %w", stage, err))
		}
		d.Target, d.Reason, d.Model, d.Usage, d.Retried = c.Target, c.Reason, c.Model, c.Usage, c.Retried
	}
	r.emit(ctx, events.RouteDecided, d)
	r.save(ctx)
	return nil
}
