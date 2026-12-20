#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Print release notes for TAG from the conventional commits since the previous tag.
# Usage: scripts/release-notes.sh TAG [PREVIOUS_TAG]
set -euo pipefail
tag="${1:?usage: release-notes.sh TAG [PREVIOUS_TAG]}"
prev="${2:-$(git describe --tags --abbrev=0 --match 'v*' "$tag^" 2> /dev/null || true)}"
range="${prev:+$prev..}$tag"

section() { # section TITLE REGEX
  local out
  out="$(git log --no-merges --format='%s (%h)' -E --grep="$2" "$range" | sed -E 's/^[a-z]+(\([^)]*\))?!?: /- /; t; s/^/- /')"
  [ -n "$out" ] && printf '### %s\n\n%s\n\n' "$1" "$out"
  return 0
}

printf '## unibridge %s\n\n' "$tag"
section "Breaking changes" '^[a-z]+(\([^)]*\))?!: '
section "Features" '^feat(\([^)]*\))?: '
section "Fixes" '^fix(\([^)]*\))?: '
section "Performance" '^perf(\([^)]*\))?: '
section "Documentation" '^docs(\([^)]*\))?: '
section "Build, CI and other" '^(build|ci|chore|refactor|test|style|revert)(\([^)]*\))?: '
[ -n "$prev" ] && printf '**Full changelog**: https://github.com/dusansimic/unibridge/compare/%s...%s\n' "$prev" "$tag"
