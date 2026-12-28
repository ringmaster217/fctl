package validate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fixtures "github.com/ringmaster217/fctl/internal/corpus"
	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/spec/schemas"
)

var xfctlCodes = []diag.Code{
	diag.XFctlUnknownKey, diag.XFctlWrongType, diag.XFctlInvalidValue,
	diag.XFctlDeliveryUnknown, diag.XFctlDeliveryUpdatePR, diag.XFctlMisplaced, diag.XFctlGateAnswerUnknown,
	diag.XFctlParallelNotScope, diag.XFctlParallelNotChain, diag.XFctlParallelGate, diag.XFctlParallelWriters,
	diag.XFctlScriptNotLeaf, diag.XFctlScriptMultiple, diag.XFctlScriptGateWhen,
	diag.XFctlScriptPathAbsolute, diag.XFctlScriptPathEscapes, diag.XFctlScriptFileMissing, diag.XFctlScriptNotExecutable,
	diag.XFctlExitCodeWithoutScript, diag.XFctlExitCodeMissing, diag.XFctlExitCodeUnreachable, diag.XFctlExitCodesIncomplete,
}

// xfctlWarnings are the x-fctl codes that are warnings; every other one is an error.
var xfctlWarnings = []diag.Code{diag.XFctlExitCodeUnreachable, diag.XFctlExitCodesIncomplete}

// isGraphCode reports whether c comes from the graph-level x-fctl rules
// (xfctl_blueprint.go) rather than from checking one x-fctl value.
func isGraphCode(c diag.Code) bool {
	for _, p := range []string{"xfctl.parallel-", "xfctl.script-", "xfctl.exit-code"} {
		if strings.HasPrefix(string(c), p) {
			return true
		}
	}
	return false
}

func isXFctlCode(c diag.Code) bool { return strings.HasPrefix(string(c), "xfctl.") }

func TestXFctlRegistry(t *testing.T) {
	for _, c := range xfctlCodes {
		info, ok := diag.Lookup(c)
		if !ok {
			t.Errorf("%s is not registered", c)
		} else if want := map[bool]diag.Severity{true: diag.Warning, false: diag.Error}[slices.Contains(xfctlWarnings, c)]; info.Severity != want {
			t.Errorf("%s is a %v, want %v", c, info.Severity, want)
		}
	}
	n := 0
	for _, info := range diag.Codes() {
		if isXFctlCode(info.Code) {
			n++
			if !slices.Contains(xfctlCodes, info.Code) {
				t.Errorf("%s is registered but not in xfctlCodes", info.Code)
			}
		}
	}
	if n != len(xfctlCodes) {
		t.Errorf("%d registered, %d listed", n, len(xfctlCodes))
	}
}

func TestXFctlInvalidCorpus(t *testing.T) {
	n := 0
	for _, name := range subdirs(t, corpus+"/invalid") {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(corpus, "invalid", name)
			ds := pipelineChecks(t, dir)
			extras, err := fixtures.ExtraCodes(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !isXFctlCode(diag.Code(name)) {
				for _, d := range ds {
					if isXFctlCode(d.Code) && !slices.Contains(extras, d.Code) {
						t.Errorf("fixture for %s gained x-fctl diagnostic %s", name, d.Code)
					}
				}
				return
			}
			n++
			for _, p := range fixtures.Check(diag.Code(name), extras, fixtures.Codes(ds)) {
				t.Error(p)
			}
		})
	}
	if n != len(xfctlCodes) {
		t.Errorf("%d x-fctl fixtures, want %d", n, len(xfctlCodes))
	}
}

// xfctlOnly runs just the x-fctl check on files.
func xfctlOnly(t *testing.T, files map[string]string) []diag.Diagnostic {
	t.Helper()
	return pipelineWith(t, writeTree(t, files), xfctlCheck(t))
}

// facX is the base factory with x-fctl text appended (lines start at 10).
func facX(s string) map[string]string {
	return tree(map[string]string{"factory.yaml": baseFactory + s})
}

// workerX is the base tree with a builder worker whose frontmatter has s.
func workerX(s string) map[string]string {
	return tree(map[string]string{"workers/builder/worker.md": "---\nworkerRole: implement\n" + s + "---\nYou build.\n"})
}

