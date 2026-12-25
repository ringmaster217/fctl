package workspace

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRunScript(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpqr")
	sb := e.start(t)
	for _, c := range []struct {
		name string
		req  ScriptRequest
		code int
		tail string
	}{
		{"pass", ScriptRequest{Inline: "echo ok"}, 0, "ok"},
		{"fail", ScriptRequest{Inline: "echo out; echo more; exit 3"}, 3, "out\nmore"},
		{"stderr", ScriptRequest{Inline: "echo err >&2; exit 1"}, 1, "err"},
		{"env", ScriptRequest{Inline: `echo "$API_KEY"`, Env: map[string]string{"API_KEY": "k1"}}, 0, "k1"},
		{"file", ScriptRequest{File: []byte("#!/bin/sh\necho from a file\nexit 4\n"), Name: "scripts/check.sh"}, 4, "from a file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := c.req
			req.Sandbox = sb
			var log bytes.Buffer
			var lines []string
			req.Log, req.OnLine = &log, func(stream, line string) { lines = append(lines, stream+": "+line) }
			res, err := RunScript(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if res.ExitCode != c.code || res.TimedOut || res.Tail != c.tail {
				t.Errorf("result %+v", res)
			}
			if len(lines) == 0 || !strings.HasPrefix(log.String(), "$ ") {
				t.Errorf("lines %v, log %q", lines, log.String())
			}
		})
	}
}

func TestRunScriptTimeout(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpqr")
	start := time.Now()
	res, err := RunScript(ctx, ScriptRequest{Sandbox: e.start(t), Inline: "echo started; sleep 30", Timeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != ExitTimedOut || !res.TimedOut || res.Tail != "started\nfctl: the script timed out after 300ms and was stopped" {
		t.Errorf("result %+v", res)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestRunScriptTail(t *testing.T) {
	e := newEnv(t, "0abcdefghjkmnpqr")
	sb := e.start(t)
	res, err := RunScript(ctx, ScriptRequest{Sandbox: sb, Inline: "for i in $(seq 1 80); do echo line $i; done"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(res.Tail, "\n")
	if len(lines) != ScriptTailLines || lines[0] != "line 31" || lines[len(lines)-1] != "line 80" {
		t.Errorf("tail has %d lines, %q … %q", len(lines), lines[0], lines[len(lines)-1])
	}
	long := strings.Repeat("x", 200)
	res, err = RunScript(ctx, ScriptRequest{Sandbox: sb, Inline: fmt.Sprintf("for i in $(seq 1 40); do echo $i-%s; done", long)})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tail) > ScriptTailBytes || !strings.HasSuffix(res.Tail, "40-"+long) || strings.HasPrefix(res.Tail, "x") {
		t.Errorf("tail of %d bytes starts %q", len(res.Tail), res.Tail[:20])
	}
}
