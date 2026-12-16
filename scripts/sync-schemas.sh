#!/usr/bin/env bash
# Vendor the Open Factory Spec JSON schemas at a given upstream commit into
# pkg/spec/schemas/<schemaVersion>/ and record provenance in UPSTREAM.
#
# Usage: scripts/sync-schemas.sh <commit-sha>
set -euo pipefail

REPO_URL="https://github.com/warpdotdev/open-factory-spec"
EXPECTED="automation benchmark-suite benchmark-task common factory runner scorer webhook worker"

if [[ $# -ne 1 || ! $1 =~ ^[0-9a-f]{40}$ ]]; then
  echo "usage: $0 <40-hex-commit-sha>" >&2
  exit 2
fi
commit=$1

for tool in git jq sha256sum; do
  command -v "$tool" >/dev/null || { echo "missing required tool: $tool" >&2; exit 2; }
done

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

git -C "$tmp" init -q src
git -C "$tmp/src" fetch -q --depth 1 "$REPO_URL" "$commit"
git -C "$tmp/src" checkout -q FETCH_HEAD
src="$tmp/src/schemas"

version=$(jq -r '.properties.schemaVersion.const' "$src/factory.schema.json")
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "could not read schemaVersion from factory.schema.json (got '$version')" >&2
  exit 1
fi

# Warn when the upstream file set differs from the kinds the Go package knows.
actual=$(cd "$src" && ls ./*.schema.json | sed 's|^\./||; s|\.schema\.json$||' | sort | tr '\n' ' ')
want=$(echo $EXPECTED | tr ' ' '\n' | sort | tr '\n' ' ')
if [[ $actual != "$want" ]]; then
  echo "warning: upstream schema set differs from the expected nine; update Kind in pkg/spec/schemas/schemas.go" >&2
  echo "  expected: $want" >&2
  echo "  upstream: $actual" >&2
fi

dest="$root/pkg/spec/schemas/$version"
mkdir -p "$dest"
rm -f "$dest"/*.schema.json
cp "$src"/*.schema.json "$dest"/
cp "$tmp/src/LICENSE" "$dest/LICENSE"

# Build the new UPSTREAM body (without the date) and compare with the old one,
# so re-running with unchanged inputs leaves the file untouched.
body=$(
  echo "repo: $REPO_URL"
  echo "commit: $commit"
  echo "path: schemas/"
  (cd "$dest" && sha256sum ./*.schema.json LICENSE | sed 's|  \./|  |')
)
old_body=""
old_date=""
if [[ -f $dest/UPSTREAM ]]; then
  old_body=$(grep -v '^synced:' "$dest/UPSTREAM" || true)
  old_date=$(sed -n 's/^synced: //p' "$dest/UPSTREAM")
fi
# Compare ignoring the position of the synced line.
new_cmp=$(echo "$body" | sort)
old_cmp=$(echo "$old_body" | sort)
if [[ -n $old_date && $new_cmp == "$old_cmp" ]]; then
  synced=$old_date
else
  synced=$(date -u +%Y-%m-%d)
fi
{
  echo "repo: $REPO_URL"
  echo "commit: $commit"
  echo "path: schemas/"
  echo "synced: $synced"
  (cd "$dest" && sha256sum ./*.schema.json LICENSE | sed 's|  \./|  |')
} >"$dest/UPSTREAM"

echo "vendored schemaVersion $version from $commit into ${dest#"$root"/}"
git -C "$root" diff --stat -- "$dest" || true
