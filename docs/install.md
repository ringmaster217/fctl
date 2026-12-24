# Installing fctl

## Supported hosts

fctl runs Linux containers on a Docker daemon on the same machine.

| Host | Runtime | Status | Last checked |
|------|---------|--------|--------------|
| Linux x86_64 | Docker Engine 25 or later | Supported | 2026-12-24: Docker 29.10.2 on CachyOS. `make test-docker`, the conformance suite with the fake harness, egress and `fctl doctor` |
| Linux arm64 | Docker Engine 25 or later | Supported | Not checked on hardware. The arm64 Claude Code build and checksum are pinned, and the release builds linux/arm64 |
| macOS, Apple Silicon | Docker Desktop | Supported | Not checked yet. CI builds and runs `make test` on `macos-latest`, without Docker |
| macOS, Apple Silicon | OrbStack | Supported | Not checked yet |
| macOS, Apple Silicon | Colima | Supported | Not checked yet |
| macOS, Intel | any of the above | Best effort | Not checked |
| Windows | WSL2 with Docker Engine or Docker Desktop | Documented, not tested | Not checked |
| any | Podman, rootless Docker | Not supported in v1 | `fctl doctor` warns when it detects them |

"Not checked yet" means the macOS checks in plan_m4.md (T86) have not been
run on a Mac: `make test-docker` and the M1 and M2 e2e passes against each
runtime, the arm64 tools volume, ownership in named volumes, internal networks
and the egress proxy, terminal resize in `fctl runner shell`, the live view,
and daemon discovery. Report what you find with `fctl doctor` and
`fctl version` output.

### What fctl relies on

These points decide whether a runtime works. Each one is designed so that a
VM-based runtime (Docker Desktop, OrbStack, Colima) behaves like Linux:

- **Finding the daemon.** fctl picks the daemon the way the `docker` CLI
  does: `DOCKER_HOST`, else `DOCKER_CONTEXT`, else the current
  `docker context`, else `/var/run/docker.sock`. Colima and OrbStack create
  a context and make it current. Docker Desktop also creates one, and it
  only links `/var/run/docker.sock` when "Allow the default Docker socket to
  be used" is on. `fctl doctor` prints the endpoint and where it came from.
  Contexts that connect over SSH are not supported.
- **No bind mounts.** Workspaces, homes and tools live in named volumes, and
  files go in with copies. So macOS file sharing settings do not matter, and
  ownership inside the volumes is the sandbox user's.
- **Architecture.** Containers run on the daemon's architecture
  (`linux/arm64` on Apple Silicon) unless a runner sets `platform.arch`.
  Claude Code is installed for the same architecture as the daemon, even
  when fctl itself is an amd64 binary under Rosetta. A runner image without
  an arm64 build fails with `platform-mismatch`.
- **Networks.** Under a network policy, the sandbox and the egress proxy
  share an internal Docker network, and only the proxy has a second network
  with a route out.
