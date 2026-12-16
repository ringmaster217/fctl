package diag

import (
	"sync"
	"testing"
)

func TestAddFillsSeverityAndNormalizesFile(t *testing.T) {
	var c Collector
	c.Add(Diagnostic{Code: testWarnA, Severity: Error, Pos: Pos{File: `workers\build\worker.md`}, Message: "m"})
	got := c.Sorted()
	if len(got) != 1 {
		t.Fatalf("got %d diagnostics", len(got))
	}
	if got[0].Severity != Warning {
		t.Errorf("severity = %v, want warning from registry", got[0].Severity)
	}
	if got[0].File != "workers/build/worker.md" {
		t.Errorf("file = %q", got[0].File)
	}
}

func TestAddf(t *testing.T) {
	var c Collector
	c.Addf(testErrA, Pos{File: "factory.yaml", Line: 3}, "bad %s %d", "thing", 7)
	got := c.Sorted()[0]
	if got.Message != "bad thing 7" || got.Line != 3 || got.Severity != Error {
		t.Errorf("got %+v", got)
	}
}

func TestAddPanics(t *testing.T) {
	var c Collector
	mustPanic(t, "unregistered", func() { c.Add(Diagnostic{Code: "no.such-code", Message: "m"}) })
	mustPanic(t, "empty message", func() { c.Add(Diagnostic{Code: testErrA, Message: "  "}) })
	if len(c.Sorted()) != 0 {
		t.Error("a panicking Add recorded a diagnostic")
	}
}

func TestSortedOrder(t *testing.T) {
	mk := func(code Code, file string, line, col int, msg string) Diagnostic {
		return Diagnostic{Code: code, Pos: Pos{File: file, Line: line, Column: col}, Message: msg}
	}
	in := []Diagnostic{
		mk(testErrA, "b.yaml", 1, 1, "m"),
		mk(testErrA, "a.yaml", 2, 1, "m"),
		mk(testErrB, "a.yaml", 1, 5, "m"),
		mk(testErrA, "a.yaml", 1, 5, "z"),
		mk(testErrA, "a.yaml", 1, 5, "a"),
		mk(testErrA, "a.yaml", 1, 2, "m"),
		mk(testWarnA, "", 0, 0, "factory-wide"),
		mk(testErrA, "a.yaml", 0, 0, "no line"),
	}
	want := []struct {
		file      string
		line, col int
		code      Code
		msg       string
	}{
		{"", 0, 0, testWarnA, "factory-wide"},
		{"a.yaml", 0, 0, testErrA, "no line"},
		{"a.yaml", 1, 2, testErrA, "m"},
		{"a.yaml", 1, 5, testErrA, "a"},
		{"a.yaml", 1, 5, testErrA, "z"},
		{"a.yaml", 1, 5, testErrB, "m"},
		{"a.yaml", 2, 1, testErrA, "m"},
		{"b.yaml", 1, 1, testErrA, "m"},
	}
	var c Collector
	for _, d := range in {
		c.Add(d)
	}
	got := c.Sorted()
	if len(got) != len(want) {
		t.Fatalf("got %d diagnostics, want %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.File != w.file || g.Line != w.line || g.Column != w.col || g.Code != w.code || g.Message != w.msg {
			t.Errorf("[%d] got %s:%d:%d %s %q; want %s:%d:%d %s %q",
				i, g.File, g.Line, g.Column, g.Code, g.Message, w.file, w.line, w.col, w.code, w.msg)
		}
	}
}

func TestSortedReturnsCopy(t *testing.T) {
	var c Collector
	c.Addf(testErrA, Pos{}, "one")
	got := c.Sorted()
	got[0].Message = "changed"
	if c.Sorted()[0].Message != "one" {
		t.Error("mutating the result changed the collector")
	}
}

func TestCountsAndHasErrors(t *testing.T) {
	var c Collector
	if c.HasErrors() {
		t.Error("empty collector has errors")
	}
	c.Addf(testWarnA, Pos{}, "w1")
	c.Addf(testWarnA, Pos{}, "w2")
	if c.HasErrors() {
		t.Error("warnings only: HasErrors = true")
	}
	c.Addf(testErrA, Pos{}, "e")
	errs, warns := c.Counts()
	if errs != 1 || warns != 2 || !c.HasErrors() {
		t.Errorf("Counts = %d, %d; HasErrors = %v", errs, warns, c.HasErrors())
	}
}

func TestConcurrentAdd(t *testing.T) {
	var c Collector
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			c.Addf(testErrA, Pos{File: "f"}, "m")
			_ = c.Sorted()
			c.Counts()
		})
	}
	wg.Wait()
	if errs, _ := c.Counts(); errs != 100 {
		t.Errorf("errors = %d, want 100", errs)
	}
}