// stageX is the base tree with a blueprint whose triage stage has s (indented
// by 6) after "to: end"; triage's x-fctl is on line 19.
func stageX(s string) map[string]string {
	return tree(map[string]string{"factory.yaml": withBlueprint() + s})
}

// gateX is stageX with a gate "check" on triage; s (indented by 10) starts on
// line 23, inside the gate.
func gateX(s string) map[string]string {
	return stageX("      gates:\n        check:\n          prompt: Check.\n          outputs: ok\n" + s)
}

// edgeX is the base tree whose triage stage has one conditional edge to end;
// s (indented by 10) starts on line 21, inside the edge.
func edgeX(s string) map[string]string {
	f := withBlueprint()
	f = strings.Replace(f, "      to: end\n", "      to:\n        - stage: end\n          when: done\n"+s, 1)
	return tree(map[string]string{"factory.yaml": f})
}

// nestedX has a nested scope "build" with a leaf "implement"; s is placed on implement.
func nestedX(s string) map[string]string {
	return tree(map[string]string{
		"workers/builder/worker.md": builderMD,
		"factory.yaml": baseFactory + `blueprint:
  worker: foreman
  start:
    to: build
  stages:
    build:
      worker: builder
      start:
        to: implement
      stages:
        implement:
          worker: builder
          prompt: Implement the change.
          to: end
` + s + "      to: end\n",
	})
}

