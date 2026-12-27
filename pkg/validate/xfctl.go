package validate

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

// XFctl checks fctl's own x-fctl extension key wherever it appears in f: the
// top of factory.yaml, the top of a worker's frontmatter, and every blueprint
// stage, gate and conditional stage edge at any depth. Each block is
// validated against its level of the x-fctl schema, with messages from the
// same converter as schema validation; delivery modes are checked against
// spec.DeliveryModes, and update-pr is rejected because it is only a run
// flag. Script, timeout and exitCode values the schema cannot express are
// checked in Go. x-fctl anywhere else is an error. Other x-* keys are left alone. f must come from
// spec.Assemble. The error is non-nil only for internal failures.
func XFctl(f *spec.Factory, c *diag.Collector) error {
	set, err := schemas.LoadXFctl()
	if err != nil {
		return fmt.Errorf("validate: load x-fctl schema: %w", err)
	}
	places := xfctlPlaces(f)
	for _, use := range f.ExtensionKeys() {
		if use.Key != spec.XFctlKey {
			continue
		}
		doc, ok := f.Document(use.File)
		if !ok {
			return fmt.Errorf("validate: internal: %s has an extension but no document", use.File)
		}
		level, ok := places[xfctlPlace{use.File, use.Object}]
		if !ok {
			reportXFctlMisplaced(doc, use, c)
			continue
		}
		if err := checkXFctlBlock(set, doc, use, level, c); err != nil {
			return err
		}
	}
	checkXFctlBlueprint(f, c)
	checkGateAnswers(f, c)
	return nil
}

type xfctlPlace struct{ file, object string }

// xfctlPlaces maps every object fctl reads x-fctl from to its level.
func xfctlPlaces(f *spec.Factory) map[xfctlPlace]schemas.XFctlLevel {
	out := map[xfctlPlace]schemas.XFctlLevel{}
	if m := f.Manifest(); m != nil {
		out[xfctlPlace{m.Path, ""}] = schemas.XFctlFactory
		if bp, ok := f.Blueprint(); ok {
			for _, s := range allStages(bp.Stages.Value()) {
				out[xfctlPlace{m.Path, s.Pos.Pointer}] = schemas.XFctlStage
				for _, g := range s.Gates.Value() {
					out[xfctlPlace{m.Path, g.Value.Pos.Pointer}] = schemas.XFctlGate
				}
				if ed, ok := s.To.Get(); ok && ed.Kind == spec.EdgeConditional {
					for _, e := range ed.Conditional {
						out[xfctlPlace{m.Path, e.Pos.Pointer}] = schemas.XFctlEdge
					}
				}
			}
		}
	}
	for _, w := range f.Workers() {
		out[xfctlPlace{w.Path, ""}] = schemas.XFctlWorker
	}
	for _, t := range f.AllTasks() {
		out[xfctlPlace{t.Path, ""}] = schemas.XFctlTask
	}
	return out
}

// checkGateAnswers checks that every gateAnswers key of a benchmark task
// names a gate of the blueprint.
func checkGateAnswers(f *spec.Factory, c *diag.Collector) {
	gates := map[string]bool{}
	var names []string
	bp, hasBlueprint := f.Blueprint()
	if hasBlueprint {
		for _, s := range allStages(bp.Stages.Value()) {
			for _, g := range s.Gates.Value() {
				if !gates[g.Key] {
					names = append(names, g.Key)
				}
				gates[g.Key] = true
			}
		}
	}
	for _, t := range f.AllTasks() {
		for _, a := range f.TaskXFctl(t).GateAnswers {
			if gates[a.Gate] {
				continue
			}
			d := diag.Diagnostic{Code: diag.XFctlGateAnswerUnknown, Pos: a.KeyPos}
			switch {
			case !hasBlueprint:
				d.Message = fmt.Sprintf("gateAnswers names gate %q, but the factory has no blueprint, so a trial never reaches a gate", a.Gate)
				d.Hint = "remove gateAnswers from this task"
			case len(names) == 0:
				d.Message = fmt.Sprintf("gateAnswers names gate %q, but the blueprint has no gates", a.Gate)
				d.Hint = "remove gateAnswers from this task"
			default:
				d.Message = fmt.Sprintf("gateAnswers names gate %q, which is not a gate of the blueprint", a.Gate)
				d.Hint = "the blueprint's gates are " + joinWith(quoteAll(names), "and")
				if h := didYouMean(suggest(a.Gate, names)); h != "" {
					d.Hint = h + " The blueprint's gates are " + joinWith(quoteAll(names), "and") + "."
				}
			}
			c.Add(d)
		}
	}
}

