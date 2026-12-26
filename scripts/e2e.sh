#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# End-to-end test against a real dev controller. It starts the controller and unibridge with one sim unit, then
# runs the scenarios at the end of this file: adopt, first push, VLAN changes, protected port,
# config edit, forget, missed forget.
# Variables:
#   NETWORK=11.1.61|10.6|vm   controller flavour (default 11.1.61); vm needs UB_CTRL_HOST and E2E_REUSE=1
#   E2E_KEEP=1             leave the controller running (and keep its data) afterwards
#   E2E_REUSE=1            do not start the controller; use the one that already runs (it must not have the unit or VLAN 10 and 20)
#   E2E_LOGS=DIR           where to write logs (default .data/e2e-logs/<network>)
#   E2E_RECORD=DIR         record the inform round trips for the replay tests in DIR/e2e-sw-1 (docs/upgrade-unifi.md)
# Inform address: unibridge runs on the host and the controller publishes its inform port on the host, so
# http://127.0.0.1:$UB_CTRL_PORT/inform works. Host LAN IPs also work; container-only names do not.
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
# Stop before the cleanup trap is set: the teardown of a VM destroys it and its disks.
if [ "$NETWORK" = vm ] && [ "${E2E_REUSE:-0}" != 1 ]; then
  echo "e2e: NETWORK=vm needs E2E_REUSE=1" >&2
  exit 2
fi
if [ -n "${E2E_RECORD:-}" ]; then
  mkdir -p "$E2E_RECORD"
  E2E_RECORD="$(cd "$E2E_RECORD" && pwd)"
  # unibridge continues the numbers of an older recording: two recordings in one directory make a wrong set.
  if [ -e "$E2E_RECORD/e2e-sw-1" ]; then
    echo "e2e: $E2E_RECORD/e2e-sw-1 exists, use an empty directory for E2E_RECORD" >&2
    exit 2
  fi
fi
root="$here/.."
work="$(mktemp -d)"
logs="${E2E_LOGS:-$UB_DATA_DIR/e2e-logs/$NETWORK}"
staged="$work/logs" # logs go here first; only masked files are copied to $logs
mkdir -p "$staged"
# Remove the files of an earlier run (held-plan.txt: from an older version of this script).
rm -f "$logs"/{controller.log,unibridge.log,devices.json,plans.json,events.json,held-plan.txt}
CTL_POLL=1

E2E_ADMIN_USER=e2e-admin
E2E_ADMIN_PASS=e2e-admin-pass-1234 # dev only
unit_id="e2e-sw/1"
ub_base="http://${UB_ADMIN_ADDR}"
ub_jar="$work/ub-cookies"
ub_pid=""

step() { printf '\n== %s (%ss)\n' "$*" "$SECONDS"; }
die() { echo "e2e: $*" >&2; exit 1; }

# ---- unibridge ----

ub_configure() {
  cat > "$work/unibridge.yaml" <<YAML
controller:
  inform_url: $CTL_INFORM_URL
  forget_after: 2 # the minimum, so that the missed forget takes 2 informs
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
debug:
  record_dir: "${E2E_RECORD:-}" # empty: off
YAML
  printf '%s\n' "$E2E_ADMIN_PASS" | "$work/unibridge" user create --config "$work/unibridge.yaml" --username "$E2E_ADMIN_USER" --admin
}

