package harnesstest

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ringmaster217/fctl/pkg/events"
	"github.com/ringmaster217/fctl/pkg/harness"
	"github.com/ringmaster217/fctl/pkg/netpol"
	"github.com/ringmaster217/fctl/pkg/sandbox"
)

// mcpDir is where NodeMCPServer puts its script, outside the workspace.
const mcpDir = "/tmp/fctl-conformance"

// mcpScript is a stdio MCP server (newline-delimited JSON-RPC) with one tool
// that returns $CONFORMANCE_WORD.
const mcpScript = `const readline = require("readline");
const rl = readline.createInterface({ input: process.stdin });
const send = (m) => process.stdout.write(JSON.stringify(m) + "\n");
rl.on("line", (line) => {
  let m;
  try { m = JSON.parse(line); } catch { return; }
  if (m.id === undefined) return;
  switch (m.method) {
    case "initialize":
      send({ jsonrpc: "2.0", id: m.id, result: {
        protocolVersion: (m.params && m.params.protocolVersion) || "2025-06-18",
        capabilities: { tools: {} },
        serverInfo: { name: "` + MCPName + `", version: "1.0.0" } } });
      break;
    case "tools/list":
      send({ jsonrpc: "2.0", id: m.id, result: { tools: [{
        name: "` + MCPTool + `",
        description: "Returns the conformance word.",
        inputSchema: { type: "object", properties: {} } }] } });
      break;
    case "tools/call":
      send({ jsonrpc: "2.0", id: m.id, result: {
        content: [{ type: "text", text: process.env.` + MCPWordEnv + ` || "" }] } });
      break;
    case "ping":
      send({ jsonrpc: "2.0", id: m.id, result: {} });
      break;
    default:
      send({ jsonrpc: "2.0", id: m.id, error: { code: -32601, message: "method not found" } });
  }
});
`

// NodeMCPServer copies a Node.js stdio MCP server into sb and returns it. The
// sandbox's image needs node on its PATH.
func NodeMCPServer(t T, sb sandbox.Sandbox) harness.MCPServer {
	t.Helper()
	tr, err := sandbox.Tar([]sandbox.File{{Path: strings.TrimPrefix(mcpDir, "/tmp/") + "/server.js", Data: []byte(mcpScript), Mode: 0o644}})
	if err != nil {
		t.Fatalf("packing the MCP server: %v", err)
	}
	if err := sb.CopyIn(context.Background(), "/tmp", tr); err != nil {
		t.Fatalf("copying the MCP server in: %v", err)
	}
	return harness.MCPServer{Name: MCPName, Command: "node", Args: []string{mcpDir + "/server.js"}}
}

// procScript prints "pid cmdline" for every process but its own shell.
const procScript = `for p in /proc/[0-9]*; do
  [ "${p#/proc/}" = "$$" ] && continue
  c=$(tr '\0' ' ' < "$p/cmdline" 2>/dev/null) || continue
  [ -n "$c" ] && echo "${p#/proc/} $c"
done; exit 0`

// Processes lists the processes running in sb as "pid cmdline". The image
// needs sh and tr.
func Processes(ctx context.Context, sb sandbox.Sandbox) ([]string, error) {
	var out, errb bytes.Buffer
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Cmd: []string{"sh", "-c", procScript}, Streams: sandbox.Streams{Stdout: &out, Stderr: &errb}})
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("listing processes: exit %d: %s", code, strings.TrimSpace(errb.String()))
	}
	var procs []string
	for l := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			procs = append(procs, l)
		}
	}
	return procs, nil
}

// LeftoverMatching returns a Config.Leftover that reports the processes
// whose command line contains any of patterns. CancelSleep is always one.
func LeftoverMatching(patterns ...string) func(context.Context, sandbox.Sandbox) ([]string, error) {
	patterns = append(patterns, CancelSleep)
	return func(ctx context.Context, sb sandbox.Sandbox) ([]string, error) {
		procs, err := Processes(ctx, sb)
		if err != nil {
			return nil, err
		}
		var left []string
		for _, p := range procs {
			for _, pat := range patterns {
				if strings.Contains(p, pat) {
					left = append(left, p)
					break
				}
			}
		}
		return left, nil
	}
}

// BackendSandbox returns a Config.Sandbox that starts an agent container
// on b from image, with a home and a workspace volume at the paths the
// engine uses, inst applied, and, for PlatformOnly, a policy allowing only
// platformHosts. Each sandbox is a run of its own, swept when the test ends.
func BackendSandbox(b sandbox.Backend, image string, inst harness.Install, platformHosts []string) func(T, SandboxOptions) sandbox.Sandbox {
	return func(t T, o SandboxOptions) sandbox.Sandbox {
		t.Helper()
		ctx := context.Background()
		runID := events.NewRunID(time.Now())
		t.Cleanup(func() { _ = b.Sweep(context.Background(), runID) })
		home := sandbox.VolumeName(runID, "home")
		ws := sandbox.VolumeName(runID, "workspace")
		for _, v := range []string{home, ws} {
			if err := b.CreateVolume(ctx, sandbox.Volume{Name: v, RunID: runID}); err != nil {
				t.Fatalf("creating volume %s: %v", v, err)
			}
		}
		spec := sandbox.Spec{
			RunID: runID, Role: sandbox.RoleAgent, Image: image, WorkDir: Workspace,
			Mounts: append([]sandbox.Mount{{Volume: home, Target: sandbox.Home}, {Volume: ws, Target: Workspace}}, inst.Mounts...),
			Env:    inst.Env,
		}
		if o.PlatformOnly {
			pol, err := netpol.New(platformHosts, nil, nil)
			if err != nil {
				t.Fatalf("platform-only policy: %v", err)
			}
			spec.Egress = &sandbox.Egress{Policy: pol, Tag: "conformance"}
		}
		sb, err := b.Start(ctx, spec)
		if err != nil {
			t.Fatalf("starting the sandbox: %v", err)
		}
		t.Cleanup(func() { _ = sb.Remove(context.Background()) })
		return sb
	}
}

// Workspace is the working directory BackendSandbox mounts.
const Workspace = "/workspace"
