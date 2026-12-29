# Installing fctl

fctl is a single binary. It runs agents in Docker on the same machine, so it
needs a Docker daemon, plus a Claude Code or Copilot token and a GitHub token
for runs.

## Requirements

- **A supported host** with Docker: Docker Engine 25 or later on Linux, or
  Docker Desktop, OrbStack or Colima on an Apple Silicon Mac (see
  [Supported hosts](#supported-hosts)).
- **Disk space** for runner images and run volumes: at least 10 GiB free for
  Docker. `fctl doctor` warns below 10 GiB and fails below 2 GiB.
- **A seat for the agent**, either:
  - a Claude seat that can run `claude setup-token`, such as a Claude
    Enterprise or Team seat. It needs Claude Code installed on your machine
    once, to create the token ([auth.md](auth.md#the-claude-code-token)); or
  - a GitHub Copilot seat that allows Copilot CLI
    ([auth.md](auth.md#the-copilot-token)). Nothing else to install.
- **A fine-grained GitHub token** limited to the factory's repositories, with
  Contents and Pull requests set to read and write (read-only is enough for
  report and local runs). See [auth.md](auth.md#the-github-token).
- **git**, to keep your factory in a repository.

## Download a release

Each release has an archive per platform (`fctl_<version>_<os>_<arch>.tar.gz`
for linux or darwin, amd64 or arm64), `checksums.txt`, and build provenance
attestations. With the GitHub CLI, which works whether the repository is
public or private to your organization:

```sh
os=$(uname -s | tr A-Z a-z)                                  # linux or darwin
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')   # amd64 or arm64
gh release download --repo ringmaster217/fctl --pattern "fctl_*_${os}_${arch}.tar.gz" --pattern checksums.txt
sha256sum --check --ignore-missing checksums.txt    # on macOS: shasum -a 256 --check --ignore-missing checksums.txt
gh attestation verify fctl_*_${os}_${arch}.tar.gz --repo ringmaster217/fctl   # optional: who built it, from which commit
tar -xzf fctl_*_${os}_${arch}.tar.gz fctl
sudo install -m 0755 fctl /usr/local/bin/fctl
fctl version
```

`gh release download` takes the latest release; add a tag, such as
`gh release download v1.0.0`, for a specific one. Any directory on your
`PATH` works in place of `/usr/local/bin`.

### macOS: the quarantine flag

fctl's macOS binaries are not notarized. A file downloaded with a browser
carries macOS's quarantine flag, and Gatekeeper refuses to run it ("cannot be
opened because the developer cannot be verified"). After checking the
checksum, clear the flag:

```sh
xattr -d com.apple.quarantine /usr/local/bin/fctl
```

Files downloaded with `gh` or `curl` are not quarantined.

## Build with Go

With Go (the version in `go.mod`, currently 1.27):

```sh
go install github.com/ringmaster217/fctl/cmd/fctl@latest    # or @v1.0.0
```

The binary lands in `$(go env GOPATH)/bin`. `fctl version` shows the module
version and the commit it was built from.

## Check the installation

```sh
fctl version     # the version, and the harness versions and images it pins
fctl doctor      # Docker, disk, images and git identity
```

Then follow [getting-started.md](getting-started.md).

## Upgrading

Download the new release the same way, or run `go install` with the new
version, and replace the binary. The state directory (`~/.fctl`) carries
over: fctl migrates its database on first start, and runs from older versions
stay readable. A new version may pin a newer Claude Code or
Copilot CLI. The first run
installs it into a new tools volume, and `fctl runs prune` does not touch
the old one (see below).

A run that was paused or interrupted under the old version can be resumed
with the new one as long as its factory has not changed
([run.md](run.md#resuming-and-cancelling-a-run)).

## Uninstalling

1. Remove what runs left in Docker, then the shared volumes and images fctl
   pulled:

   ```sh
   fctl runs prune --older-than 0 --yes      # stopped runs' volumes and records
   docker volume rm $(docker volume ls -q --filter name=fctl-tools-)
   docker image rm $(docker image ls -q alpine/git)   # the helper image
   docker image rm $(docker image ls -q '*/fctl-egress') $(docker image ls -q fctl-egress)   # the egress proxy, if pulled or built
   ```

   Runner images are yours to remove with `docker image rm`.
   `docker volume ls --filter label=fctl.run` shows anything left over (a
   live run's volumes, or another state directory's).
2. Remove the state directory, which holds runs, secrets and tokens:
   `rm -rf ~/.fctl` (or your `FCTL_STATE_DIR`).
3. Remove the binary: `rm /usr/local/bin/fctl`.
4. Revoke the tokens you no longer need: the GitHub and Copilot tokens in
   GitHub's settings, and the Claude Code token by signing out of all devices
   in Claude's account settings ([auth.md](auth.md)).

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