ub_rpc() { # ub_rpc Service/Method JSON
  curl -fsS -m 30 -b "$ub_jar" -c "$ub_jar" -H 'Content-Type: application/json' -H 'Connect-Protocol-Version: 1' \
    -d "$2" "$ub_base/unibridge.admin.v1.$1"
}
ub_login() {
  ub_rpc AuthService/Login "$(jq -nc --arg u "$E2E_ADMIN_USER" --arg p "$E2E_ADMIN_PASS" '{username:$u,password:$p}')" \
    > /dev/null 2>&1
}
ub_start() {
  "$work/unibridge" run --config "$work/unibridge.yaml" --log-format json --log-level debug >> "$work/unibridge.log" 2>&1 &
  ub_pid=$!
  ctl_wait 30 "the unibridge admin API" ub_login
}
# ub_stop saves the plan and event lists first: they come from the admin API, which ends with the process.
ub_stop() {
  [ -n "$ub_pid" ] || return 0
  ub_save PlanService/ListPlans '{}' plans.json
  ub_save EventService/ListEvents '{"limit":500}' events.json
  kill "$ub_pid" 2> /dev/null || true
  wait "$ub_pid" 2> /dev/null || true
  ub_pid=""
}
ub_save() { # ub_save Service/Method JSON FILE; keeps the older file when the call fails
  if ub_rpc "$1" "$2" > "$work/save.json" 2> /dev/null && jq . "$work/save.json" > "$work/save.pretty" 2> /dev/null; then
    mv "$work/save.pretty" "$staged/$3"
  fi
}

unit() { ub_rpc UnitService/GetUnit "$(jq -nc --arg u "$unit_id" '{id:$u}')" | jq -c .unit; }
unit_ports() { # unit_ports PORT...; the configs from one snapshot; fails when a port is missing
  unit | jq -ce '($ARGS.positional | map(tonumber)) as $want
    | [.snapshot.config.ports[] | select(.index | IN($want[]))] | select(length == ($want | length))' --args "$@"
}
unit_is() { unit 2> /dev/null | jq -e "$1" > /dev/null; }
# wait_collect: wait until unibridge has read the device again, so that the port checks do not see an old snapshot.
wait_collect() {
  local seen
  seen="$(unit | jq -er .lastCollect)"
  ctl_wait 30 "a new snapshot of the device" unit_is ".lastCollect != \"$seen\""
}
port_is() { unit_is ".snapshot.config.ports[] | select(.index == $1) | $2"; } # port_is PORT JQ_CONDITION

plans() { ub_rpc PlanService/ListPlans "$(jq -nc --arg u "$unit_id" '{unitId:$u}')" | jq -c '.plans // []'; }
events() { ub_rpc EventService/ListEvents "$(jq -nc --arg u "$unit_id" '{unitId:$u,limit:500}')" | jq -c '.events // []'; }
last_plan() { plans | jq '[.[].id | tonumber] | max // 0'; }
last_event() { events | jq '[.[].id | tonumber] | max // 0'; }

plan_line() {
  jq -r '"plan \(.id): \(.status) reasons=\(.gateReasons // [] | join(",")) changes=\(.changes | length)",
    (.changes[] | "  \(.kind) port=\(.port // "-") vlan=\(.vlan // "-") \(.oldValue // "") -> \(.newValue // "")")' <<< "$1"
}

# wait_plan AFTER_ID JQ_CONDITION sets $plan to the newest plan. The plan must be newer than AFTER_ID, belong to the
# config that the controller wants now (one change in the controller can give more than one push) and match.
wait_plan() { ctl_wait 90 "a plan after $1 with $2" plan_seen "$1" "$2" && plan_line "$plan"; }
plan_seen() {
  local cfg
  cfg="$(device | jq -r '.cfgversion // empty')"
  plan="$(plans 2> /dev/null | jq -ce --argjson a "$1" --arg c "$cfg" \
    "max_by(.id | tonumber) | values | select((.id | tonumber) > \$a and .cfgversion == \$c) | select($2)")"
}
plan_must() { jq -e "$1" <<< "$plan" > /dev/null || die "plan $(jq -r .id <<< "$plan") does not match: $1"; }
approve_plan() {
  plan="$(ub_rpc PlanService/ApprovePlan "$(jq -c '{id}' <<< "$plan")" | jq -c .plan)"
  jq -r '"plan \(.id): \(.status) by \(.decidedBy)"' <<< "$plan"
  plan_must '.status == "PLAN_STATUS_APPLIED"'
}

