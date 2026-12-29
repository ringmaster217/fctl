package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/auth"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/fault"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	egressimg "github.com/ringmaster217/fctl/pkg/sandbox/egress"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/store"
)

// Network policies in a run (docs/network.md). A worker's effective policy
// covers its agent containers (which also run setup) and its script
// containers; a sandboxed judge gets the factory's top-level policy; the
// utility container runs at platform-only whenever the run has any policy.
// A factory without a policy sets no Spec.Egress anywhere.

// egressTag is what ties a container's decisions to its stage attempt: the
// name of the attempt's egress log artifact.
type egressTag struct {
	ref       events.StageRef
	gate      string
	container string
}

// egressSpec returns the Spec.Egress of a container for wp's stage attempt
// ref and emits egress.started; nil when wp has full egress.
func (r *run) egressSpec(ctx context.Context, wp *workerPlan, ref events.StageRef, name, gate, container string) *sandbox.Egress {
	pol, ok := wp.egress.Netpol()
	if !ok {
		return nil
	}
	tag := r.artifact(ref.Attempt, name, store.KindEgress)
	r.mu.Lock()
	if r.egressTags == nil {
		r.egressTags = map[string]egressTag{}
	}
	r.egressTags[tag] = egressTag{ref: ref, gate: gate, container: container}
	r.mu.Unlock()
	d := events.EgressStartedData{StageRef: ref, Gate: gate, Container: container, Tag: tag, Policy: pol.Hash(),
		Allowed: pol.Effective(), Denied: pol.Denied, Source: wp.egress.Policy.String(), Platform: pol.Platform}
	r.emit(ctx, events.EgressStarted, d)
	return &sandbox.Egress{Policy: pol, Tag: tag}
}

// hasPolicy reports whether any worker of the run is under a policy.
func (p *plan) hasPolicy() bool {
	for _, wp := range p.workers {
		if !wp.egress.Full {
			return true
		}
	}
	return false
}

// platformOnly is the egress of a utility container that calls harnessType:
// its platform hosts only when the run has any policy, else nil (full
// egress, as before M4).
func (e *Engine) platformOnly(p *plan, harnessType string) *sandbox.Egress {
	if !p.hasPolicy() && !factoryHasPolicy(p.f) {
		return nil
	}
	return UtilityEgress(e.Harnesses, harnessType)
}

// factoryHasPolicy reports whether factory.yaml declares a top-level
// networkPolicy (the one sandboxed judges run under).
func factoryHasPolicy(f *spec.Factory) bool {
	return f != nil && resolve.FactoryNetworkPolicy(f).State == resolve.Set
}

// UtilityEgress is the Spec.Egress of a utility container under a factory
// with any policy: the platform hosts of the harness it calls ("" for the
// default), only.
func UtilityEgress(reg *harness.Registry, harnessType string) *sandbox.Egress {
	pol, _ := resolve.PlatformOnly(reg.PlatformHosts(harnessType)).Netpol()
	return &sandbox.Egress{Policy: pol, Tag: "utility"}
}

// HasPolicy reports whether any worker of res, or factory.yaml's top level,
// declares a network policy: the case in which utility containers run at
// platform-only (docs/network.md).
func HasPolicy(reg *harness.Registry, f *spec.Factory, res *resolve.Resolution) bool {
	if factoryHasPolicy(f) {
		return true
	}
	for _, w := range res.Workers {
		if !w.Config.Egress(reg.PlatformHosts(w.Config.Harness.Type.Value)).Full {
			return true
		}
	}
	return false
}

// deniedHost is one host the proxy refused, with how often.
type deniedHost struct {
	host  string
	port  int
	rule  string
	count int
}

