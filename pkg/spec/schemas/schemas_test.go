package schemas

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const pinnedCommit = "b1eb020dfc8de1c475c6bfdc8d2a9b6274370785"

func TestEmbeddedFileSet(t *testing.T) {
	want := []string{
		"automation", "benchmark-suite", "benchmark-task", "common",
		"factory", "runner", "scorer", "webhook", "worker",
	}
	entries, err := fs.ReadDir(files, "0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, strings.TrimSuffix(e.Name(), ".schema.json"))
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("embedded files = %v, want %v", got, want)
	}
	if got := Versions(); len(got) != 1 || got[0] != "0.2.0" {
		t.Fatalf("Versions() = %v, want [0.2.0]", got)
	}
}

// TestUpstreamChecksums catches hand edits: the vendored files may change only
// by running scripts/sync-schemas.sh, which rewrites UPSTREAM.
func TestUpstreamChecksums(t *testing.T) {
	f, err := os.Open(filepath.Join("0.2.0", "UPSTREAM"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	sums := map[string]string{}
	var commit string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "commit: "); ok {
			commit = v
			continue
		}
		if fields := strings.Fields(line); len(fields) == 2 && len(fields[0]) == 64 {
			sums[fields[1]] = fields[0]
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if commit != pinnedCommit {
		t.Errorf("UPSTREAM commit = %q, want %q; update pinnedCommit if the refresh was deliberate", commit, pinnedCommit)
	}

	entries, err := os.ReadDir("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if name == "UPSTREAM" {
			continue
		}
		data, err := os.ReadFile(filepath.Join("0.2.0", name))
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(data)
		want, ok := sums[name]
		if !ok {
			t.Errorf("%s is not listed in UPSTREAM", name)
			continue
		}
		if got := hex.EncodeToString(h[:]); got != want {
			t.Errorf("%s sha256 = %s, UPSTREAM says %s (hand edit? use scripts/sync-schemas.sh)", name, got, want)
		}
		checked++
	}
	if checked != len(sums) {
		t.Errorf("UPSTREAM lists %d files, directory has %d", len(sums), checked)
	}
}

func TestCompileAll(t *testing.T) {
	set, err := Load("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if set.Version() != "0.2.0" {
		t.Errorf("Version() = %q", set.Version())
	}
	for _, k := range Kinds() {
		if set.Schema(k) == nil {
			t.Errorf("Schema(%s) is nil", k)
		}
	}
}

// TestCompileCommonDefs compiles every $defs entry of common.schema.json on its
// own, so a broken definition fails even if no resource references it yet.
func TestCompileCommonDefs(t *testing.T) {
	c, err := newCompiler("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	f, err := files.Open("0.2.0/common.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	doc, err := jsonschema.UnmarshalJSON(f)
	if err != nil {
		t.Fatal(err)
	}
	defs := doc.(map[string]any)["$defs"].(map[string]any)
	if len(defs) < 20 {
		t.Fatalf("only %d $defs found in common.schema.json", len(defs))
	}
	for name := range defs {
		if _, err := c.Compile(schemaURL("0.2.0", "common") + "#/$defs/" + name); err != nil {
			t.Errorf("compile common $defs/%s: %v", name, err)
		}
	}
}

func decode(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(s))
	if err != nil {
		t.Fatalf("bad test JSON %s: %v", s, err)
	}
	return v
}

var minimalValid = map[Kind]string{
	KindFactory: `{"schemaVersion":"0.2.0","name":"demo",
		"repositories":[{"owner":"acme","name":"app"}],
		"workerDefaults":{"model":"claude-sonnet-5-5"}}`,
	KindWorker:     `{"model":"claude-sonnet-5-5"}`,
	KindAutomation: `{"worker":"foreman","triggers":[{"provider":"github","event":"pull_request_opened"}]}`,
	KindRunner:     `{"platform":{"linux":{"dockerImage":"ubuntu:24.04"}}}`,
	KindWebhook:    `{"secretName":"WEBHOOK_SECRET"}`,
	KindScorer: `{"name":"quality","passingScore":1,"workers":["foreman"],
		"labels":[{"value":"good","score":1},{"value":"bad","score":0}]}`,
	KindBenchmarkSuite: `{"name":"suite","worker":"foreman"}`,
	KindBenchmarkTask:  `{"title":"Fix bug","prompt":"Fix it","successCriteria":"Tests pass"}`,
}

var minimalInvalid = map[Kind]string{
	KindFactory: `{"schemaVersion":"0.3.0","name":"demo",
		"repositories":[{"owner":"acme","name":"app"}],
		"workerDefaults":{"model":"claude-sonnet-5-5"}}`,
	KindWorker:     `{"model":"claude-sonnet-5-5","bogus":true}`,
	KindAutomation: `{"triggers":[]}`,
	KindRunner:     `{"platform":{"linux":{"dockerImage":"ubuntu:24.04"},"mac":{}}}`,
	KindWebhook:    `{"secretName":"S","signatureScheme":"hmac-sha256"}`,
	KindScorer: `{"name":"quality","passingScore":1,"workers":["foreman"],"stages":["a"],
		"labels":[{"value":"good","score":1},{"value":"bad","score":0}]}`,
	KindBenchmarkSuite: `{"name":"suite","worker":"foreman","stage":"a"}`,
	KindBenchmarkTask:  `{"title":"Fix bug","prompt":"Fix it"}`,
}

func TestMinimalDocuments(t *testing.T) {
	set, err := Load("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range Kinds() {
		valid, ok := minimalValid[k]
		if !ok {
			t.Fatalf("no minimal valid document for %s", k)
		}
		invalid, ok := minimalInvalid[k]
		if !ok {
			t.Fatalf("no minimal invalid document for %s", k)
		}
		t.Run(string(k)+"/valid", func(t *testing.T) {
			if err := set.Schema(k).Validate(decode(t, valid)); err != nil {
				t.Errorf("minimal %s document rejected: %v", k, err)
			}
		})
		t.Run(string(k)+"/invalid", func(t *testing.T) {
			if err := set.Schema(k).Validate(decode(t, invalid)); err == nil {
				t.Errorf("invalid %s document accepted", k)
			}
		})
	}
}

func TestUnsupportedVersion(t *testing.T) {
	set, err := Load("0.3.0")
	if set != nil || !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("Load(0.3.0) = %v, %v; want ErrUnsupportedVersion", set, err)
	}
	if !strings.Contains(err.Error(), "0.2.0") {
		t.Errorf("error %q does not name the supported version", err)
	}
}

