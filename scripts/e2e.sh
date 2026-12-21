#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# End-to-end test against a real dev controller: bring it up, set it up, run unibridge with one sim unit,
# adopt the unit through the controller API and wait until the controller lists it as adopted and informing.
# Variables:
#   NETWORK=11.1.61|10.6|vm   controller flavour (default 11.1.61); vm needs UB_CTRL_HOST and E2E_REUSE=1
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
  if [ "$NETWORK" = vm ]; then
    ctl_vm_logs "$logs/vm"
  else
    ctl_compose logs --no-color > "$logs/controller.log" 2>&1 || true
  fi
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
step "controller versions (information only)"
ctl_login 2> /dev/null && ctl_api GET "/api/s/$CTL_SITE/stat/sysinfo" 2> /dev/null | jq -r '.data[0] | "UniFi Network \(.version // "?") build \(.build // "?")"' || true

step "create an admin user and start unibridge with one sim unit"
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
E2E_ADMIN_USER=e2e-admin
E2E_ADMIN_PASS=e2e-admin-pass-1234 # dev only
printf '%s\n' "$E2E_ADMIN_PASS" | "$work/unibridge" user create --config "$work/unibridge.yaml" --username "$E2E_ADMIN_USER" --admin
"$work/unibridge" run --config "$work/unibridge.yaml" > "$work/unibridge.log" 2>&1 &
ub_pid=$!

step "wait for the pending device and adopt it"
pending_seen() { ctl_login && [ "$(ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq '.data | length' 2> /dev/null)" -ge 1 ]; }
ctl_wait 120 "unibridge unit to show up in the controller" pending_seen
# State 5 (provisioning) is expected until the held first push is approved: wait for adoption only.
ADOPT_OK_STATES="1 5" "$here/controller-adopt.sh" --wait 120
kill -0 "$ub_pid" # unibridge must still run
grep -q 'kind=adopted' "$work/unibridge.log"

step "log in to the unibridge admin API"
ub_base="http://${UB_ADMIN_ADDR}"
ub_jar="$work/ub-cookies"
ub_rpc() { # ub_rpc Service/Method JSON
  curl -fsS -b "$ub_jar" -c "$ub_jar" -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' \
    -d "$2" "$ub_base/unibridge.admin.v1.$1"
}
ub_rpc AuthService/Login "$(jq -nc --arg u "$E2E_ADMIN_USER" --arg p "$E2E_ADMIN_PASS" '{username:$u,password:$p}')" | jq -c '.user | {username, isAdmin}'

step "find the held first-push plan"
unit_id="e2e-sw/1"
held_plan() {
  ub_rpc PlanService/ListPlans "$(jq -nc --arg u "$unit_id" '{status:"PLAN_STATUS_HELD",unitId:$u}')" 2> /dev/null \
    | jq -e '.plans[0]' 2> /dev/null
}
held_plan_up() { held_plan > /dev/null; }
ctl_wait 120 "a held plan for $unit_id" held_plan_up
plan="$(held_plan)"
plan_id="$(jq -r '.id' <<< "$plan")"
echo "held plan $plan_id: reasons=$(jq -c '.gateReasons' <<< "$plan") changes=$(jq '.changes | length' <<< "$plan") commitErrors=$(jq -c '.commitErrors // []' <<< "$plan")"
jq -r '.changes[] | "  \(.kind) port=\(.port // "-") vlan=\(.vlan // "-") \(.oldValue // "") -> \(.newValue // "")"' <<< "$plan" | tee "$logs/held-plan.txt" | head -40
jq -e '.gateReasons | index("first-push")' <<< "$plan" > /dev/null

step "approve the plan"
ub_rpc PlanService/ApprovePlan "$(jq -nc --argjson id "$plan_id" '{id:$id}')" | jq -c '.plan | {id, status, decidedBy}'
ub_rpc PlanService/GetPlan "$(jq -nc --argjson id "$plan_id" '{id:$id}')" | jq -e '.plan.status == "PLAN_STATUS_APPLIED" or .plan.status == "PLAN_STATUS_FAILED"' > /dev/null

step "wait until the controller reports the device as connected (state 1)"
dev_state() { ctl_login && ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq -r '[.data[] | select(.adopted == true) | .state] | first // empty'; }
connected() { [ "$(dev_state)" = 1 ]; }
ctl_wait 180 "the controller to report state 1" connected

step "controller reports the device"
ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq -r '.data[] | "\(.mac) model=\(.model) adopted=\(.adopted) state=\(.state)"'
ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq -e '.data | map(select(.adopted == true and .state == 1)) | length >= 1' > /dev/null
kill -0 "$ub_pid" # unibridge must still run

# Not covered yet: change a VLAN in the controller and approve the resulting plan, "forget" the device in the
# controller and expect re-adoption. The core engine tests cover both against a fake controller.