// collectEgress reads the decisions the run's containers made since the
// last call, appends them to each attempt's egress log and emits one
// egress.denied per refused host and port.
func (r *run) collectEgress(ctx context.Context) {
	if !r.p.hasPolicy() {
		return
	}
	ds, err := r.e.Backend.Decisions(context.WithoutCancel(ctx), r.rec.ID)
	if err != nil || len(ds) == 0 {
		return
	}
	byTag := map[string][]sandbox.Decision{}
	var order []string
	for _, d := range ds {
		if _, ok := byTag[d.Tag]; !ok {
			order = append(order, d.Tag)
		}
		byTag[d.Tag] = append(byTag[d.Tag], d)
	}
	for _, tag := range order {
		tds := byTag[tag]
		r.mu.Lock()
		info, known := r.egressTags[tag]
		if r.egressLog == nil {
			r.egressLog = map[string][]sandbox.Decision{}
		}
		r.egressLog[tag] = append(r.egressLog[tag], tds...)
		all := slices.Clone(r.egressLog[tag])
		r.mu.Unlock()
		if !known || tag == "" {
			continue // the utility container, or a decision no container claimed
		}
		r.writeEgressLog(ctx, tag, all)
		var denied []deniedHost
		for _, d := range tds {
			if d.Allowed {
				continue
			}
			i := slices.IndexFunc(denied, func(x deniedHost) bool { return x.host == d.Host && x.port == d.Port && x.rule == d.Rule })
			if i < 0 {
				denied = append(denied, deniedHost{host: d.Host, port: d.Port, rule: d.Rule})
				i = len(denied) - 1
			}
			denied[i].count++
		}
		for _, x := range denied {
			r.emit(ctx, events.EgressDenied, events.EgressDeniedData{StageRef: info.ref, Gate: info.gate, Container: info.container, Tag: tag,
				Host: x.host, Port: x.port, Rule: x.rule, Count: x.count})
		}
	}
}

// writeEgressLog replaces an attempt's egress log with every decision so
// far, one JSON object per line.
func (r *run) writeEgressLog(ctx context.Context, tag string, ds []sandbox.Decision) {
	writeDecisions(ctx, r.e.Store, r.rec.ID, tag, ds)
}

// writeDecisions writes ds as runID's artifact name, one JSON object per
// line, replacing what was there.
func writeDecisions(ctx context.Context, st store.Store, runID, name string, ds []sandbox.Decision) {
	w, err := st.CreateArtifact(context.WithoutCancel(ctx), runID, name)
	if err != nil {
		return
	}
	enc := json.NewEncoder(w)
	for _, d := range ds {
		_ = enc.Encode(d)
	}
	_ = w.Close()
}

// deniedHosts returns the distinct hosts the proxy refused for attempt n's
// containers, in the order first seen.
func (r *run) deniedHosts(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for tag, info := range r.egressTags {
		if info.ref.Attempt != n {
			continue
		}
		for _, d := range r.egressLog[tag] {
			if !d.Allowed && !slices.Contains(out, d.Host) {
				out = append(out, d.Host)
			}
		}
	}
	slices.Sort(out)
	return out
}

// withDenials adds the hosts the proxy refused during attempt n to a failed
// stage's error, keeping its reason and phase, and gives the run the hint to
// allow them.
func (r *run) withDenials(err error, n int) error {
	hosts := r.deniedHosts(n)
	if len(hosts) == 0 || err == nil {
		return err
	}
	note := "the egress proxy denied " + strings.Join(hosts, ", ")
	wrap := func(err error) error {
		return fault.New(fault.EgressDenied, denialHint(hosts), fmt.Errorf("%w; %s", err, note))
	}
	var se *stepError
	if errors.As(err, &se) {
		return &stepError{reason: se.reason, phase: se.phase, err: wrap(se.err)}
	}
	return wrap(err)
}

// judgeEgress saves a sandboxed judge's egress decisions as the artifact
// tag of the scored run and returns the hosts the proxy refused.
func (e *Engine) judgeEgress(ctx context.Context, runID, jid, tag string) []string {
	ctx = context.WithoutCancel(ctx)
	ds, err := e.Backend.Decisions(ctx, jid)
	if err != nil {
		return nil
	}
	writeDecisions(ctx, e.Store, runID, tag, ds)
	var hosts []string
	for _, d := range ds {
		if !d.Allowed && !slices.Contains(hosts, d.Host) {
			hosts = append(hosts, d.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// DenialNote says which hosts the egress proxy refused.
func DenialNote(hosts []string) string {
	list := strings.Join(hosts, ", ")
	if len(hosts) == 1 {
		return "the egress proxy denied " + list + ", which is not in networkPolicy.allowedHosts"
	}
	return "the egress proxy denied " + list + ", which are not in networkPolicy.allowedHosts"
}

// egressCheck is the preflight check of a run with a network policy: the
// egress image is configured and present (pulled now, before any stage).
func (e *Engine) egressCheck(ctx context.Context) auth.Check {
	c := auth.Check{Name: "egress proxy image"}
	img := e.EgressImage
	if img == nil {
		img = egressimg.Image
	}
	ref, err := img()
	// A local image ID (sha256:...) is checked by the backend when the
	// proxy starts; a reference is pulled now.
	if err == nil && !strings.HasPrefix(ref, "sha256:") {
		err = e.Backend.EnsureImage(ctx, sandbox.Image{Ref: ref})
	}
	if err != nil {
		c.Detail = err.Error()
		return c
	}
	c.OK, c.Detail = true, ref
	return c
}
