// Package deliver takes a finished run's changes and result where its
// delivery mode says: into the run record (report), to the host as a git
// bundle and patch series (local), or to GitHub as a pushed branch and a pull
// request (draft-pr, pr, update-pr).
//
// fctl, not the agent, pushes: the token goes only into a git helper
// container started here, which reads the workspace read-only and pushes from
// a fresh repository so nothing the agent wrote into .git can see it.
package deliver

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// ErrUsage is wrapped by every error caused by the run's flags.
var ErrUsage = errors.New("usage")

// Where a mode came from, most specific first. They are stored in the run
// record's ModeSource.
const (
	SourceFlag    = "--deliver"
	SourceStage   = "stage x-fctl.delivery"
	SourceWorker  = "worker x-fctl.delivery"
	SourceFactory = "factory x-fctl.delivery.default"
	SourceDefault = "default"
	SourceBench   = "benchmark trial" // report, whatever the factory says
)

// ModeInput is what a task's delivery mode resolves from.
type ModeInput struct {
	Flag string // --deliver; "" when not given
	PR   string // --pr; "" when not given
	// Stage is the blueprint stage's x-fctl.delivery (the stage's own, or
	// its nearest enclosing scope stage's); absent outside blueprints.
	Stage   spec.Field[spec.DeliveryMode]
	Worker  spec.DeliveryXFctl
	Factory spec.FactoryXFctl
}

// Mode is a resolved delivery mode.
type Mode struct {
	Mode   spec.DeliveryMode
	Source string
	PR     PRRef // update-pr's target; zero otherwise
}

// ResolveMode picks the mode: the --deliver flag, the blueprint stage's
// x-fctl.delivery, the worker's, the factory default, then
// spec.DefaultDeliveryMode. update-pr requires --pr, and --pr is only allowed
// with update-pr.
func ResolveMode(in ModeInput) (Mode, error) {
	var m Mode
	switch {
	case in.Flag != "":
		mode, ok := spec.ParseDeliveryMode(in.Flag)
		if !ok {
			return Mode{}, fmt.Errorf("%w: --deliver %q is not a delivery mode (%s)", ErrUsage, in.Flag, modeList())
		}
		m = Mode{Mode: mode, Source: SourceFlag}
	case in.Stage.IsSet():
		m = Mode{Mode: in.Stage.Value(), Source: SourceStage}
	case in.Worker.Delivery.IsSet():
		m = Mode{Mode: in.Worker.Delivery.Value(), Source: SourceWorker}
	case in.Factory.DeliveryDefault.IsSet():
		m = Mode{Mode: in.Factory.DeliveryDefault.Value(), Source: SourceFactory}
	default:
		m = Mode{Mode: spec.DefaultDeliveryMode, Source: SourceDefault}
	}
	switch {
	case m.Mode == spec.DeliveryUpdatePR && in.PR == "":
		return Mode{}, fmt.Errorf("%w: --deliver update-pr needs --pr to name the pull request", ErrUsage)
	case m.Mode != spec.DeliveryUpdatePR && in.PR != "":
		return Mode{}, fmt.Errorf("%w: --pr is only used with --deliver update-pr (this run's mode is %s, from %s)", ErrUsage, m.Mode, m.Source)
	case m.Mode == spec.DeliveryUpdatePR:
		ref, err := ParsePR(in.PR)
		if err != nil {
			return Mode{}, err
		}
		m.PR = ref
	}
	return m, nil
}

func modeList() string {
	var s []string
	for _, m := range spec.DeliveryModes() {
		s = append(s, string(m))
	}
	return strings.Join(s, ", ")
}

// PushesToGitHub reports whether mode pushes.
func PushesToGitHub(mode spec.DeliveryMode) bool {
	return mode == spec.DeliveryDraftPR || mode == spec.DeliveryPR || mode == spec.DeliveryUpdatePR
}

// PRRef names a pull request. Owner and Name are empty when --pr gave only a
// number, which Resolve fills in from the worker's single repository.
type PRRef struct {
	Owner  string
	Name   string
	Number int
}

// IsZero reports whether r names nothing.
func (r PRRef) IsZero() bool { return r.Number == 0 }

func (r PRRef) String() string {
	if r.Owner == "" {
		return "#" + strconv.Itoa(r.Number)
	}
	return fmt.Sprintf("%s/%s#%d", r.Owner, r.Name, r.Number)
}

var (
	prShortRE = regexp.MustCompile(`^([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)#([0-9]+)$`)
	prPathRE  = regexp.MustCompile(`^/([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)/pull/([0-9]+)/?$`)
)

// ParsePR reads --pr: 123, #123, owner/name#123, or a GitHub pull request URL.
func ParsePR(s string) (PRRef, error) {
	s = strings.TrimSpace(s)
	bad := fmt.Errorf("%w: --pr %q is not a pull request; use a number, owner/name#123 or a GitHub pull request URL", ErrUsage, s)
	var owner, name, num string
	if m := prShortRE.FindStringSubmatch(s); m != nil {
		owner, name, num = m[1], m[2], m[3]
	} else if u, err := url.Parse(s); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		m := prPathRE.FindStringSubmatch(u.Path)
		if m == nil {
			return PRRef{}, bad
		}
		owner, name, num = m[1], m[2], m[3]
	} else {
		num = strings.TrimPrefix(s, "#")
	}
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 || strings.HasPrefix(num, "+") {
		return PRRef{}, bad
	}
	return PRRef{Owner: owner, Name: name, Number: n}, nil
}

// Resolve fills in a bare number's repository from repos and checks that the
// pull request's repository is one of them.
func (r PRRef) Resolve(repos []workspace.Repo) (PRRef, error) {
	if r.Owner == "" {
		if len(repos) != 1 {
			var names []string
			for _, x := range repos {
				names = append(names, x.FullName())
			}
			if len(names) == 0 {
				return PRRef{}, fmt.Errorf("%w: --deliver update-pr needs a worker with a repository", ErrUsage)
			}
			return PRRef{}, fmt.Errorf("%w: the worker has several repositories (%s); name one with --pr owner/name#%d", ErrUsage, strings.Join(names, ", "), r.Number)
		}
		r.Owner, r.Name = repos[0].Owner, repos[0].Name
		return r, nil
	}
	for _, x := range repos {
		if strings.EqualFold(x.Owner, r.Owner) && strings.EqualFold(x.Name, r.Name) {
			r.Owner, r.Name = x.Owner, x.Name
			return r, nil
		}
	}
	return PRRef{}, fmt.Errorf("%w: %s is not one of the worker's repositories", ErrUsage, r)
}

// StageModeInput is blueprint stage s's mode input without the run's
// flags: its own x-fctl.delivery or its nearest enclosing scope stage's
// (from names the stage it came from), its worker's, and the factory's.
func StageModeInput(f *spec.Factory, g *blueprint.Graph, s *spec.Stage) (in ModeInput, from string) {
	in.Factory = f.XFctl()
	for at := s; at != nil; {
		if d := f.StageXFctl(at).Delivery; d.IsSet() {
			in.Stage, from = d, at.Name
			break
		}
		sc := g.Parent(at)
		if sc == nil {
			break
		}
		at = sc.ScopeStage()
	}
	if name, ok := g.Worker(s); ok {
		if sw, ok := f.Worker(name); ok {
			in.Worker = f.WorkerXFctl(sw)
		}
	}
	return in, from
}