// allStages returns every stage at any depth, depth-first in document order.
func allStages(m spec.Map[*spec.Stage]) []*spec.Stage {
	var out []*spec.Stage
	for _, e := range m {
		out = append(out, e.Value)
		out = append(out, allStages(e.Value.Stages.Value())...)
	}
	return out
}

func checkXFctlBlock(set *schemas.XFctlSet, doc *spec.Document, use spec.ExtensionUse, level schemas.XFctlLevel, c *diag.Collector) error {
	base := splitPointer(use.KeyPos.Pointer)
	val, ok := valueAt(doc.Value, base)
	if !ok {
		return fmt.Errorf("validate: internal: %s has no value at %q", doc.Path, use.KeyPos.Pointer)
	}
	if err := set.Schema(level).Validate(val); err != nil {
		var verr *jsonschema.ValidationError
		if !errors.As(err, &verr) {
			return fmt.Errorf("validate %s x-fctl: %w", doc.Path, err)
		}
		rebase(verr, base)
		fs, err := newReporter(set, doc).findings(verr)
		if err != nil {
			return err
		}
		for _, fd := range fs {
			d := fd.diagnostic(doc)
			d.Code = xfctlCode(fd.code)
			if h := xfctlHint(doc, base, level, d); h != "" {
				d.Hint = h
			}
			c.Add(d)
		}
		if len(fs) == 0 { // never pass silently
			c.Add(diag.Diagnostic{Code: diag.XFctlInvalidValue, Pos: doc.Pos(pointer(base)),
				Message: displayPath(doc.Value, base) + " does not match fctl's x-fctl schema"})
		}
	}
	switch level {
	case schemas.XFctlFactory, schemas.XFctlWorker:
		checkDeliveryMode(doc, base, level, c)
	case schemas.XFctlStage:
		checkDeliveryMode(doc, base, level, c)
		checkScriptValues(doc, base, c)
	case schemas.XFctlGate:
		checkScriptValues(doc, base, c)
	case schemas.XFctlEdge:
		checkExitCodeValue(doc, base, c)
	}
	return nil
}

// rebase prefixes every instance location in the error tree with base. The
// x-fctl value is validated on its own, but the converter reads locations
// against the whole document.
func rebase(e *jsonschema.ValidationError, base []string) {
	e.InstanceLocation = child(base, e.InstanceLocation...)
	for _, c := range e.Causes {
		rebase(c, base)
	}
}

// xfctlCode maps the converter's schema.* codes to xfctl.* codes. The x-fctl
// schema has no required/oneOf/not keywords (TestXFctlSchemaShape), so only
// unknown-key, wrong-type and invalid-value occur; anything else is mapped to
// invalid-value rather than lost.
func xfctlCode(c diag.Code) diag.Code {
	switch c {
	case diag.SchemaUnknownKey:
		return diag.XFctlUnknownKey
	case diag.SchemaWrongType:
		return diag.XFctlWrongType
	}
	return diag.XFctlInvalidValue
}

// configurableModes returns the settable modes as strings.
func configurableModes() []string {
	var out []string
	for _, m := range spec.ConfigurableDeliveryModes() {
		out = append(out, string(m))
	}
	return out
}

func modeList() string { return orList(quoteAll(configurableModes())) }

// xfctlHint returns the x-fctl specific hint for d, or "" to keep the
// converter's.
func xfctlHint(doc *spec.Document, base []string, level schemas.XFctlLevel, d diag.Diagnostic) string {
	rel, _ := strings.CutPrefix(d.Pointer, pointer(base))
	v, _ := valueAt(doc.Value, splitPointer(d.Pointer))
	modePtr := "/delivery"
	if level == schemas.XFctlFactory {
		modePtr = "/delivery/default"
	}
	m, isMap := v.(map[string]any)
	s, isStr := v.(string)
	nested := level == schemas.XFctlFactory

	switch d.Code {
	case diag.XFctlWrongType:
		switch {
		case !nested && rel == "/delivery" && isMap:
			if def, ok := m["default"].(string); ok {
				return "on a worker or a stage, delivery is the mode itself: write delivery: " + def + "; only factory.yaml nests it under default"
			}
			return "on a worker or a stage, delivery is the mode itself, for example delivery: report; only factory.yaml nests it under default"
		case nested && rel == "/delivery" && isStr:
			mode := "draft-pr"
			if pm, ok := spec.ParseDeliveryMode(s); ok && pm.Configurable() {
				mode = s
			}
			return "in factory.yaml, delivery holds the default mode: write delivery: {default: " + mode + "}"
		case rel == modePtr && v != nil && !isMap:
			return "use one of " + modeList()
		case rel == "" && v != nil:
			if nested {
				return "x-fctl holds fctl settings as a mapping, for example x-fctl: {delivery: {default: draft-pr}}"
			}
			return "x-fctl holds fctl settings as a mapping, for example x-fctl: {delivery: report}"
		}
	case diag.XFctlUnknownKey:
		if !nested && rel == "/maxStageVisits" {
			return "maxStageVisits applies to the whole factory: set it under x-fctl at the top of factory.yaml"
		}
		if h := placeHint(level, rel); h != "" {
			return h
		}
	case diag.XFctlInvalidValue:
		if rel == "/backlog/label" {
			return "a label is up to 40 letters, digits, spaces, dots, slashes, dashes or underscores, starting with a letter or digit and not ending in a space"
		}
		if rel == "/maxStageVisits" {
			return fmt.Sprintf("maxStageVisits is how many times one stage may start in a single run (default %d); use a whole number of %d or more",
				spec.MaxStageVisitsDefault, spec.MaxStageVisitsMin)
		}
	}
	return ""
}

