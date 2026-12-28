package engine

import (
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ringmaster217/fctl/pkg/blueprint/walk"
	"github.com/ringmaster217/fctl/pkg/sandbox"
	"github.com/ringmaster217/fctl/pkg/store"
	"github.com/ringmaster217/fctl/pkg/workspace"
)

// A person at a gate cannot see the run's workspace, so the files a gated
// stage names in its artifacts are kept with the run and shown with the
// question.
const (
	maxGateFile  = 256 << 10
	maxGateFiles = 8
)

var fileExt = regexp.MustCompile(`^\.[A-Za-z0-9]{1,8}$`)

// GateFile is one of a stage's artifacts, as a gate shows it.
type GateFile struct {
	Name  string // the artifact's name in the result
	Value string // the artifact's value: a path when it names a file
	// Artifact is the run artifact holding the file, and Text its contents;
	// both are empty when the value is not a file fctl kept.
	Artifact string
	Text     string
}

// gateFileName names the run artifact for the i'th artifact of an attempt.
func gateFileName(attempt int, stage string, i int, value string) string {
	ext := path.Ext(value)
	if !fileExt.MatchString(ext) {
		ext = ".txt"
	}
	return store.AttemptArtifact(attempt, stage, fmt.Sprintf("file-%d%s", i+1, ext))
}

// workspaceFile resolves an artifact value to a path under the workspace.
func workspaceFile(workDir, value string) (string, bool) {
	if value == "" || strings.ContainsAny(value, "\n\x00") {
		return "", false
	}
	p := value
	if !path.IsAbs(p) {
		p = path.Join(workDir, p)
	}
	p = path.Clean(p)
	return p, strings.HasPrefix(p, workspace.WorkspaceRoot+"/")
}

// keepGateFiles copies the files a stage's artifacts name out of its
// container, masked. A value that is not a readable text file under the
// workspace is left alone.
func (r *run) keepGateFiles(ctx context.Context, sb sandbox.Sandbox, workDir string, n int, stage string, artifacts map[string]string) {
	s := r.stageSpec(stage)
	if r.p.single || s == nil || len(r.p.g.Gates(s)) == 0 {
		return
	}
	kept := 0
	for i, k := range slices.Sorted(maps.Keys(artifacts)) {
		p, ok := workspaceFile(workDir, artifacts[k])
		if !ok || kept == maxGateFiles {
			continue
		}
		rc, err := sb.CopyOut(ctx, p)
		if err != nil {
			continue
		}
		data, err := sandbox.ReadTarFile(rc, path.Base(p), maxGateFile)
		if err != nil || !utf8.Valid(data) {
			continue
		}
		r.writeArtifact(ctx, gateFileName(n, stage, i, artifacts[k]), []byte(r.masker.String(string(data))))
		kept++
	}
}

// gateFiles returns the artifacts of a stage's latest result, with the
// contents of those kept as files.
func (r *run) gateFiles(ctx context.Context, latest walk.Result) []GateFile {
	var out []GateFile
	for i, k := range slices.Sorted(maps.Keys(latest.Result.Artifacts)) {
		v := latest.Result.Artifacts[k]
		f := GateFile{Name: r.masker.String(k), Value: r.masker.String(v)}
		name := gateFileName(latest.Attempt, latest.Stage, i, v)
		if data, err := r.readArtifact(ctx, name); err == nil {
			f.Artifact, f.Text = name, string(data)
		}
		out = append(out, f)
	}
	return out
}
