package router

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/ringmaster217/fctl/pkg/events"
)

// Fake is a scripted router for engine tests. Edges holds, per stage, the
// targets to choose on its successive decisions; Gates holds, per gate, the
// successive answers. A decision with nothing scripted fails, so a test
// notices a route it did not expect.
type Fake struct {
	mu    sync.Mutex
	Edges map[string][]string
	Gates map[string][]bool
	// Err, when set for a stage or gate, is returned instead of an answer.
	Err map[string]error
	// Usage is reported for every call.
	Usage events.Usage

	EdgeCalls []EdgeDecision
	GateCalls []GateDecision
}

var _ Router = (*Fake)(nil)

// Choose returns the stage's next scripted target.
func (f *Fake) Choose(_ context.Context, d EdgeDecision) (Choice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.EdgeCalls = append(f.EdgeCalls, d)
	if err := f.Err[d.Stage]; err != nil {
		return Choice{Usage: f.Usage}, err
	}
	q := f.Edges[d.Stage]
	if len(q) == 0 {
		return Choice{}, fmt.Errorf("fake router: no route scripted for stage %s", d.Stage)
	}
	t := q[0]
	f.Edges[d.Stage] = q[1:]
	if !slices.ContainsFunc(d.Candidates, func(c Candidate) bool { return c.Target == t }) {
		return Choice{Usage: f.Usage}, fmt.Errorf("%w: fake router: %s is not an edge of %s", ErrNoRoute, t, d.Stage)
	}
	return Choice{Target: t, Reason: "scripted", Model: "fake", Usage: f.Usage}, nil
}

// GateOpens returns the gate's next scripted answer.
func (f *Fake) GateOpens(_ context.Context, d GateDecision) (Verdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.GateCalls = append(f.GateCalls, d)
	if err := f.Err[d.Gate]; err != nil {
		return Verdict{Usage: f.Usage}, err
	}
	q := f.Gates[d.Gate]
	if len(q) == 0 {
		return Verdict{}, fmt.Errorf("fake router: no answer scripted for gate %s", d.Gate)
	}
	f.Gates[d.Gate] = q[1:]
	return Verdict{Opens: q[0], Reason: "scripted", Model: "fake", Usage: f.Usage}, nil
}