// placeHint explains a key that x-fctl defines at another place.
func placeHint(level schemas.XFctlLevel, rel string) string {
	switch {
	case rel == "/exitCode" && level != schemas.XFctlEdge:
		return "exitCode goes on each conditional edge of the stage: an item of its to list, next to stage and when"
	case (rel == "/script" || rel == "/timeout") && level != schemas.XFctlStage && level != schemas.XFctlGate:
		return rel[1:] + " goes on a blueprint stage or on one of its gates"
	case (rel == "/parallel" || rel == "/readOnly") && level != schemas.XFctlStage:
		return rel[1:] + " goes on a blueprint stage"
	case rel == "/delivery" && (level == schemas.XFctlGate || level == schemas.XFctlEdge):
		return "delivery goes on the stage, a worker, or the factory (delivery.default)"
	}
	return ""
}

// checkScriptValues checks what the schema cannot say about script and
// timeout on a stage or a gate: a script mapping needs file, a timeout is a
// positive Go duration, and timeout needs script. Wrong types are left to the
// schema, so nothing is reported twice.
func checkScriptValues(doc *spec.Document, base []string, c *diag.Collector) {
	scriptAt, timeoutAt := child(base, "script"), child(base, "timeout")
	script, hasScript := valueAt(doc.Value, scriptAt)
	if m, ok := script.(map[string]any); ok {
		if _, ok := m["file"]; !ok {
			c.Add(diag.Diagnostic{Code: diag.XFctlInvalidValue, Pos: doc.Pos(pointer(scriptAt)),
				Message: displayPath(doc.Value, scriptAt) + " needs a file key",
				Hint:    "write script: {file: <path relative to the factory root>} or script: <shell command>"})
		}
	}
	t, hasTimeout := valueAt(doc.Value, timeoutAt)
	s, isStr := t.(string)
	if !hasTimeout || !isStr {
		return
	}
	if _, ok := spec.ParseTimeout(s); !ok {
		c.Add(diag.Diagnostic{Code: diag.XFctlInvalidValue, Pos: doc.Pos(pointer(timeoutAt)),
			Message: fmt.Sprintf("%s must be a positive duration, not %s", displayPath(doc.Value, timeoutAt), strconv.Quote(s)),
			Hint:    "write a number and a unit, such as 90s, 20m or 1h; the default is " + formatDuration(spec.ScriptTimeoutDefault)})
	}
	if !hasScript {
		c.Add(diag.Diagnostic{Code: diag.XFctlInvalidValue, Pos: doc.KeyPos(pointer(timeoutAt)),
			Message: displayPath(doc.Value, timeoutAt) + " has no script to limit",
			Hint:    "timeout limits how long a script runs: set script next to it, or remove timeout"})
	}
}

