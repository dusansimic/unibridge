#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Check that the tables in THIRD_PARTY_NOTICES.md have the packages and versions that the project uses.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
notices=THIRD_PARTY_NOTICES.md
export LC_ALL=C

go_modules="$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./... | sort -u)"
# This reads only the lock file, so it does not need web/node_modules.
web_packages="$(pnpm --dir web list --prod --depth 0 --json --lockfile-only | node -e '
  const [project] = JSON.parse(require("node:fs").readFileSync(0, "utf8"));
  for (const [name, dep] of Object.entries(project.dependencies)) console.log(name, dep.version);
' | sort -u)"

# Prints "name version" for each table row below the heading that starts with $1.
rows() {
  awk -v heading="## $1" '
    /^## / { found = index($0, heading) == 1 }
    found && /^\| `/ { gsub(/`/, "", $2); print $2, $4 }
  ' "$notices" | sort -u
}

status=0
check() {
  if ! diff -u --label "$notices ($1)" --label "in use" <(rows "$1") <(echo "$2"); then
    status=1
  fi
}
check "Go modules" "$go_modules"
check "Web UI production dependencies" "$web_packages"

if [ "$status" -ne 0 ]; then
  echo "$notices is out of date. Change the rows above to the packages and versions in use." >&2
fi
exit "$status"