# wait_event AFTER_ID KIND JQ_CONDITION sets $event to the newest event that matches.
wait_event() { ctl_wait 90 "event $2 with $3" event_seen "$@" && jq -r '"event \(.kind): \(.message)"' <<< "$event"; }
event_seen() {
  event="$(events 2> /dev/null | jq -ce --argjson a "$1" --arg k "$2" \
    "[.[] | select((.id | tonumber) > \$a and .kind == \$k) | select($3)] | max_by(.id | tonumber) // empty")"
}

# ---- controller ----

device() { ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq -c --arg m "$mac" '.data[]? | select(.mac == $m)'; }
device_is() { device | jq -e "$1" > /dev/null; }

create_vlan() { # create_vlan VLAN_ID; prints the network id
  ctl_cmd POST "/api/s/$CTL_SITE/rest/networkconf" "$(jq -nc --argjson v "$1" \
    '{name:"e2e-vlan\($v)",purpose:"vlan-only",enabled:true,vlan_enabled:true,vlan:$v}')" | jq -er '.data[0]._id'
}
# set_native_vlans PORT=NETWORK_ID...: replace all port overrides of the device.
set_native_vlans() {
  local id body
  id="$(device | jq -er ._id)"
  body="$(jq -nc '{port_overrides: [$ARGS.positional[] | split("=") | {port_idx:(.[0] | tonumber), native_networkconf_id:.[1]}]}' --args "$@")"
  ctl_cmd PUT "/api/s/$CTL_SITE/rest/device/$id" "$body" > /dev/null
}
forget_device() {
  ctl_cmd POST "/api/s/$CTL_SITE/cmd/sitemgr" "$(jq -nc --arg m "$mac" '{cmd:"delete-device",mac:$m}')" > /dev/null
}

# wait_connected CFGVERSION: the controller shows state 1 and the same cfgversion as unibridge.
wait_connected() {
  ctl_wait 120 "the controller to report state 1 with cfgversion $1" device_is ".adopted and .state == 1 and .cfgversion == \"$1\""
  echo "controller: state 1, cfgversion $1"
}
# wait_quiet CFGVERSION: over two more informs the controller does not provision the unit again. The check reads the
# controller: unibridge makes no event for a repeat of a push that it has applied.
wait_quiet() {
  local at last now informs=0
  at="$(device | jq -er .provisioned_at)"
  last="$(unit | jq -er .lastInform)"
  local deadline=$((SECONDS + 90))
  while [ "$informs" -lt 2 ]; do
    [ "$SECONDS" -lt "$deadline" ] || die "timeout waiting for two more informs"
    sleep 1
    # Read the inform time first: the check of the controller then covers the inform that is counted.
    now="$(unit | jq -er .lastInform)"
    device_is ".state == 1 and .cfgversion == \"$1\" and .provisioned_at == $at" || die "the controller provisions the unit again"
    if [ "$now" != "$last" ]; then last="$now" informs=$((informs + 1)); fi
  done
  echo "controller: not provisioned again over two informs"
}

# ---- logs ----

collect() {
  step "collect logs into $logs"
  if [ "$NETWORK" = vm ]; then
    ctl_vm_logs "$staged/vm-$(date +%Y%m%d-%H%M%S)" # a new directory, so that old logs do not mix with these
  else
    ctl_compose logs --no-color > "$staged/controller.log" 2>&1
  fi
  cp "$work/unibridge.log" "$staged/unibridge.log" 2> /dev/null
  # Only these fields: the full device object has the inform key (x_authkey) and syslog_key.
  ctl_api GET "/api/s/$CTL_SITE/stat/device" 2> /dev/null \
    | jq '[.data[]? | {_id, mac, model, version, state, adopted, cfgversion, provisioned_at, last_seen, port_overrides}]' \
      > "$staged/devices.json" 2> /dev/null
  if "$here/redact-logs.sh" "$staged"; then
    mkdir -p "$logs" && cp -R "$staged/." "$logs/"
  else
    echo "the logs are not saved: masking failed" >&2
  fi
}
cleanup() {
  local rc=$?
  trap - EXIT
  set +e
  ub_stop
  collect
  if [ "${E2E_KEEP:-0}" != 1 ] && [ "${E2E_REUSE:-0}" != 1 ]; then
    step "teardown"
    "$here/controller-down.sh" --purge > /dev/null 2>&1
  fi
  rm -rf "$work"
  ctl_tmp_rm
  if [ "$rc" -eq 0 ]; then echo "e2e: PASS ($NETWORK, ${SECONDS}s)"; else echo "e2e: FAIL ($NETWORK, ${SECONDS}s), logs in $logs"; fi
  exit "$rc"
}

