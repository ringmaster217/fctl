# fctl-egress image

The egress proxy that holds sandboxes to a factory's `networkPolicy`
([docs/network.md](../../docs/network.md)). It holds one static binary,
`/fctl-egress`, runs as uid:gid 65532:65532 and has nothing else in it (`FROM
scratch`).

- `make egress-image` builds it for the local platform as `fctl-egress:dev`
  and prints its image ID. `FCTL_EGRESS_IMAGE=<that ID>` makes fctl use it,
  which is how the Docker tests run it.
- `.github/workflows/egress-image.yml` builds it for linux/amd64 and
  linux/arm64 and pushes it to `ghcr.io/ringmaster217/fctl-egress` on tags
  named `egress/v*`, with a build-provenance attestation.
- After a push, pin the new digest in `pkg/sandbox/egress` (`DefaultImage`)
  in a normal pull request, before the fctl release that uses it.

fctl copies `/etc/fctl-egress/config.json` into the container before it
starts it:

```json
{"policy": {"platform": ["api.anthropic.com"], "allowedHosts": ["registry.npmjs.org"], "deniedHosts": []}}
```

The proxy listens on port 3128 and serves its health endpoint on
`127.0.0.1:3129`, which only `fctl-egress health`, run inside the container,
can reach.