func TestXFctlCases(t *testing.T) {
	const (
		U  = "xfctl.unknown-key"
		W  = "xfctl.wrong-type"
		I  = "xfctl.invalid-value"
		DU = "xfctl.delivery-unknown"
		UP = "xfctl.delivery-update-pr"
		M  = "xfctl.misplaced"
	)
	none := []string{}
	cases := []invCase{
		{"empty everywhere", func() map[string]string {
			f := stageX("      x-fctl: {}\n")
			f["factory.yaml"] = baseFactory + "x-fctl:\n  delivery: {}\n" + strings.TrimPrefix(f["factory.yaml"], baseFactory)
			f["workers/foreman/worker.md"] = "---\nworkerRole: foreman\nx-fctl: {}\n---\nx\n"
			return f
		}(), none, nil},
		{"visits 1", facX("x-fctl: {maxStageVisits: 1}\n"), none, nil},
		{"visits large", facX("x-fctl: {maxStageVisits: 1000000}\n"), none, nil},
		{"backlog label", facX("x-fctl: {backlog: {label: agent-ready}}\n"), none, nil},
		{"backlog label comma", facX("x-fctl: {backlog: {label: \"a,b\"}}\n"), []string{I + " factory.yaml:10"}, []string{"up to 40"}},
		{"backlog typo", facX("x-fctl: {backlog: {labl: x}}\n"), []string{U + " factory.yaml:10"}, []string{`did you mean "label"?`}},
		{"visits 5.0", facX("x-fctl: {maxStageVisits: 5.0}\n"), none, nil},
		{"visits 0", facX("x-fctl: {maxStageVisits: 0}\n"), []string{I + " factory.yaml:10"}, []string{"whole number of 1 or more"}},
		{"visits negative", facX("x-fctl: {maxStageVisits: -3}\n"), []string{I + " factory.yaml:10"}, nil},
		{"visits fraction", facX("x-fctl: {maxStageVisits: 2.5}\n"), []string{W + " factory.yaml:10"}, []string{"whole number"}},
		{"visits string", facX("x-fctl: {maxStageVisits: \"5\"}\n"), []string{W + " factory.yaml:10"}, []string{"without quotes"}},
		{"visits null", facX("x-fctl: {maxStageVisits: null}\n"), []string{W + " factory.yaml:10"}, nil},
		{"factory typo", facX("x-fctl: {maxStageVisit: 3}\n"), []string{U + " factory.yaml:10"}, []string{`did you mean "maxStageVisits"?`}},
		{"factory delivery typo", facX("x-fctl:\n  delivery: {defalt: pr}\n"), []string{U + " factory.yaml:11"}, []string{`did you mean "default"?`}},
		{"worker typo", workerX("x-fctl: {delivry: report}\n"), []string{U + " workers/builder/worker.md:3"}, []string{`did you mean "delivery"?`}},
		{"worker maxStageVisits", workerX("x-fctl: {maxStageVisits: 3}\n"), []string{U + " workers/builder/worker.md:3"}, []string{"applies to the whole factory"}},
		{"stage maxStageVisits", stageX("      x-fctl: {maxStageVisits: 3}\n"), []string{U + " factory.yaml:19"}, []string{"applies to the whole factory"}},
		{"x- key under x-fctl", facX("x-fctl: {x-note: 1}\n"), []string{U + " factory.yaml:10"}, nil},
		{"worker delivery nested", workerX("x-fctl:\n  delivery:\n    default: report\n"), []string{W + " workers/builder/worker.md:5"}, []string{"write delivery: report"}},
		{"worker delivery empty map", workerX("x-fctl:\n  delivery: {}\n"), []string{W + " workers/builder/worker.md:4"}, []string{"for example delivery: report"}},
		{"factory delivery plain", facX("x-fctl:\n  delivery: report\n"), []string{W + " factory.yaml:11"}, []string{"delivery: {default: report}"}},
		{"factory delivery plain unknown", facX("x-fctl:\n  delivery: nonsense\n"), []string{W + " factory.yaml:11"}, []string{"delivery: {default: draft-pr}"}},
		{"worker delivery number", workerX("x-fctl:\n  delivery: 5\n"), []string{W + " workers/builder/worker.md:4"}, []string{`use one of "report", "local", "draft-pr" or "pr"`}},
		{"stage x-fctl scalar", stageX("      x-fctl: report\n"), []string{W + " factory.yaml:19"}, []string{"holds fctl settings as a mapping"}},
		{"factory x-fctl list", facX("x-fctl: [a]\n"), []string{W + " factory.yaml:10"}, []string{"x-fctl: {delivery: {default: draft-pr}}"}},
		{"x-fctl null", facX("x-fctl:\n"), []string{W + " factory.yaml:10"}, []string{"an empty value in YAML is null"}},
		{"mode underscore", workerX("x-fctl: {delivery: draft_pr}\n"), []string{DU + " workers/builder/worker.md:3"}, []string{`did you mean "draft-pr"?`}},
		{"mode case", workerX("x-fctl: {delivery: Draft-PR}\n"), []string{DU + " workers/builder/worker.md:3"}, []string{"lower case"}},
		{"mode empty", workerX("x-fctl: {delivery: \"\"}\n"), []string{DU + " workers/builder/worker.md:3"}, []string{"run record"}},
		{"mode push", workerX("x-fctl: {delivery: push}\n"), []string{DU + " workers/builder/worker.md:3"}, []string{"run record"}},
		{"mode update_pr", workerX("x-fctl: {delivery: update_pr}\n"), []string{DU + " workers/builder/worker.md:3"}, []string{"run record"}},
		{"update-pr factory", facX("x-fctl:\n  delivery:\n    default: update-pr\n"), []string{UP + " factory.yaml:12"}, []string{"--deliver update-pr"}},
		{"update-pr worker", workerX("x-fctl: {delivery: update-pr}\n"), []string{UP + " workers/builder/worker.md:3"}, nil},
		{"update-pr stage", stageX("      x-fctl: {delivery: update-pr}\n"), []string{UP + " factory.yaml:19"}, nil},
		{"misplaced workerDefaults", tree(map[string]string{"factory.yaml": baseFactory + "  x-fctl:\n    delivery: report\n"}), []string{M + " factory.yaml:10"}, []string{"delivery: {default: <mode>}"}},
		{"misplaced blueprint", tree(map[string]string{"factory.yaml": withBlueprint() + "  x-fctl: {delivery: report}\n"}), []string{M + " factory.yaml:19"}, []string{"x-fctl.delivery on a stage"}},
		{"misplaced start", tree(map[string]string{"factory.yaml": strings.Replace(withBlueprint(), "    to: triage\n", "    to: triage\n    x-fctl: {delivery: report}\n", 1)}), []string{M + " factory.yaml:14"}, nil},
		{"misplaced harness", workerX("harness:\n  type: claude-code\n  x-fctl: {delivery: report}\n"), []string{M + " workers/builder/worker.md:5"}, []string{"remove the key"}},
		{"misplaced runner", tree(map[string]string{"runners/r.yaml": "x-fctl: {delivery: report}\nplatform:\n  linux:\n    dockerImage: ubuntu:24.04\n"}), []string{M + " runners/r.yaml:1"}, []string{"runner files"}},
		{"misplaced automation", tree(map[string]string{"automations/a/automation.md": "---\nx-fctl: {delivery: report}\ntriggers:\n  - provider: github\n    event: issue_labeled\nworker: foreman\n---\nGo.\n"}), []string{M + " automations/a/automation.md:2"}, []string{"automation files"}},
		{"other x- keys ignored", facX("x-acme: {delivery: update-pr}\nx-fctl-notes: 1\nx-fclt: 1\n"), none, nil},
		{"both problems", workerX("x-fctl: {delivery: reprot, bogus: 1}\n"), []string{DU + " workers/builder/worker.md:3", U + " workers/builder/worker.md:3"}, nil},
		{"data map named x-fctl", tree(map[string]string{"factory.yaml": baseFactory + "mcpServers:\n  x-fctl:\n    command: foo\n    env:\n      x-fctl: \"1\"\n"}), none, nil},
		{"nested stage position", nestedX("          x-fctl: {delivery: update-pr}\n"), []string{UP + " factory.yaml:24"}, nil},

		// Parallel scopes, scripts and exit codes (values only; graph rules are in xfctl_blueprint_test.go).
		{"stage new keys", stageX("      x-fctl: {parallel: false, readOnly: false, script: make test, timeout: 90s}\n"), none, nil},
		{"stage file script", func() map[string]string { // the value is fine; xfctlOnly cannot set the executable bit
			f := stageX("      x-fctl:\n        script: {file: scripts/check.sh}\n        timeout: 1h30m\n")
			f["scripts/check.sh"] = "#!/bin/sh\n"
			return f
		}(), []string{"xfctl.script-not-executable factory.yaml:20"}, nil},
		{"gate script", gateX("          x-fctl: {script: make test, timeout: 20m}\n"), none, nil},
		{"edge codes", edgeX("          x-fctl: {exitCode: 0}\n"), none, nil},
		{"edge code list", edgeX("          x-fctl: {exitCode: [1, 2, 255]}\n"), none, nil},
		{"edge code any", edgeX("          x-fctl: {exitCode: any}\n"), none, nil},
		{"edge code 3.0", edgeX("          x-fctl: {exitCode: 3.0}\n"), none, nil},
		{"parallel quoted", stageX("      x-fctl: {parallel: \"true\"}\n"), []string{W + " factory.yaml:19"}, []string{"without quotes: true"}},
		{"readOnly number", stageX("      x-fctl: {readOnly: 1}\n"), []string{W + " factory.yaml:19"}, nil},
		{"script number", stageX("      x-fctl: {script: 5}\n"), []string{W + " factory.yaml:19"}, nil},
		{"script blank", stageX("      x-fctl: {script: \"  \"}\n"), []string{I + " factory.yaml:19"}, []string{"must not be blank"}},
		{"script no file", stageX("      x-fctl: {script: {}}\n"), []string{I + " factory.yaml:19"}, []string{"needs a file key"}},
		{"script other key", stageX("      x-fctl:\n        script:\n          path: x.sh\n"), []string{I + " factory.yaml:21", U + " factory.yaml:21"}, []string{"needs a file key"}},
		{"script file blank", gateX("          x-fctl: {script: {file: \"\"}}\n"), []string{I + " factory.yaml:23"}, []string{"must not be blank"}},
		{"timeout word", stageX("      x-fctl: {script: make, timeout: soon}\n"), []string{I + " factory.yaml:19"}, []string{"positive duration", "default is 30m"}},
		{"timeout negative", gateX("          x-fctl: {script: make, timeout: -5m}\n"), []string{I + " factory.yaml:23"}, nil},
		{"timeout zero", gateX("          x-fctl: {script: make, timeout: 0s}\n"), []string{I + " factory.yaml:23"}, nil},
		{"timeout number", stageX("      x-fctl: {script: make, timeout: 30}\n"), []string{W + " factory.yaml:19"}, nil},
		{"timeout without script", stageX("      x-fctl: {timeout: 5m}\n"), []string{I + " factory.yaml:19"}, []string{"has no script to limit"}},
		{"gate parallel", gateX("          x-fctl: {parallel: true}\n"), []string{U + " factory.yaml:23"}, []string{"parallel goes on a blueprint stage"}},
		{"gate delivery", gateX("          x-fctl: {delivery: report}\n"), []string{U + " factory.yaml:23"}, []string{"delivery goes on the stage"}},
		{"gate exitCode", gateX("          x-fctl: {exitCode: 0}\n"), []string{U + " factory.yaml:23"}, []string{"exitCode goes on each conditional edge"}},
		{"stage exitCode", stageX("      x-fctl: {exitCode: 0}\n"), []string{U + " factory.yaml:19"}, []string{"exitCode goes on each conditional edge"}},
		{"edge script", edgeX("          x-fctl: {script: make}\n"), []string{U + " factory.yaml:21"}, []string{"script goes on a blueprint stage or on one of its gates"}},
		{"code too big", edgeX("          x-fctl: {exitCode: 256}\n"), []string{I + " factory.yaml:21"}, []string{"at most 255"}},
		{"code negative", edgeX("          x-fctl: {exitCode: -1}\n"), []string{I + " factory.yaml:21"}, []string{"at least 0"}},
		{"code fraction", edgeX("          x-fctl: {exitCode: 1.5}\n"), []string{W + " factory.yaml:21"}, nil},
		{"code list empty", edgeX("          x-fctl: {exitCode: []}\n"), []string{I + " factory.yaml:21"}, []string{"must not be empty"}},
		{"code list repeat", edgeX("          x-fctl: {exitCode: [1, 1]}\n"), []string{I + " factory.yaml:21"}, []string{"must be unique"}},
		{"code list item", edgeX("          x-fctl: {exitCode: [1, 300]}\n"), []string{I + " factory.yaml:21"}, []string{"at most 255"}},
		{"code word", edgeX("          x-fctl: {exitCode: all}\n"), []string{I + " factory.yaml:21"}, []string{"a list such as [1, 2]"}},
		{"code quoted", edgeX("          x-fctl: {exitCode: \"0\"}\n"), []string{I + " factory.yaml:21"}, []string{"without quotes: 0"}},
		{"code ANY", edgeX("          x-fctl: {exitCode: ANY}\n"), []string{I + " factory.yaml:21"}, []string{"lower case: any"}},
		{"misplaced start edge", tree(map[string]string{"factory.yaml": strings.Replace(withBlueprint(), "    to: triage\n", "    to:\n      - stage: triage\n        when: always\n        x-fctl: {exitCode: 0}\n", 1)}), []string{M + " factory.yaml:16"}, []string{"start edges cannot route"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			// These rows check single values; graph-level codes count only when a row asks for one.
			ds := slices.DeleteFunc(xfctlOnly(t, tt.files), func(d diag.Diagnostic) bool {
				return isGraphCode(d.Code) && !slices.ContainsFunc(tt.want, func(w string) bool { return strings.HasPrefix(w, string(d.Code)+" ") })
			})
			got := brief(ds)
			if got == nil {
				got = []string{}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("diagnostics\n got: %q\nwant: %q\n%s", got, tt.want, renderDiags(t, ds))
			}
			for _, sub := range tt.contains {
				if !slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
					return strings.Contains(d.Message, sub) || strings.Contains(d.Hint, sub)
				}) {
					t.Errorf("no diagnostic contains %q\n%s", sub, renderDiags(t, ds))
				}
			}
		})
	}
}

