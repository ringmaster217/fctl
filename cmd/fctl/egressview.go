package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
)

// The Egress section of runs show and runs logs --egress (docs/network.md):
// built from the run's egress.started events and the decision logs their
// tags name.

// egressView is one container's egress under a network policy.
type egressView struct {
	Stage     string         `json:"stage,omitempty"`
	Attempt   int            `json:"attempt,omitempty"`
	Gate      string         `json:"gate,omitempty"`
	Container string         `json:"container"`
	Log       string         `json:"log"`    // the decision log artifact
	Policy    string         `json:"policy"` // the policy's hash
	Source    string         `json:"source,omitempty"`
	Allowed   []string       `json:"allowed"` // the hosts the policy allows
	Requests  int            `json:"requests"`
	Refused   int            `json:"refused"`
	Denied    []egressDenied `json:"denied"`
}

// egressDenied is one host and port the proxy refused, with how often.
type egressDenied struct {
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Rule  string `json:"rule"`
	Count int    `json:"count"`
}

// egressViews returns one view per egress log of the run's events, in the
// order the containers started, attempt pick only when pick is not 0.
func egressViews(ctx context.Context, st store.Store, runID string, evs []events.Event, pick int) []egressView {
	var out []egressView
	seen := map[string]bool{}
	for _, ev := range evs {
		d, ok := ev.Data.(events.EgressStartedData)
		if !ok || seen[d.Tag] || (pick != 0 && d.Attempt != pick) {
			continue
		}
		seen[d.Tag] = true
		v := egressView{Stage: d.Stage, Attempt: d.Attempt, Gate: d.Gate, Container: d.Container, Log: d.Tag,
			Policy: d.Policy, Source: d.Source, Allowed: d.Allowed, Denied: []egressDenied{}}
		for _, dec := range readDecisions(ctx, st, runID, d.Tag) {
			v.Requests++
			if dec.Allowed {
				continue
			}
			v.Refused++
			i := slices.IndexFunc(v.Denied, func(x egressDenied) bool { return x.Host == dec.Host && x.Port == dec.Port && x.Rule == dec.Rule })
			if i < 0 {
				v.Denied = append(v.Denied, egressDenied{Host: dec.Host, Port: dec.Port, Rule: dec.Rule})
				i = len(v.Denied) - 1
			}
			v.Denied[i].Count++
		}
		out = append(out, v)
	}
	return out
}

// readDecisions reads a decision log; nil when there is none.
func readDecisions(ctx context.Context, st store.Store, runID, name string) []sandbox.Decision {
	rc, err := st.OpenArtifact(ctx, runID, name)
	if err != nil {
		return nil
	}
	defer func() { _ = rc.Close() }()
	var out []sandbox.Decision
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var d sandbox.Decision
		if json.Unmarshal(sc.Bytes(), &d) == nil {
			out = append(out, d)
		}
	}
	return out
}

// egressWho names a view's container: "agent", "script gate tests" and, in a
// blueprint run, the stage and attempt.
func egressWho(v egressView, blueprint bool) string {
	who := egressContainer(v.Container, v.Gate)
	if blueprint && v.Stage != "" {
		who = fmt.Sprintf("%s #%d %s", v.Stage, v.Attempt, who)
	}
	return who
}

// writeEgressText writes the Egress section of runs show: per container,
// the policy and its source, the request counts, the hosts it allows and
// each host it denied.
func writeEgressText(w io.Writer, vs []egressView, blueprint bool) {
	if len(vs) == 0 {
		return
	}
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	p("\nEgress:\n")
	for _, v := range vs {
		src := ""
		if v.Source != "" {
			src = ", from " + v.Source
		}
		p("  %s: policy %s%s; %d requests, %d denied\n", egressWho(v, blueprint), v.Policy, src, v.Requests, v.Refused)
		p("    allows  %s\n", strings.Join(v.Allowed, ", "))
		for _, d := range v.Denied {
			p("    denied  %s:%d %d× (%s)\n", d.Host, d.Port, d.Count, d.Rule)
		}
	}
}

// writeEgressLogs prints the decisions of vs, one line each, or with json
// one decision object per line.
func writeEgressLogs(ctx context.Context, w io.Writer, st store.Store, runID string, vs []egressView, blueprint, asJSON bool) error {
	enc := json.NewEncoder(w)
	for _, v := range vs {
		for _, d := range readDecisions(ctx, st, runID, v.Log) {
			if asJSON {
				if err := enc.Encode(d); err != nil {
					return err
				}
				continue
			}
			verdict := "allowed"
			if !d.Allowed {
				verdict = "denied "
			}
			_, _ = fmt.Fprintf(w, "%s  [%s] %s %s %s:%d (%s)\n", d.Time.In(displayLoc).Format("15:04:05"), egressWho(v, blueprint), verdict, d.Method, d.Host, d.Port, d.Rule)
		}
	}
	return nil
}
