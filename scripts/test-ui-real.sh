#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Run the Playwright suite against the built binary (dist/unibridge) instead of the mock API.
# Starts the fake controller and unibridge with config/dev.yaml (sim targets only) on an empty database,
# waits until the three first pushes are held, and runs the tests. Extra arguments go to Playwright.
# On failure the server logs are copied into web/test-results/.
set -euo pipefail
: "${UB_CTRL_PORT:?run through mise}"
cd "$(dirname "${BASH_SOURCE[0]}")/.."
bin=dist/unibridge
work="$(mktemp -d)"
export UB_DATA_DIR="$work" # config/dev.yaml puts the database here
pids=()
cleanup() {
  local rc=$?
  [ "${#pids[@]}" -eq 0 ] || kill "${pids[@]}" 2> /dev/null || true
  wait 2> /dev/null || true
  if [ "$rc" -ne 0 ]; then
    mkdir -p web/test-results
    cp "$work"/*.log web/test-results/ 2> /dev/null || true
    tail -n 20 "$work"/*.log 2> /dev/null || true
  fi
  rm -rf "$work"
  exit "$rc"
}
trap cleanup EXIT

user=ui-admin
pass=ui-admin-pass-1234 # dev only
printf '%s\n' "$pass" | "$bin" user create --config config/dev.yaml --username "$user" --admin

"$bin" dev fake-controller --listen "127.0.0.1:$UB_CTRL_PORT" --scenario demo > "$work/fake-controller.log" 2>&1 &
pids+=($!)
"$bin" run --config config/dev.yaml --log-format text --log-level info > "$work/unibridge.log" 2>&1 &
pids+=($!)

echo "waiting for the held first-push plans of the three sim units"
deadline=$((SECONDS + 90))
until [ "$(grep -c 'kind=plan.held' "$work/unibridge.log")" -ge 3 ]; do
  for pid in "${pids[@]}"; do
    kill -0 "$pid" 2> /dev/null || { echo "a server stopped early (is the port in use?)" >&2; exit 1; }
  done
  [ "$SECONDS" -lt "$deadline" ] || { echo "no held plans after 90 s" >&2; exit 1; }
  sleep 0.5
done

UB_UI_BASE_URL="http://$UB_ADMIN_ADDR" UB_UI_REAL=1 UB_UI_SIM=1 UB_UI_USER="$user" UB_UI_PASS="$pass" \
  pnpm --dir web test:ui "$@"
