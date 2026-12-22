package deliver

import (
	"errors"
	"strings"
	"testing"

	"github.com/ringmaster217/fctl/pkg/diag"
	"github.com/ringmaster217/fctl/pkg/spec"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

func modeField(m spec.DeliveryMode) spec.Field[spec.DeliveryMode] {
	return spec.FieldOf(m, diag.Pos{}, diag.Pos{})
}

func TestResolveMode(t *testing.T) {
	worker := spec.DeliveryXFctl{Delivery: modeField(spec.DeliveryLocal)}
	factory := spec.FactoryXFctl{DeliveryDefault: modeField(spec.DeliveryReport)}
	for _, c := range []struct {
		name    string
		in      ModeInput
		mode    spec.DeliveryMode
		source  string
		pr      PRRef
		wantErr string
	}{
		{name: "default", in: ModeInput{}, mode: spec.DeliveryDraftPR, source: SourceDefault},
		{name: "factory", in: ModeInput{Factory: factory}, mode: spec.DeliveryReport, source: SourceFactory},
		{name: "worker beats factory", in: ModeInput{Worker: worker, Factory: factory}, mode: spec.DeliveryLocal, source: SourceWorker},
		{name: "flag beats all", in: ModeInput{Flag: "pr", Stage: modeField(spec.DeliveryReport), Worker: worker, Factory: factory}, mode: spec.DeliveryPR, source: SourceFlag},
		{name: "stage beats worker", in: ModeInput{Stage: modeField(spec.DeliveryPR), Worker: worker, Factory: factory}, mode: spec.DeliveryPR, source: SourceStage},
		{name: "every flag mode", in: ModeInput{Flag: "report"}, mode: spec.DeliveryReport, source: SourceFlag},
		{name: "local flag", in: ModeInput{Flag: "local"}, mode: spec.DeliveryLocal, source: SourceFlag},
		{name: "draft-pr flag", in: ModeInput{Flag: "draft-pr"}, mode: spec.DeliveryDraftPR, source: SourceFlag},
		{name: "update-pr", in: ModeInput{Flag: "update-pr", PR: "acme/widget#7", Worker: worker}, mode: spec.DeliveryUpdatePR, source: SourceFlag, pr: PRRef{"acme", "widget", 7}},
		{name: "update-pr number", in: ModeInput{Flag: "update-pr", PR: "12"}, mode: spec.DeliveryUpdatePR, source: SourceFlag, pr: PRRef{Number: 12}},
		{name: "unknown flag", in: ModeInput{Flag: "PR"}, wantErr: `--deliver "PR" is not a delivery mode`},
		{name: "update-pr without --pr", in: ModeInput{Flag: "update-pr"}, wantErr: "needs --pr"},
		{name: "--pr without mode", in: ModeInput{PR: "7"}, wantErr: "only used with --deliver update-pr (this run's mode is draft-pr, from default)"},
		{name: "--pr with worker mode", in: ModeInput{PR: "7", Worker: worker}, wantErr: "mode is local, from worker"},
		{name: "--pr with flag", in: ModeInput{Flag: "pr", PR: "7"}, wantErr: "only used with --deliver update-pr"},
		{name: "bad --pr", in: ModeInput{Flag: "update-pr", PR: "seven"}, wantErr: "is not a pull request"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, err := ResolveMode(c.in)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) || !errors.Is(err, ErrUsage) {
					t.Fatalf("err = %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if m.Mode != c.mode || m.Source != c.source || m.PR != c.pr {
				t.Fatalf("got %+v", m)
			}
		})
	}
}

func TestEarlierPRs(t *testing.T) {
	got := EarlierPRs(
		[]string{"https://github.com/acme/widget/pull/4", "https://github.com/acme/api/pull/9", "not a url"},
		[]string{"acme/api:fctl/abc-x", "acme/widget:fctl/abc-x"})
	want := []EarlierPR{
		{PR: PRRef{"acme", "widget", 4}, URL: "https://github.com/acme/widget/pull/4", Branch: "fctl/abc-x"},
		{PR: PRRef{"acme", "api", 9}, URL: "https://github.com/acme/api/pull/9", Branch: "fctl/abc-x"},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("got %+v", got)
	}
	if got := EarlierPRs([]string{"https://github.com/acme/widget/pull/4"}, nil); got != nil {
		t.Fatalf("a pull request without a pushed branch: %+v", got)
	}
}

