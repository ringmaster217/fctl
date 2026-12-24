#!/bin/sh
# Prints the CHANGELOG.md section for a release tag, for GoReleaser's
# --release-notes. Fails when the tag has no section, so a release never goes
# out without notes.
set -eu
tag=${1:?usage: release-notes.sh <tag>}
file=${2:-CHANGELOG.md}
awk -v tag="$tag" '
	/^## / { if (found) exit; if ($0 ~ "^## \\[" tag "\\]") { found = 1; next } }
	found { print }
	END { if (!found) { print "no section for " tag " in CHANGELOG.md" > "/dev/stderr"; exit 1 } }
' "$file"
