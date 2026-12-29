package engine

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/store"
)

// reasonHints say what to do about each run failure reason. %[1]s is the
// run's short ID. Every reason has a section of the same name in
// docs/troubleshooting.md (a test checks).
var reasonHints = map[string]string{
	ReasonSetup:                   "Read the setup command's output with `fctl runs logs %[1]s`. setupCommands run in the worker's runner image, so a missing tool means the image needs it. Fix the factory and start a new run.",
	ReasonClone:                   "Check that the GitHub token can read the repository (`fctl auth check`) and that the branch the factory names exists.",
	ReasonSandbox:                 "Docker could not start or run a container. `fctl doctor` checks the daemon, its images and disk space. Then resume with `fctl runs resume %[1]s`.",
	ReasonAuth:                    "Claude Code could not sign in. Run `claude setup-token`, then `fctl auth login`, then `fctl runs resume %[1]s`.",
	ReasonRateLimit:               "Your Claude seat hit its usage limit. Wait for it to reset, then continue with `fctl runs resume %[1]s`.",
	ReasonTimeout:                 "The run reached its time limit. Continue it with more time: `fctl runs resume %[1]s --timeout 1h`.",
	ReasonAgent:                   "Read what the agent did with `fctl runs logs %[1]s`. If the task was unclear, start a new run with a clearer task. If the failure was temporary, `fctl runs resume %[1]s` retries the stage.",
	ReasonCommit:                  "fctl could not commit the agent's changes. `fctl runs logs %[1]s` shows git's output. Resume with `fctl runs resume %[1]s` once the cause is fixed.",
	ReasonDelivery:                "Delivery failed after the work was done. The run's commits are kept: fix the cause shown above (often the GitHub token's access), then `fctl runs resume %[1]s` delivers again.",
	ReasonSecretInDiff:            "Nothing was pushed. `fctl runs resume %[1]s` restarts the stage from the code it started from, and tells the agent to keep the secret out of the files.",
	ReasonCancelled:               "The run was stopped before it finished. `fctl runs resume %[1]s` continues it.",
	ReasonCancelledByUser:         "Someone ran `fctl runs cancel`. `fctl runs resume %[1]s` continues the run if you still want it.",
	store.ReasonInterrupted:       "fctl stopped without recording the end of the run (it crashed, or the machine shut down). `fctl runs resume %[1]s` continues from the last stage that finished.",
	ReasonBenchGate:               "A benchmark trial reached a gate that needs a person's answer. Give the gate an answer in the suite's task, or remove the gate from the blueprint.",
	ReasonRoute:                   "The router could not choose the next stage. `fctl runs logs %[1]s` shows its answers. Resume with `fctl runs resume %[1]s` to ask again.",
	ReasonParallelJob:             "A stage in a parallel scope failed, so the scope failed. `fctl runs show %[1]s` names the stage and why it failed.",
	walk.ReasonVisitLimit:         "A stage came round more often than x-fctl.maxStageVisits allows, usually because a review loop never passed. Read the loop's results with `fctl runs show %[1]s`. Raise the limit only if the loop was making progress.",
	walk.ReasonExitCodeUnmatched:  "A script stage exited with a code that none of its edges' x-fctl.exitCode lists. Add an edge for that code, or fix the script.",
	walk.ReasonUnknownStage:       "The blueprint named a stage that does not exist. Run `fctl validate` on the factory.",
	walk.ReasonInvalidRouteTarget: "The router chose a stage that is not an edge from the current one. Run `fctl validate`, and check the routing prompt.",
}

// harnessHint is the hint for the reasons whose fix depends on the harness
// that failed, or "" for any other reason. reasonHints holds Claude Code's,
// for a run whose harness is not known.
func harnessHint(reason string, h harness.Descriptor, runID string) string {
	login := h.Login()
	switch reason {
	case ReasonAuth:
		return fmt.Sprintf("%s could not sign in. %s, then `fctl runs resume %s`.", h.Name, strings.ToUpper(login[:1])+login[1:], events.ShortID(runID))
	case ReasonRateLimit:
		return fmt.Sprintf("Your %s seat hit its usage limit. Wait for it to reset, then continue with `fctl runs resume %s`.", h.Seat, events.ShortID(runID))
	}
	return ""
}

// Reasons returns every run failure reason.
func Reasons() []string {
	out := make([]string, 0, len(reasonHints))
	for r := range reasonHints {
		out = append(out, r)
	}
	return out
}

// ReasonHint returns the hint for a run failure reason, or "".
func ReasonHint(reason, runID string) string {
	h, ok := reasonHints[reason]
	if !ok {
		return ""
	}
	return fmt.Sprintf(h, events.ShortID(runID))
}

// proxyHint is the hint for a setup failure under a network policy with
// no denial logged: the tool most likely never asked the proxy.
const proxyHint = "The worker runs under a network policy, and the egress proxy logged no denial, so the failing tool may ignore HTTPS_PROXY: tools that bypass the proxy cannot reach anything. docs/network.md lists the settings common toolchains need."

// RunHint returns the hint and docs link of a finished run: the hint of an
// environment error in err's chain, or else the hint for its reason.
func RunHint(rec *store.Run, err error) (hint, docs string) {
	if f, ok := fault.Of(err); ok && f.Hint != "" {
		return f.Hint, fault.Docs(f.Code)
	}
	if rec.Reason == "" {
		return "", ""
	}
	var se *stepError
	if errors.As(err, &se) && se.harness.Type != "" {
		if h := harnessHint(rec.Reason, se.harness, rec.ID); h != "" {
			return h, fault.Docs(rec.Reason)
		}
	}
	return ReasonHint(rec.Reason, rec.ID), fault.Docs(rec.Reason)
}

// denialHint is what to do about hosts the egress proxy refused.
func denialHint(hosts []string) string {
	them := "it"
	if len(hosts) > 1 {
		them = "them"
	}
	return "If the stage needs " + strings.Join(hosts, ", ") + ", add " + them +
		" to networkPolicy.allowedHosts, on the worker or the factory. docs/network.md lists the hosts common toolchains need."
}