// formatDuration writes d the way a factory would: 30m rather than 30m0s.
func formatDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// checkExitCodeValue checks an exitCode string: only any is allowed. Numbers
// and lists are checked by the schema.
func checkExitCodeValue(doc *spec.Document, base []string, c *diag.Collector) {
	at := child(base, "exitCode")
	v, _ := valueAt(doc.Value, at)
	s, isStr := v.(string)
	if !isStr || s == spec.ExitCodeAny {
		return
	}
	hint := fmt.Sprintf("use a code from %d to %d, a list such as [1, 2], or %s to match every code", spec.ExitCodeMin, spec.ExitCodeMax, spec.ExitCodeAny)
	switch t := strings.TrimSpace(s); {
	case intLiteral.MatchString(t):
		hint = "write it without quotes: " + t
	case strings.EqualFold(t, spec.ExitCodeAny):
		hint = "write it in lower case: " + spec.ExitCodeAny
	}
	c.Add(diag.Diagnostic{Code: diag.XFctlInvalidValue, Pos: doc.Pos(pointer(at)),
		Message: fmt.Sprintf("%s must be an exit code, a list of exit codes or %q, not %s", displayPath(doc.Value, at), spec.ExitCodeAny, strconv.Quote(s)),
		Hint:    hint})
}

// checkDeliveryMode runs for every block, whatever the schema result, and
// acts only when the value at the mode pointer is a string. The schema has no
// enum, so nothing is reported twice.
func checkDeliveryMode(doc *spec.Document, base []string, level schemas.XFctlLevel, c *diag.Collector) {
	at := child(base, "delivery")
	if level == schemas.XFctlFactory {
		at = child(at, "default")
	}
	v, ok := valueAt(doc.Value, at)
	s, isStr := v.(string)
	if !ok || !isStr {
		return
	}
	mode, known := spec.ParseDeliveryMode(s)
	if known && mode.Configurable() {
		return
	}
	p := displayPath(doc.Value, at)
	allowed := modeList()
	if known { // update-pr
		c.Add(diag.Diagnostic{Code: diag.XFctlDeliveryUpdatePR, Pos: doc.Pos(pointer(at)),
			Message: fmt.Sprintf("%s cannot be \"update-pr\": update-pr pushes to an existing pull request, which only a run can name", p),
			Hint:    "pass it per run instead (fctl run --deliver update-pr --pr <number>); here use " + allowed})
		return
	}
	c.Add(diag.Diagnostic{Code: diag.XFctlDeliveryUnknown, Pos: doc.Pos(pointer(at)),
		Message: fmt.Sprintf("unknown delivery mode %s in %s; use %s", strconv.Quote(s), p, allowed),
		Hint:    modeHint(s)})
}

// modeHint explains an unknown mode. Suggestions come from the configurable
// modes only, so update_pr is never corrected into another error.
func modeHint(s string) string {
	modes := configurableModes()
	if h := didYouMean(suggest(s, modes)); h != "" {
		return h
	}
	for _, m := range modes {
		if strings.EqualFold(s, m) {
			return fmt.Sprintf("delivery modes are lower case: %q", m)
		}
	}
	return "report keeps the result in the run record, local exports a patch to the host, draft-pr and pr push a branch and open a pull request"
}

func reportXFctlMisplaced(doc *spec.Document, use spec.ExtensionUse, c *diag.Collector) {
	where := displayPath(doc.Value, splitPointer(use.Object))
	if use.Object == "" {
		where = kindFiles(doc.Kind)
	}
	hint := "move these settings to one of those places, or remove the key"
	if isStartEdge(use.Object) {
		hint = "a scope's start edges cannot route on a script's exit code; put the script on a stage or gate and exitCode on that stage's edges"
	}
	switch use.Object {
	case "/workerDefaults":
		hint = "to set the default delivery mode for every worker, write x-fctl: {delivery: {default: <mode>}} at the top of factory.yaml"
	case "/blueprint":
		hint = "set x-fctl.delivery.default at the top of factory.yaml, or x-fctl.delivery on a stage"
	}
	c.Add(diag.Diagnostic{Code: diag.XFctlMisplaced, Pos: use.KeyPos,
		Message: fmt.Sprintf("fctl does not read x-fctl in %s; it reads x-fctl only at the top of factory.yaml, at the top of a worker's frontmatter, at the top of a benchmark task file, and on blueprint stages, their gates and their conditional edges", where),
		Hint:    hint})
}

// isStartEdge reports whether ptr is an item of a start's to list.
func isStartEdge(ptr string) bool {
	parts := splitPointer(ptr)
	n := len(parts)
	return n >= 3 && parts[n-3] == "start" && parts[n-2] == "to"
}

func kindFiles(k spec.ResourceKind) string {
	switch k {
	case spec.KindAutomation:
		return "automation files"
	case spec.KindRunner:
		return "runner files"
	case spec.KindWebhook:
		return "webhook files"
	case spec.KindScorer:
		return "scorer files"
	case spec.KindBenchmarkSuite:
		return "benchmark suite files"
	case spec.KindBenchmarkTask:
		return "benchmark task files"
	}
	return string(k) + " files"
}
