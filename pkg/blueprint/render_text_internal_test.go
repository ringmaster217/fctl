package blueprint

import (
	"slices"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                "plain",
		"  a \t b\n c\r\nd ":   "a b c d",
		"nb sp":                "nb sp",
		"a\x1bb":               "a�b",
		"":                     "",
		"line one\nline two\n": "line one line two",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWrap(t *testing.T) {
	long := strings.Repeat("x", 45)
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"empty", "", nil},
		{"short", "a b c", []string{"a b c"}},
		{"exactly 40", strings.Repeat("a", 20) + " " + strings.Repeat("b", 19), []string{strings.Repeat("a", 20) + " " + strings.Repeat("b", 19)}},
		{"41 splits", strings.Repeat("a", 20) + " " + strings.Repeat("b", 20), []string{strings.Repeat("a", 20), strings.Repeat("b", 20)}},
		{"long word alone", "a " + long + " b", []string{"a", long, "b"}},
		{"multi-byte runes count once", strings.Repeat("é", 40), []string{strings.Repeat("é", 40)}},
		{"multi-byte line fills", strings.Repeat("é", 20) + " " + strings.Repeat("é", 19), []string{strings.Repeat("é", 20) + " " + strings.Repeat("é", 19)}},
		{"readme", "(1) A spec is needed, or the requester asked for one.", []string{"(1) A spec is needed, or the requester", "asked for one."}},
		{"newlines joined", "a\nb\n", []string{"a b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wrap(tt.in, 40); !slices.Equal(got, tt.want) {
				t.Errorf("wrap = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIDSuffix(t *testing.T) {
	for in, want := range map[string]string{
		"triage":   "triage",
		"a b":      "a_b",
		"a-b":      "a_b",
		`say "hi"`: "say__hi_",
		"café ☕":   "caf___",
		"_x_":      "_x_",
		"End":      "End",
		"Ünï":      "_n_",
	} {
		if got := idSuffix(in); got != want {
			t.Errorf("idSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMermaidLine(t *testing.T) {
	for in, want := range map[string]string{
		`say "hi"`:       "say #34;hi#34;",
		"a # b":          "a #35; b",
		"a & b":          "a #38; b",
		"<b>x</b>":       "#60;b#62;x#60;/b#62;",
		"`code`":         "#96;code#96;",
		"1. x":           "1#46; x",
		"12) x":          "12#41; x",
		"- x":            "#45; x",
		"+ x":            "#43; x",
		"* x":            "#42; x",
		"-":              "#45;",
		"-x":             "-x",
		"1.5 x":          "1.5 x",
		"(1) x":          "(1) x",
		"x - y":          "x - y",
		"#35;":           "#35;35;",
		"a | b; c %% d":  "a #124; b; c #37;#37; d",
		"50%":            "50#37;",
		"café ☕ end":     "café ☕ end",
		"- `a` & <b> #1": "#45; #96;a#96; #38; #60;b#62; #35;1",
	} {
		if got := mermaidLine(in); got != want {
			t.Errorf("mermaidLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDotString(t *testing.T) {
	for in, want := range map[string]string{
		`say "hi"`:    `say \"hi\"`,
		`a\b`:         `a\\b`,
		`a\nb`:        `a\\nb`,
		`ends with \`: `ends with \\`,
		"plain":       "plain",
		"a & b &lt;":  "a &amp; b &amp;lt;",
	} {
		if got := dotString(in); got != want {
			t.Errorf("dotString(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseFormat(t *testing.T) {
	for _, s := range []string{"mermaid", "dot"} {
		if f, ok := ParseFormat(s); !ok || string(f) != s {
			t.Errorf("ParseFormat(%q) = %q, %v", s, f, ok)
		}
	}
	for _, s := range []string{"Mermaid", "DOT", "svg", ""} {
		if _, ok := ParseFormat(s); ok {
			t.Errorf("ParseFormat(%q) ok, want not ok", s)
		}
	}
	if got := Formats(); !slices.Equal(got, []Format{Mermaid, DOT}) {
		t.Errorf("Formats() = %v", got)
	}
}