func TestXFctlPositionColumn(t *testing.T) {
	ds := xfctlOnly(t, nestedX("          x-fctl: {delivery: update-pr}\n"))
	if len(ds) != 1 || ds[0].Line != 24 || ds[0].Column != 30 {
		t.Fatalf("got %+v", ds)
	}
}

func TestXFctlDeterministic(t *testing.T) {
	files := workerX("x-fctl: {delivery: reprot, bogus: 1}\n")
	files["factory.yaml"] = baseFactory + "x-fctl:\n  maxStageVisit: 3\n  delivery:\n    default: update-pr\n"
	var first string
	for i := range 20 {
		got := string(renderDiags(t, xfctlOnly(t, files)))
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatalf("run %d differs:\n%s\nvs\n%s", i, got, first)
		}
	}
	if first == "" {
		t.Fatal("no diagnostics")
	}
}

func TestXFctlSchemaShape(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal(schemas.XFctlSource(), &doc); err != nil {
		t.Fatal(err)
	}
	// These keywords are banned: the code mapping and hints assume none occur,
	// and an enum would double-report a mode that Go checks.
	banned := []string{"required", "oneOf", "anyOf", "allOf", "if", "not", "propertyNames", "enum"}
	var walkNode func(path string, v any)
	walkNode = func(path string, v any) {
		switch v := v.(type) {
		case map[string]any:
			if props, ok := v["properties"].(map[string]any); ok {
				for k, sub := range props {
					walkNode(path+"/properties/"+k, sub)
				}
			}
			for k, sub := range v {
				if k == "properties" {
					continue
				}
				if slices.Contains(banned, k) {
					t.Errorf("%s uses banned keyword %q", path, k)
				}
				if k == "$defs" {
					for dk, dv := range sub.(map[string]any) {
						walkNode(path+"/$defs/"+dk, dv)
					}
				}
			}
			// A data map (gateAnswers) gives its values' schema as
			// additionalProperties; every other object is closed.
			if ap, isMap := v["additionalProperties"].(map[string]any); isMap {
				walkNode(path+"/additionalProperties", ap)
			} else if v["type"] == "object" && v["additionalProperties"] != false {
				t.Errorf("%s is an object without additionalProperties: false", path)
			}
		}
	}
	walkNode("", doc)
	defs := doc["$defs"].(map[string]any)
	var got []string
	for k := range defs {
		got = append(got, k)
	}
	slices.Sort(got)
	want := []string{"deliveryMode", "script", "timeout"} // shared definitions
	for _, l := range schemas.XFctlLevels() {
		want = append(want, string(l))
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("$defs = %v, want %v", got, want)
	}
}

