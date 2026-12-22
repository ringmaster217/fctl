#!/bin/sh
# Creates the private target repository for make e2e from testdata/e2e/target,
# with GitHub's gh CLI. Usage: testdata/e2e/create-target.sh owner/name
set -eu
repo=${1:?usage: $0 owner/name}
src=$(cd "$(dirname "$0")/target" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cp -R "$src/." "$tmp"
cd "$tmp"
git init -q -b main
git add .
git -c commit.gpgsign=false commit -q -m "Add statistics helpers, with a failing test"
gh repo create "$repo" --private --source . --push
echo "Created $repo. Its CI fails on main until a run fixes it in a pull request; leave main as it is."
