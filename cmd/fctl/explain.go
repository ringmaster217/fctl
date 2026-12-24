package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/resolve"
)

// maxAlignedValue is the longest value (in runes) that still sets the width of
// the value column; a longer value just gets two spaces before its source.
const maxAlignedValue = 40

type explainRow struct{ label, value, source string }

type explainBlock struct {
	header string
	rows   []explainRow
}

// writeExplainText renders res as described in docs/validate.md#explain: one
// block per worker, automation and scorer, then the blueprint's visit limit
// and one block per stage, then one block per benchmark suite, with label, value and source columns aligned
// across all blocks.
func writeExplainText(w io.Writer, res *resolve.Resolution, bp *blueprintExplain, judges map[string]scorerExplain, suites []suiteExplain) error {
	var blocks []explainBlock
	for _, wk := range res.Workers {
		blocks = append(blocks, workerBlock(wk))
	}
	for _, a := range res.Automations {
		blocks = append(blocks, automationBlock(a))
	}
	for _, s := range res.Scorers {
		b := scorerBlock(s)
		if j, ok := judges[s.Slug]; ok {
			b.rows = append(b.rows[:1], append(judgeRows(j), b.rows[1:]...)...)
		}
		blocks = append(blocks, b)
	}
	blocks = append(blocks, blueprintBlocks(bp)...)
	blocks = append(blocks, suiteBlocks(suites)...)

	var wl, wv int
	for _, b := range blocks {
		for _, r := range b.rows {
			wl = max(wl, utf8.RuneCountInString(r.label))
			if n := utf8.RuneCountInString(r.value); r.source != "" && n <= maxAlignedValue {
				wv = max(wv, n)
			}
		}
	}

	var out strings.Builder
	for i, b := range blocks {
		if i > 0 {
			out.WriteString("\n")
		}
		out.WriteString(b.header + "\n")
		for _, r := range b.rows {
			line := "  " + pad(r.label, wl) + "  " + r.value
			if r.source != "" {
				line = "  " + pad(r.label, wl) + "  " + pad(r.value, wv) + "  " + r.source
			}
			out.WriteString(strings.TrimRight(line, " ") + "\n")
		}
	}
	_, err := io.WriteString(w, out.String())
	return err
}