# ---- scenarios ----

start_controller() {
  if [ "${E2E_REUSE:-0}" != 1 ]; then
    step "controller up ($NETWORK)"
    "$here/controller-up.sh"
  fi
  step "controller status"
  "$here/controller-status.sh"
  step "controller setup"
  # Use the session of the setup for the whole test: UniFi OS limits the number of logins.
  CTL_TMP="$CTL_TMP" "$here/controller-setup.sh"
  ctl_session || die "controller login failed"
}

# adopt: the unit is pending in the controller. Adopt it and expect a held first push.
adopt() {
  local after
  step "wait for the pending device and adopt it"
  ctl_wait 120 "the unit to be pending in the controller (state 2)" device_is '.state == 2 and (.adopted | not)'
  after="$(last_plan)"
  # State 5 (provisioning) is expected until the held first push is approved.
  CTL_TMP="$CTL_TMP" ADOPT_OK_STATES="1 5" "$here/controller-adopt.sh" --wait 120 "$mac"
  wait_plan "$after" '.status == "PLAN_STATUS_HELD"'
  plan_must '.gateReasons | index("first-push")'
}

approve_first_push() {
  step "approve the first push"
  approve_plan
  wait_connected "$(jq -r .cfgversion <<< "$plan")"
}

# add_vlans: a new VLAN changes the membership of every "Allow All" port, so the gate holds it as a wide change.
add_vlans() {
  local after
  step "create VLAN 10 and 20: held as wide-change"
  after="$(last_plan)"
  net10="$(create_vlan 10)"
  net20="$(create_vlan 20)"
  wait_plan "$after" '[.changes[] | select(.kind == "CHANGE_KIND_VLAN_CREATE") | .vlan] == [10, 20]'
  plan_must '.status == "PLAN_STATUS_HELD" and .gateReasons == ["wide-change"]'
  approve_plan
  wait_connected "$(jq -r .cfgversion <<< "$plan")"
}

# change_one_port: the management VLAN is 1. A port that leaves it is held as mgmt-path. A later change between two
# other VLANs applies without approval. The rule vlan-mode never holds here: the sim is always in 802.1Q mode.
change_one_port() {
  local after
  step "port 3 from VLAN 1 to 20: held as mgmt-path"
  after="$(last_plan)"
  set_native_vlans "3=$net20"
  wait_plan "$after" '.changes | any(.port == 3)'
  plan_must '.status == "PLAN_STATUS_HELD" and .gateReasons == ["mgmt-path"] and all(.changes[]; .port == 3)'
  approve_plan
  wait_connected "$(jq -r .cfgversion <<< "$plan")"
  ctl_wait 30 "PVID 20 on port 3" port_is 3 '.pvid == 20 and .untagged == [20]'

  step "port 3 from VLAN 20 to 10: applied without approval"
  after="$(last_plan)"
  set_native_vlans "3=$net10"
  wait_plan "$after" '.changes | any(.port == 3)'
  plan_must '.status == "PLAN_STATUS_AUTO_APPLIED" and (.gateReasons // []) == [] and all(.changes[]; .port == 3)'
  wait_connected "$(jq -r .cfgversion <<< "$plan")"
  ctl_wait 30 "PVID 10 on port 3" port_is 3 '.pvid == 10 and .untagged == [10]'
  wait_quiet "$(jq -r .cfgversion <<< "$plan")"
}

