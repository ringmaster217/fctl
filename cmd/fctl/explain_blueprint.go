package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/blueprint"
	"github.com/ringmaster217/fctl/pkg/deliver"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/resolve"
	"github.com/ringmaster217/fctl/pkg/spec"
)

// blueprintExplain is the blueprint part of validate --explain: how fctl
// runs each stage.
type blueprintExplain struct {
	MaxStageVisits       int            `json:"maxStageVisits"`
	MaxStageVisitsSource string         `json:"maxStageVisitsSource"`
	Stages               []stageExplain `json:"stages"`
}

type stageExplain struct {
	Stage string `json:"stage"`
	Scope string `json:"scope"`
	// Runs is inline (in its scope worker's session), child (its own
	// sandbox and session), script, scope or parallel scope.
	Runs           string         `json:"runs"`
	Job            bool           `json:"job,omitempty"` // a job of a parallel scope
	Worker         string         `json:"worker,omitempty"`
	WorkerSource   string         `json:"workerSource,omitempty"`
	Delivery       string         `json:"delivery"`
	DeliverySource string         `json:"deliverySource"`
	ReadOnly       bool           `json:"readOnly,omitempty"`
	Script         *scriptExplain `json:"script,omitempty"`
	GateScripts    []gateExplain  `json:"gateScripts,omitempty"`
}

type scriptExplain struct {
	Run           string `json:"run"` // the command, or the {file} path
	File          bool   `json:"file,omitempty"`
	Source        string `json:"source"`
	Timeout       string `json:"timeout"`
	TimeoutSource string `json:"timeoutSource"`
}

type gateExplain struct {
	Gate string `json:"gate"`
	scriptExplain
}

// at formats where a value was written, as the rest of --explain does.
func at(p diag.Pos, level string) string {
	return resolve.Source{Level: resolve.Level(level), Pos: p}.String()
}

func scriptInfo(sc spec.Script, timeout spec.Field[time.Duration]) *scriptExplain {
	out := &scriptExplain{Run: sc.Command.Value(), Source: at(sc.Pos, "x-fctl.script"), Timeout: spec.ScriptTimeoutDefault.String(), TimeoutSource: "(default)"}
	if sc.Kind == spec.ScriptFile {
		out.Run, out.File = sc.File.Value(), true
	}
	if d, ok := timeout.Get(); ok {
		out.Timeout, out.TimeoutSource = d.String(), at(timeout.Pos(), "x-fctl.timeout")
	}
	return out
}

// explainBlueprint describes how fctl runs each stage of f's blueprint; nil
// when f has none.
func explainBlueprint(f *spec.Factory) *blueprintExplain {
	if f == nil {
		return nil
	}
	bp, ok := f.Blueprint()
	if !ok {
		return nil
	}
	g := blueprint.New(bp)
	x := f.XFctl()
	out := &blueprintExplain{MaxStageVisits: x.StageVisitLimit(), MaxStageVisitsSource: "(default)", Stages: []stageExplain{}}
	if x.MaxStageVisits.IsSet() {
		out.MaxStageVisitsSource = at(x.MaxStageVisits.Pos(), "x-fctl.maxStageVisits")
	}
	for _, s := range g.Stages() {
		sc := g.Parent(s)
		se := stageExplain{Stage: s.Name, Scope: sc.Path(), Job: sc.IsParallel(), ReadOnly: g.IsReadOnly(s)}
		switch {
		case s.Kind == spec.StageImport:
			se.Runs = "imported scope"
		case s.Kind == spec.StageScope && g.NestedScope(s) != nil && g.NestedScope(s).IsParallel():
			se.Runs = "parallel scope"
		case s.Kind == spec.StageScope:
			se.Runs = events.KindScope
		case g.IsScript(s):
			se.Runs = events.KindScript
		case g.IsInline(s):
			se.Runs = events.KindInline
		default:
			se.Runs = events.KindChild
		}
		if name, ok := g.Worker(s); ok {
			se.Worker, se.WorkerSource = name, at(s.Worker.Pos(), "stage")
		}
		in, from := deliver.StageModeInput(f, g, s)
		if m, err := deliver.ResolveMode(in); err == nil {
			se.Delivery = string(m.Mode)
			switch m.Source {
			case deliver.SourceStage:
				level := "stage"
				if from != s.Name {
					level = "scope stage " + from
				}
				se.DeliverySource = at(in.Stage.Pos(), level)
			case deliver.SourceWorker:
				se.DeliverySource = at(in.Worker.Delivery.Pos(), "worker "+se.Worker)
			case deliver.SourceFactory:
				se.DeliverySource = at(in.Factory.DeliveryDefault.Pos(), "factory")
			default:
				se.DeliverySource = "(default)"
			}
		}
		sx := f.StageXFctl(s)
		if script, ok := g.Script(s); ok {
			se.Script = scriptInfo(script, sx.Timeout)
		}
		for _, e := range g.Gates(s) {
			if script, ok := g.GateScript(e.Value); ok {
				se.GateScripts = append(se.GateScripts, gateExplain{Gate: e.Key, scriptExplain: *scriptInfo(script, spec.GateXFctlOf(e.Value.Ext).Timeout)})
			}
		}
		out.Stages = append(out.Stages, se)
	}
	return out
}

// blueprintBlocks are the explain text blocks of a blueprint: the visit
// limit, then one block per stage.
func blueprintBlocks(b *blueprintExplain) []explainBlock {
	if b == nil {
		return nil
	}
	blocks := []explainBlock{{header: "blueprint", rows: []explainRow{{label: "maxStageVisits", value: fmt.Sprint(b.MaxStageVisits), source: b.MaxStageVisitsSource}}}}
	for _, s := range b.Stages {
		name := s.Stage
		if s.Scope != "" {
			name = s.Scope + "/" + s.Stage
		}
		runs := s.Runs
		if s.Job {
			runs += ", parallel job"
		}
		rows := []explainRow{{label: "runs", value: runs}}
		if s.Worker != "" {
			rows = append(rows, explainRow{label: "worker", value: s.Worker, source: s.WorkerSource})
		}
		rows = append(rows, explainRow{label: "delivery", value: s.Delivery, source: s.DeliverySource})
		if s.ReadOnly {
			rows = append(rows, explainRow{label: "readOnly", value: "true"})
		}
		script := func(label string, sc scriptExplain) {
			run := sc.Run
			if sc.File {
				run = "{file: " + run + "}"
			}
			rows = append(rows, explainRow{label: label, value: run, source: sc.Source},
				explainRow{label: strings.Repeat(" ", 2) + "timeout", value: sc.Timeout, source: sc.TimeoutSource})
		}
		if s.Script != nil {
			script("script", *s.Script)
		}
		for _, gs := range s.GateScripts {
			script("gate "+gs.Gate, gs.scriptExplain)
		}
		blocks = append(blocks, explainBlock{header: "stage " + name, rows: rows})
	}
	return blocks
}
