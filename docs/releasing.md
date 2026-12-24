# Releasing fctl

Releases are built by GoReleaser from a `v*` tag (`.goreleaser.yaml`,
`.github/workflows/release.yml`). Each release has:

- an archive per target: linux and darwin, each on amd64 and arm64. Every
  archive holds the `fctl` binary, `LICENSE`, `README.md` and `CHANGELOG.md`.
- `checksums.txt`, the SHA-256 of each archive.
- GitHub build-provenance attestations for the archives and the checksums.

The binaries are static (`CGO_ENABLED=0`) and built with `-trimpath`. File
times come from the commit, so a rebuild of the same commit gives the same
archives. `-ldflags` set `main.version` (the tag), `main.commit` and
`main.date` (the commit time), which `fctl version` prints.

Release candidates are `vX.Y.Z-rc.N`; GoReleaser marks them as prereleases.

## Cutting a release

1. If the egress proxy changed since the last release, release its image
   first: push an `egress/vX.Y.Z` tag (`.github/workflows/egress-image.yml`),
   then pin the digest it prints in `pkg/sandbox/egress` (`DefaultImage`) in
   a normal pull request.
2. Add a `## [vX.Y.Z]` section to `CHANGELOG.md`. It becomes the release
   notes, and the workflow fails without it.
3. Build locally to check the archives: `make release-snapshot` (needs the
   GoReleaser version in the Makefile) writes them to `dist/` without
   publishing anything.
4. Tag the merged commit on `main` and push the tag:

   ```sh
   git tag -a v1.0.0-rc.1 -m "fctl v1.0.0-rc.1"
   git push origin v1.0.0-rc.1
   ```

5. The workflow runs the tests and lint, builds and attests the archives,
   checks that the linux/amd64 binary's `fctl --version` names the tag, and
   opens a **draft** release.
6. Check the draft. Download an archive, then verify its checksum and
   provenance and unpack it:

   ```sh
   gh release download v1.0.0-rc.1 --repo ringmaster217/fctl --pattern 'fctl_*_linux_amd64.tar.gz' --pattern checksums.txt
   sha256sum --check --ignore-missing checksums.txt
   gh attestation verify fctl_*_linux_amd64.tar.gz --repo ringmaster217/fctl
   tar -xzf fctl_*_linux_amd64.tar.gz fctl && ./fctl version
   ```

7. Publish the draft.

`internal/release` tests that the tool versions pinned in the Makefile and
the workflows agree. It also checks that the `-ldflags` variables exist and
that `scripts/release-notes.sh` extracts every `CHANGELOG.md` section.
