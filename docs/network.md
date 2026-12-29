# Network policies

A factory can limit what its sandboxes reach on the network with
`networkPolicy`, on the factory's top level or on a worker. Without one, every
container has full egress, as in earlier versions of fctl. Under one, a
container can reach only the hosts the policy allows, through fctl's egress
proxy.

```yaml
# factory.yaml: every worker gets this unless it sets its own
networkPolicy:
  allowedHosts: [registry.npmjs.org]
```

```yaml
# workers/reviewer/worker.md: this worker reaches only the model API
---
networkPolicy: {}
---
```

## What a policy allows

A policy is an allowlist:

> allowed = the harness's **platform hosts** ∪ `allowedHosts`, minus `deniedHosts`

| Policy | What the container reaches |
| --- | --- |
| omitted, or `null` with nothing above it | everything (full egress, no proxy) |
| `{}` | the platform hosts only |
| `allowedHosts: [a, b]` | the platform hosts, `a` and `b` |
| `allowedHosts: [a, b]`, `deniedHosts: [b]` | the platform hosts and `a` |
| `deniedHosts: [x]` with no `allowedHosts` | the platform hosts only (warning `network.denied-without-allowed`) |

A bare `deniedHosts` list does not mean "everything except these": reading it
that way would turn a deny-all policy into allow-all by adding one key. The
spec does not say how the two lists combine; this reading fails closed (see
[resolution.md](resolution.md#fctls-reading-of-the-spec)).

Policies cascade like `model` and `runner`: a worker without `networkPolicy`
(or with `networkPolicy: null`) inherits the factory's, and a worker that sets
one replaces the factory's entirely. `{}` on a worker under a factory
allowlist means platform hosts only. `fctl validate --explain` prints each
worker's effective egress and where every host came from:

```text
  networkPolicy  allow registry.npmjs.org     workers/builder/worker.md:3:1 (worker)
  egress         only these hosts             workers/builder/worker.md:3:1 (worker)
                   api.anthropic.com          (platform host of claude-code)
                   registry.npmjs.org         workers/builder/worker.md:3:1 (worker)
```

## Platform hosts

Every policy allows the hosts the worker's harness needs to reach its model.
Each harness adapter declares its own list.

| Harness | Platform hosts |
| --- | --- |
| `claude-code` | `api.anthropic.com` |
| `copilot` | `api.github.com`, `api.githubcopilot.com`, `api.individual.githubcopilot.com`, `api.business.githubcopilot.com`, `api.enterprise.githubcopilot.com` |

Copilot CLI signs in through `api.github.com` and calls the model on the host
of the account's plan. `api.github.com` accepts uploads from anyone holding a
token, so a Copilot worker's policy is weaker than a Claude Code worker's
([security.md](security.md#known-limits)).

Denying a platform host is an error (`network.platform-host-denied`), because
the agent could not run at all. [sandbox.md](sandbox.md#platform-hosts)
records how the list was found.

## Host matching

Entries are literal hostnames or IP addresses, as the spec says:

- matching is exact and case-insensitive, and a trailing dot is ignored:
  `Registry.NPMJS.org.` matches `registry.npmjs.org`;
- any port matches: `registry.npmjs.org` allows ports 443 and 80 alike;
- a hostname does not match its subdomains: `npmjs.org` does not allow
  `registry.npmjs.org`;
- an IP address (IPv4, or IPv6 with or without brackets) matches only
  requests made to that address, not names that resolve to it.

Wildcards (`*.npmjs.org`), schemes (`https://pypi.org`), paths and ports
(`proxy.golang.org:443`) are errors (`network.host-invalid`).

## What a policy covers

| Container | Policy |
| --- | --- |
| a worker's agent sessions | the worker's effective policy |
| the worker's `setupCommands` | the worker's effective policy |
| script stages and script gates | the policy of the stage's worker (for a gate on a scope stage, the scope's worker) |
| `fctl runner shell --worker <name>` | that worker's effective policy |
| sandboxed judges (scorers with a runner) | the factory's top-level policy, since scorers declare none |
| the utility container behind the router and classification judges | platform hosts only, whenever the factory has any policy |
| fctl's clone, commit, push and tools-install containers | full egress (they hold no factory code) |

So a `setupCommands` that runs `npm ci` needs `registry.npmjs.org` in the
worker's `allowedHosts`, and a script gate that calls an API needs that API's
host.

## How it is enforced

A container under a policy joins only a per-run internal Docker network,
`fctl-<run>-egress-<policy hash>`, which has no route out. fctl's egress proxy
joins that network and the default bridge and is the only way out. The
container's proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`, `ALL_PROXY`, their
lowercase forms and `NODE_USE_ENV_PROXY=1`) point at it, with `NO_PROXY`
empty. One proxy serves each distinct policy in a run.

The proxy:

- serves HTTP `CONNECT` (HTTPS and anything else tunnelled) and plain HTTP
  requests with an absolute URL, and never terminates TLS: it checks the host
  named in the request, not the certificate;
- resolves names itself and connects only to the address it checked, so a DNS
  answer cannot change between the check and the connection;
- always refuses loopback, link-local (including cloud metadata at
  `169.254.169.254`), multicast and unspecified addresses, even for listed
  hosts. Other private ranges (10/8, 172.16/12, 192.168/16, 100.64/10, fc00::/7)
  are allowed when the host is listed, so an internal package mirror works;
- writes one JSON line per decision, which fctl turns into `egress.denied`
  events and the Egress section of `fctl runs show`.

A tool that ignores the proxy variables cannot reach anything, because the
internal network has no route out: policies fail closed. If the proxy cannot
start or dies, the stage fails with `sandbox-failed`; fctl never falls back
to full egress.

The proxy image is `ghcr.io/ringmaster217/fctl-egress`, built from this
repository and pinned by digest in fctl (`fctl version` prints it). To use a
mirror, set `FCTL_EGRESS_IMAGE` to another reference pinned by digest
(`registry.example.com/fctl-egress@sha256:...`).

## MCP servers

A worker's `url` MCP server is reached from inside the sandbox, so its host
must be allowed. `fctl validate` warns (`network.mcp-host-not-allowed`) when
the worker's effective policy does not allow it. A `command` server runs
inside the sandbox and is held to the same policy as the agent; whatever it
calls must be listed too.

## Common host sets

Hosts these toolchains contact with their default settings. They need more
when you configure mirrors, private registries or other sources.

| Toolchain | Hosts |
| --- | --- |
| npm, `npm ci` | `registry.npmjs.org` |
| Yarn (classic) | `registry.yarnpkg.com` |
| pip | `pypi.org`, `files.pythonhosted.org` |
| Go modules | `proxy.golang.org`, `sum.golang.org` (and `storage.googleapis.com` for some toolchain downloads) |
| Cargo | `index.crates.io`, `static.crates.io` |
| RubyGems | `rubygems.org`, `index.rubygems.org` |
| Maven Central | `repo.maven.apache.org`, `repo1.maven.org` |
| GitHub release downloads | `github.com`, `objects.githubusercontent.com`, `release-assets.githubusercontent.com` |
| Raw GitHub files | `raw.githubusercontent.com` |

System package managers (`apt-get`, `apk`) are not listed: sandboxes do not
run as root, so they fail with or without a policy. Build system packages into
the runner's image ([sandbox.md](sandbox.md#system-packages)).

Proxy support in common tools, checked in fctl's e2e runner image
([sandbox.md](sandbox.md#egress-under-a-network-policy)): curl, git over
HTTPS, npm, pip, Go, Python's `urllib`, GNU wget, Claude Code and Copilot CLI use the
proxy; Node's built-in `fetch` uses it because fctl sets
`NODE_USE_ENV_PROXY=1`. BusyBox `wget` does not support HTTPS proxies and
cannot connect under a policy.

## Debugging denials

When a stage fails under a policy, its error names the hosts the proxy
denied, and the run's hint says how to allow them
([troubleshooting.md](troubleshooting.md#egress-denied)):

```text
fctl: run 0bcdefg failed (setup-failed): setup command 1 (npm ci) exited 1; last output: …; the egress proxy denied registry.npmjs.org
fctl: hint: If the stage needs registry.npmjs.org, add it to networkPolicy.allowedHosts, on the worker or the factory. docs/network.md lists the hosts common toolchains need. See docs/troubleshooting.md#egress-denied.
```

A setup failure under a policy with no denial logged gets a different hint:
the tool may ignore `HTTPS_PROXY` (below).

- `fctl runs show <id>` lists, for each stage attempt, the policy, the counts
  of allowed and denied requests, and each denied host with its count.
- `fctl runs logs <id> --egress` prints every decision the proxy logged.
- If a stage fails with no denial logged, the tool probably ignored the proxy
  variables and tried to connect directly, which the internal network blocks.
  Check the tool's proxy settings (some need `npm config set proxy` or a
  config file), or run `fctl runner shell <runner> --worker <name>` to try the
  command by hand under the same policy.