change_three_ports() {
  local after before now p
  step "ports 4, 5 and 6 to VLAN 10: held as wide-change"
  after="$(last_plan)"
  before="$(unit_ports 4 5 6)"
  set_native_vlans "3=$net10" "4=$net10" "5=$net10" "6=$net10"
  wait_plan "$after" '[.changes[].port] | unique == [4, 5, 6]'
  plan_must '.status == "PLAN_STATUS_HELD" and .gateReasons == ["wide-change", "mgmt-path"]'
  wait_collect
  now="$(unit_ports 4 5 6)"
  [ "$now" = "$before" ] || die "the held plan changed the ports 4 to 6: $before -> $now"
  approve_plan
  wait_connected "$(jq -r .cfgversion <<< "$plan")"
  for p in 4 5 6; do ctl_wait 30 "PVID 10 on port $p" port_is "$p" '.pvid == 10 and .untagged == [10]'; done
}

# change_protected_port: unibridge refuses the change, tells it to the admin and the controller, and makes no plan.
change_protected_port() {
  local after_plan after_event before after cfg
  step "protected port 1 to VLAN 10: refused with a commit error"
  before="$(unit_ports 1)"
  jq -e '.[0].pvid == 1' <<< "$before" > /dev/null || die "port 1 does not start with PVID 1: $before"
  after_plan="$(last_plan)"
  after_event="$(last_event)"
  set_native_vlans "1=$net10" "3=$net10" "4=$net10" "5=$net10" "6=$net10"
  wait_event "$after_event" plan.applied '[.data.refused[]?.setting] == ["switch.port.1"]'
  cfg="$(jq -r .data.cfgversion <<< "$event")"
  wait_connected "$cfg"
  wait_quiet "$cfg"
  [ "$(last_plan)" = "$after_plan" ] || die "a refused change must not make a plan"
  wait_collect
  after="$(unit_ports 1)"
  [ "$after" = "$before" ] || die "protected port 1 changed: $before -> $after"
}

# edit_config: an admin protects port 4 while the unit is adopted. Only the unit restarts: the adoption stays, and the
# gate holds the next push as a first push. The sim loses its VLANs in the restart, so that push has many changes.
edit_config() {
  local target body code after_plan after_event cfg
  step "edit the config: protect port 4 of the adopted unit"
  target="$(ub_rpc ConfigService/ListTargets '{}' | jq -c '.targets[] | select(.spec.name == "e2e-sw")')"
  body="$(jq -c '{etag, spec: (.spec | .units[0].ports.protected = [1, 4])}' <<< "$target")"
  cfg="$(device | jq -er .cfgversion)"
  after_event="$(last_event)"
  code="$(ub_rpc ConfigService/UpdateTarget "$body" 2> /dev/null | jq -r .code || true)"
  [ -z "$code" ] || die "an edit of the protected ports without a confirmation must fail"
  unit_is '.portMap.protected == [1]' || die "the refused edit changed the protected ports"
  ub_rpc ConfigService/UpdateTarget "$(jq -c '.confirmed = true' <<< "$body")" > /dev/null
  ctl_wait 60 "the unit to be connected again" \
    unit_is '.portMap.protected == [1, 4] and .adopted and .informState == "INFORM_STATE_CONNECTED"'
  wait_connected "$cfg"
  wait_quiet "$cfg"
  events | jq -e --argjson a "$after_event" \
    'all(.[]; (.id | tonumber) <= $a or (.kind | IN("adopted", "forgotten", "plan.applied") | not))' > /dev/null \
    || die "the edit changed the adoption or applied a push"

  step "ports 3 and 4 to VLAN 20: held as first-push, port 4 is refused"
  after_plan="$(last_plan)"
  set_native_vlans "3=$net20" "4=$net20" "5=$net10" "6=$net10"
  wait_plan "$after_plan" '.changes | any(.port == 3)'
  plan_must '.status == "PLAN_STATUS_HELD" and (.gateReasons | index("first-push")) and all(.changes[]; .port != 4 and .port != 1)'
  approve_plan
  wait_connected "$(jq -r .cfgversion <<< "$plan")"
  ctl_wait 30 "PVID 20 on port 3" port_is 3 '.pvid == 20'
  port_is 4 '.pvid == 1' || die "protected port 4 changed"
}

