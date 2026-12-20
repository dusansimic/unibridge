#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# End-to-end test against a real dev controller: bring it up, set it up, run unibridge with one sim unit,
# adopt the unit through the controller API and wait until the controller lists it as adopted and informing.
# Variables:
#   NETWORK=11.1.61|10.6   controller flavour (default 11.1.61)
#   E2E_KEEP=1             leave the controller running (and keep its data) afterwards
#   E2E_REUSE=1            do not start the controller; use the one that already runs
#   E2E_LOGS=DIR           where to write logs (default .data/e2e-logs/<network>)
# Inform address: unibridge runs on the host and the controller publishes its inform port on the host, so
# http://127.0.0.1:$UB_CTRL_PORT/inform works. Host LAN IPs also work; container-only names do not.
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
root="$here/.."
work="$(mktemp -d)"
logs="${E2E_LOGS:-$UB_DATA_DIR/e2e-logs/$NETWORK}"
mkdir -p "$logs"
ub_pid=""
step() { printf '\n== %s\n' "$*"; }

collect() {
  step "collect logs into $logs"
  ctl_compose logs --no-color > "$logs/controller.log" 2>&1 || true
  cp "$work/unibridge.log" "$logs/unibridge.log" 2> /dev/null || true
  if ctl_login 2> /dev/null; then
    ctl_api GET "/api/s/$CTL_SITE/stat/device" > "$logs/devices.json" 2> /dev/null || true
  fi
}
cleanup() {
  local rc=$?
  [ -n "$ub_pid" ] && kill "$ub_pid" 2> /dev/null && wait "$ub_pid" 2> /dev/null
  collect
  if [ "${E2E_KEEP:-0}" != 1 ] && [ "${E2E_REUSE:-0}" != 1 ]; then
    step "teardown"
    "$here/controller-down.sh" --purge > /dev/null 2>&1 || true
  fi
  rm -rf "$work" "$CTL_TMP"
  [ "$rc" -eq 0 ] && echo "e2e: PASS ($NETWORK)" || echo "e2e: FAIL ($NETWORK), logs in $logs"
  exit "$rc"
}
trap cleanup EXIT

step "build unibridge"
(cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$work/unibridge" ./cmd/unibridge)

if [ "${E2E_REUSE:-0}" != 1 ]; then
  step "controller up ($NETWORK)"
  "$here/controller-up.sh"
fi
step "controller status"
"$here/controller-status.sh"
step "controller setup"
"$here/controller-setup.sh"

step "start unibridge with one sim unit"
cat > "$work/unibridge.yaml" <<YAML
controller:
  inform_url: $CTL_INFORM_URL
admin:
  listen: ${UB_ADMIN_ADDR}
database:
  path: $work/unibridge.db
targets:
  - name: e2e-sw
    driver: sim
    options: { ports: "8" }
    poll: 5s
    units:
      - index: 1
        model: US8
        mac: auto
        serial: auto
        ports: { uplink: 1, protected: [1] }
YAML
"$work/unibridge" run --config "$work/unibridge.yaml" > "$work/unibridge.log" 2>&1 &
ub_pid=$!

step "wait for the pending device and adopt it"
pending_seen() { ctl_login && [ "$(ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq '.data | length' 2> /dev/null)" -ge 1 ]; }
ctl_wait 120 "unibridge unit to show up in the controller" pending_seen
# State 5 (provisioning) is expected until the held first push is approved, see the TODO below.
ADOPT_OK_STATES="1 5" "$here/controller-adopt.sh" --wait 120

step "controller reports the device"
ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq -r '.data[] | "\(.mac) model=\(.model) adopted=\(.adopted) state=\(.state)"'
ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq -e '.data | map(select(.adopted == true)) | length >= 1' > /dev/null
kill -0 "$ub_pid" # unibridge must still run
grep -q 'kind=adopted' "$work/unibridge.log"

# TODO(e2e): when the admin API client exists: create an admin (unibridge user create), log in, approve the
# held first-push plan, wait for state 1, change a VLAN in the controller, expect a held plan, approve it,
# check the sim device config, then "forget" the device in the controller and expect re-adoption.