func TestSchemaPanicsOnUnknownKind(t *testing.T) {
	set, err := Load("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Error("Schema(unknown) did not panic")
		}
	}()
	set.Schema("nope")
}

func TestLoadCached(t *testing.T) {
	const n = 16
	sets := make([]*Set, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := Load("0.2.0")
			if err != nil {
				t.Error(err)
				return
			}
			sets[i] = s
			// Validate concurrently too: compiled schemas must be safe to share.
			_ = s.Schema(KindWorker).Validate(map[string]any{"model": "m"})
		}()
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if sets[i] != sets[0] {
			t.Fatal("Load returned different *Set values for the same version")
		}
	}
}

// TestDenyLoader proves refs cannot escape the vendored files.
func TestDenyLoader(t *testing.T) {
	c := jsonschema.NewCompiler()
	c.UseLoader(denyLoader{})
	if err := c.AddResource("https://fctl.local/schemas/x/a.schema.json",
		decode(t, `{"$schema":"https://json-schema.org/draft/2020-12/schema","$ref":"missing.schema.json#/$defs/x"}`)); err != nil {
		t.Fatal(err)
	}
	_, err := c.Compile("https://fctl.local/schemas/x/a.schema.json")
	if err == nil || !strings.Contains(err.Error(), "not a vendored schema") {
		t.Fatalf("Compile with dangling ref: err = %v, want deny-loader error", err)
	}
}

func TestLookupRoots(t *testing.T) {
	set, err := Load("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range Kinds() {
		root := set.Schema(k)
		rel := set.Relative(root.Location)
		if want := string(k) + ".schema.json#"; rel != want {
			t.Errorf("Relative(%s root) = %q, want %q", k, rel, want)
		}
		if got, ok := set.Lookup(rel); !ok || got != root {
			t.Errorf("Lookup(%q) = %p, %v; want the root %p", rel, got, ok, root)
		}
	}
}

func TestLookupSubschemas(t *testing.T) {
	set, err := Load("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	sch, ok := set.Lookup("common.schema.json#/$defs/modelXorHarnessRequired")
	if !ok || len(sch.OneOf) != 2 {
		t.Fatalf("modelXorHarnessRequired: found=%v schema=%+v", ok, sch)
	}
	sch, ok = set.Lookup("factory.schema.json#/properties/workerDefaults")
	if !ok || sch.Properties["harness"] == nil {
		t.Fatalf("workerDefaults: found=%v", ok)
	}
	if _, ok := set.Lookup("factory.schema.json#/properties/nope"); ok {
		t.Error("Lookup found a schema that does not exist")
	}
}

func TestRelative(t *testing.T) {
	set, err := Load("0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	in := baseURL + "0.2.0/common.schema.json#/$defs/mcpServerEntry/patternProperties/%5Ex-"
	if got, want := set.Relative(in), "common.schema.json#/$defs/mcpServerEntry/patternProperties/^x-"; got != want {
		t.Errorf("Relative = %q, want %q", got, want)
	}
	for _, foreign := range []string{"https://example.com/a.json#/x", "other.json"} {
		if got := set.Relative(foreign); got != foreign {
			t.Errorf("Relative(%q) = %q, want it unchanged", foreign, got)
		}
	}
}