# expect_forgotten AFTER_EVENT REASON: unibridge and the controller both show the unit as pending.
expect_forgotten() {
  wait_event "$1" forgotten ".data.reason == \"$2\""
  ctl_wait 60 "the unit to be pending in unibridge" unit_is '.informState == "INFORM_STATE_DEFAULT" and (.adopted | not)'
  ctl_wait 60 "the unit to be pending in the controller" device_is '.state == 2 and (.adopted | not)'
  echo "pending in unibridge and in the controller"
}

forget() {
  local after
  step "forget the device in the controller"
  after="$(last_event)"
  forget_device
  expect_forgotten "$after" setdefault
}

# missed_forget: the controller sends setdefault one time and keeps it in memory. unibridge is stopped and the
# controller restarts, so unibridge never gets it. The controller then answers HTTP 400 to the old key.
missed_forget() {
  local after
  step "forget the device while unibridge is stopped, and restart the controller"
  after="$(last_event)"
  ub_stop
  forget_device
  # UniFi OS writes its database with a delay and needs about 20 s for a clean stop. The default restart kills it
  # after 10 s, and then the forget can be lost.
  ctl_compose restart -t 60 "$CTL_SERVICE"
  CTL_POLL=2 ctl_wait 300 "the controller to answer informs" ctl_inform_ready
  # The restart ends the session on 10.6. Log in one time only, then wait for the Network application.
  CTL_POLL=5 ctl_wait 300 "the controller front end" ctl_api_up
  CTL_POLL=5 ctl_wait 300 "the controller login" ctl_login
  CTL_POLL=2 ctl_wait 300 "the Network application API" ctl_network_up
  ctl_cmd GET "/api/s/$CTL_SITE/stat/device" | jq -e --arg m "$mac" 'all(.data[]; .mac != $m)' > /dev/null \
    || die "the controller lost the forget in the restart"
  ub_start
  expect_forgotten "$after" http-400
}

# check_log: at level debug, each line is one JSON object, and no line has an inform key (32 hex digits). The log is in
# the work directory, so it is not masked yet.
check_log() {
  local n log="$work/unibridge-check.log" # a copy, because unibridge still writes
  step "check the unibridge log"
  cp "$work/unibridge.log" "$log"
  n="$(wc -l < "$log")"
  [ "$(jq -R 'fromjson | select(.time and .level and .msg) | 1' "$log" | wc -l)" = "$n" ] || die "a line of the log is not JSON"
  [ "$(jq -r 'select(.level == "DEBUG" and .unit == "'"$unit_id"'") | 1' "$log" | wc -l)" -gt 0 ] || die "no debug line of the unit"
  ! grep -qE '[0-9A-Fa-f]{32}' "$log" || die "an inform key is in the log"
  echo "$n lines of JSON without an inform key"
}

trap cleanup EXIT

step "build unibridge"
(cd "$root" && CGO_ENABLED=0 go build -trimpath -o "$work/unibridge" ./cmd/unibridge)
start_controller
step "create an admin user and start unibridge with one sim unit"
ub_configure
ub_start

ctl_wait 30 "the MAC of the sim unit" unit_is .mac
mac="$(unit | jq -er .mac)"
adopt
approve_first_push
add_vlans
change_one_port
change_three_ports
change_protected_port
edit_config
forget
adopt
approve_first_push
if [ "$NETWORK" = vm ]; then
  step "missed forget: skipped, there is no container to restart"
else
  missed_forget
  adopt
  approve_first_push
fi
kill -0 "$ub_pid" # unibridge must still run
check_log