func pad(s string, width int) string {
	if n := utf8.RuneCountInString(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

func workerBlock(w *resolve.Worker) explainBlock {
	rows := []explainRow{{label: "role", value: w.Role}}
	if w.Extends != "" {
		rows = append(rows, explainRow{label: "extends", value: w.Extends})
	}
	return explainBlock{
		header: fmt.Sprintf("worker %s (%s)", w.Name, w.Path),
		rows:   append(rows, configRows(&w.Config)...),
	}
}

func automationBlock(a *resolve.Automation) explainBlock {
	rows := []explainRow{{label: "enabled", value: fmt.Sprint(a.Enabled)}}
	t := a.Target
	target := string(t.Kind) + " " + t.Name
	switch {
	case t.Name == "":
		target = string(t.Kind) + " (unresolved)"
	case t.StageWorker != "":
		target += " (worker " + t.StageWorker + ")"
	}
	rows = append(rows, explainRow{label: "target", value: target, source: t.Source.String()})
	if a.Config != nil {
		rows = append(rows, configRows(a.Config)...)
	}
	return explainBlock{header: fmt.Sprintf("automation %s (%s)", a.Name, a.Path), rows: rows}
}

func scorerBlock(s *resolve.Scorer) explainBlock {
	rows := []explainRow{{label: "name", value: s.Name}}
	rows = append(rows, settingRows(s.Config.Settings())...)
	return explainBlock{header: fmt.Sprintf("scorer %s (%s)", s.Slug, s.Path), rows: rows}
}

// configRows is the settings, effective egress, repositories and skills of
// a worker-style config.
func configRows(c *resolve.Config) []explainRow {
	rows := settingRows(c.Settings())
	for i, r := range rows {
		if r.label == "networkPolicy" {
			rows = slices.Insert(rows, i+1, egressRows("egress", configEgress(c), harnessType(c))...)
			break
		}
	}

	if len(c.Repositories) == 0 {
		rows = append(rows, explainRow{label: "repositories", value: "(none)"})
	}
	for i, r := range c.Repositories {
		value := r.Owner + "/" + r.Name
		var notes []string
		if r.CodeForge != "" {
			notes = append(notes, r.CodeForge)
		}
		if r.Deferred {
			notes = append(notes, "deferred")
		}
		if len(notes) > 0 {
			value += " (" + strings.Join(notes, ", ") + ")"
		}
		rows = append(rows, explainRow{label: firstLabel(i, "repositories"), value: value, source: r.Declared.String()})
		for _, by := range r.RequiredBy {
			rows = append(rows, explainRow{value: "  required by", source: by.String()})
		}
	}

	if len(c.Skills) == 0 {
		rows = append(rows, explainRow{label: "skills", value: "(none)"})
	}
	for i, s := range c.Skills {
		rows = append(rows, explainRow{label: firstLabel(i, "skills"), value: s.Name, source: s.Source.String()})
		for _, sh := range s.Shadows {
			rows = append(rows, explainRow{value: "  shadows", source: sh.String()})
		}
	}
	return rows
}

// harnessType is c's effective harness type, the default when unset.
func harnessType(c *resolve.Config) string {
	if c.Harness.Type.State == resolve.Set && c.Harness.Type.Value != "" {
		return c.Harness.Type.Value
	}
	return harness.Default
}

// configEgress is c's effective egress under its harness's platform hosts.
func configEgress(c *resolve.Config) resolve.Egress {
	return c.Egress(harness.Builtin.PlatformHosts(harnessType(c)))
}

// egressRows renders an effective egress: "full", or the hosts a container
// may reach (platform hosts first) and the hosts denied, each with its
// source.
func egressRows(label string, e resolve.Egress, harnessType string) []explainRow {
	if e.Full {
		return []explainRow{{label: label, value: "full (no networkPolicy applies)"}}
	}
	rows := []explainRow{{label: label, value: "only these hosts", source: e.Policy.String()}}
	for _, h := range e.Allowed {
		src := h.Source.String()
		if h.Platform {
			src = "(platform host of " + harnessType + ")"
		}
		rows = append(rows, explainRow{value: "  " + h.Host, source: src})
	}
	for _, h := range e.Denied {
		rows = append(rows, explainRow{value: "  denied " + h.Host, source: h.Source.String()})
	}
	return rows
}

func firstLabel(i int, label string) string {
	if i == 0 {
		return label
	}
	return ""
}

func settingRows(ss []resolve.Setting) []explainRow {
	rows := make([]explainRow, 0, len(ss))
	for _, s := range ss {
		r := explainRow{label: s.Key}
		switch s.State {
		case resolve.Unset:
			r.value = "(unset)"
		case resolve.Cleared:
			r.value, r.source = "(cleared)", s.Source.String()
		default:
			r.value, r.source = formatValue(s.Value), s.Source.String()
		}
		rows = append(rows, r)
	}
	return rows
}

// formatValue renders a Setting.Value. It panics on a type it does not know,
// so a new resolve type fails a test rather than a user.
func formatValue(v any) string {
	switch v := v.(type) {
	case string:
		if v == "" {
			return `""`
		}
		return v
	case []string:
		return strings.Join(v, ", ")
	case resolve.HarnessAuth:
		if v.SecretName != "" {
			return v.Source + ": " + v.SecretName
		}
		return v.Source
	case []resolve.MCPServer:
		parts := make([]string, len(v))
		for i, m := range v {
			if m.URL != "" {
				parts[i] = m.Name + " (" + m.URL + ")"
			} else {
				parts[i] = m.Name + " (" + strings.Join(append([]string{m.Command}, m.Args...), " ") + ")"
			}
		}
		return strings.Join(parts, ", ")
	case resolve.NetworkPolicy:
		var parts []string
		if len(v.AllowedHosts) > 0 {
			parts = append(parts, "allow "+strings.Join(v.AllowedHosts, ", "))
		}
		if len(v.DeniedHosts) > 0 {
			parts = append(parts, "deny "+strings.Join(v.DeniedHosts, ", "))
		}
		if len(parts) == 0 {
			return "{} (platform hosts only)"
		}
		return strings.Join(parts, "; ")
	case []resolve.Hook:
		parts := make([]string, len(v))
		for i, h := range v {
			parts[i] = h.Format + " " + h.Path
			if h.Repository != nil {
				parts[i] += " in " + h.Repository.Owner + "/" + h.Repository.Name
			}
		}
		return strings.Join(parts, ", ")
	default:
		panic(fmt.Sprintf("explain: no formatter for %T", v))
	}
}