func TestXFctlSchemaConstants(t *testing.T) {
	var doc struct {
		Defs struct {
			Factory struct {
				Properties struct {
					MaxStageVisits map[string]any `json:"maxStageVisits"`
				} `json:"properties"`
			} `json:"factory"`
			Timeout map[string]any `json:"timeout"`
			Edge    struct {
				Properties struct {
					ExitCode map[string]any `json:"exitCode"`
				} `json:"properties"`
			} `json:"edge"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(schemas.XFctlSource(), &doc); err != nil {
		t.Fatal(err)
	}
	m := doc.Defs.Factory.Properties.MaxStageVisits
	if m["default"] != float64(spec.MaxStageVisitsDefault) || m["minimum"] != float64(spec.MaxStageVisitsMin) {
		t.Errorf("schema says %v", m)
	}
	if _, ok := m["maximum"]; ok {
		t.Error("maxStageVisits must have no maximum")
	}
	if d, ok := doc.Defs.Timeout["default"].(string); !ok || d != formatDuration(spec.ScriptTimeoutDefault) {
		t.Errorf("timeout default = %v, want %s", doc.Defs.Timeout["default"], formatDuration(spec.ScriptTimeoutDefault))
	}
	e := doc.Defs.Edge.Properties.ExitCode
	for _, bounds := range []map[string]any{e, e["items"].(map[string]any)} {
		if bounds["minimum"] != float64(spec.ExitCodeMin) || bounds["maximum"] != float64(spec.ExitCodeMax) {
			t.Errorf("exitCode bounds = %v, want %d..%d", bounds, spec.ExitCodeMin, spec.ExitCodeMax)
		}
	}
}

func TestXFctlDoc(t *testing.T) {
	b, err := os.ReadFile("../../docs/x-fctl.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, c := range xfctlCodes {
		if !strings.Contains(text, "`"+string(c)+"`") {
			t.Errorf("docs/x-fctl.md does not mention `%s`", c)
		}
	}
	for _, m := range spec.DeliveryModes() {
		if !strings.Contains(text, "`"+string(m)+"`") {
			t.Errorf("docs/x-fctl.md does not mention `%s`", m)
		}
	}
}