func TestParsePR(t *testing.T) {
	for in, want := range map[string]PRRef{
		"7":                                      {Number: 7},
		"#7":                                     {Number: 7},
		" 42 ":                                   {Number: 42},
		"acme/widget#7":                          {"acme", "widget", 7},
		"acme/my.repo_x#7":                       {"acme", "my.repo_x", 7},
		"https://github.com/acme/widget/pull/7":  {"acme", "widget", 7},
		"https://github.com/acme/widget/pull/7/": {"acme", "widget", 7},
	} {
		got, err := ParsePR(in)
		if err != nil || got != want {
			t.Errorf("ParsePR(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "+3", "x", "acme/widget", "acme/widget#x", "https://github.com/acme/widget/issues/7", "https://github.com/acme/widget/pull/7/files", "ftp://github.com/acme/widget/pull/7"} {
		if got, err := ParsePR(in); err == nil {
			t.Errorf("ParsePR(%q) = %+v", in, got)
		}
	}
}

func TestPRRefResolve(t *testing.T) {
	one := []workspace.Repo{{Owner: "acme", Name: "widget"}}
	two := append(one, workspace.Repo{Owner: "acme", Name: "api"})
	if r, err := (PRRef{Number: 3}).Resolve(one); err != nil || r != (PRRef{"acme", "widget", 3}) {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := (PRRef{Number: 3}).Resolve(two); err == nil || !strings.Contains(err.Error(), "--pr owner/name#3") {
		t.Fatalf("several: %v", err)
	}
	if _, err := (PRRef{Number: 3}).Resolve(nil); err == nil {
		t.Fatal("no repos accepted")
	}
	if r, err := (PRRef{"ACME", "API", 3}).Resolve(two); err != nil || r != (PRRef{"acme", "api", 3}) {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := (PRRef{"acme", "other", 3}).Resolve(two); err == nil || !strings.Contains(err.Error(), "not one of the worker's repositories") {
		t.Fatalf("other: %v", err)
	}
	if (PRRef{Number: 3}).String() != "#3" || (PRRef{"a", "b", 3}).String() != "a/b#3" {
		t.Fatal("String")
	}
}

func TestPushesToGitHub(t *testing.T) {
	for m, want := range map[spec.DeliveryMode]bool{spec.DeliveryReport: false, spec.DeliveryLocal: false, spec.DeliveryDraftPR: true, spec.DeliveryPR: true, spec.DeliveryUpdatePR: true} {
		if PushesToGitHub(m) != want {
			t.Errorf("%s", m)
		}
	}
}

func TestParseResult(t *testing.T) {
	r, err := ParseResult([]byte(`{"summary":" Did it. ","artifacts":{"report":"/workspace/r.md"},"pr":{"title":" Fix ","body":"b"},"extra":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary != "Did it." || r.Artifacts["report"] != "/workspace/r.md" || r.PR.Title != "Fix" || r.PR.Body != "b" {
		t.Fatalf("%+v", r)
	}
	for in, want := range map[string]string{
		`not json`:                "not JSON",
		`{}`:                      "summary",
		`{"summary":""}`:          "summary",
		`{"summary":3}`:           "summary",
		`{"summary":"s","pr":{}}`: "title",
		`{"summary":"s","pr":{"title":"t","x":1}}`: "x",
		`{"summary":"s","artifacts":{"a":1}}`:      "artifacts",
		`[]`:                                       "contract",
	} {
		if _, err := ParseResult([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseResult(%s) = %v, want %q", in, err, want)
		}
	}
	big := `{"summary":"` + strings.Repeat("x", MaxResultSize) + `"}`
	if _, err := ParseResult([]byte(big)); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("big: %v", err)
	}
}

func TestCollect(t *testing.T) {
	c := Collect([]byte(`{"summary":"from file"}`), nil, "final")
	if c.Source != FromResultFile || c.Result.Summary != "from file" || c.Note != "" {
		t.Fatalf("%+v", c)
	}
	c = Collect(nil, errors.New("not found"), " final message ")
	if c.Source != FromFinalMessage || c.Result.Summary != "final message" || !strings.Contains(c.Note, "did not write /factory/out/result.json") {
		t.Fatalf("%+v", c)
	}
	c = Collect([]byte(`{"nope":1}`), nil, "final")
	if c.Source != FromFinalMessage || !strings.Contains(c.Note, "does not match the contract") || !strings.Contains(c.Note, "final message") {
		t.Fatalf("%+v", c)
	}
}

func TestInstructionAndSchema(t *testing.T) {
	for _, want := range []string{ResultPath, `"summary"`, `"artifacts"`, `"pr"`, "Do not push"} {
		if !strings.Contains(Instruction, want) {
			t.Errorf("instruction lacks %q", want)
		}
	}
	if !strings.Contains(string(ResultSchema()), `"required": ["summary"]`) {
		t.Error("schema")
	}
}
