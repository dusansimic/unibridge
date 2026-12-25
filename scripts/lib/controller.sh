#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Shared helpers for the dev controller scripts. Source it; do not run it.
# Needs the variables from scripts/ports.sh (run through `mise run` / `mise exec`).
# Selects the controller flavour with NETWORK: 11.1.61 (default, UniFi OS dialect), 10.6 (classic dialect) or
# vm (official UniFi OS Server in a VM, UniFi OS dialect; needs UB_CTRL_HOST, see deploy/vm/create-vm.sh).
set -euo pipefail

: "${UB_INSTANCE:?run through mise (scripts/ports.sh sets the controller ports)}"
: "${UB_DATA_DIR:?run through mise}"

NETWORK="${NETWORK:-11.1.61}"
# Host and ports of the controller as seen from this machine. Containers publish on 127.0.0.1 and the
# worktree ports; the VM flavour uses the real UniFi OS Server ports (inform 8080, UI 11443) on UB_CTRL_HOST.
CTL_HOST=127.0.0.1
CTL_INFORM_PORT="${UB_CTRL_PORT}"
COMPOSE_FILE_NAME=""
CTL_SERVICE="" # compose service of the controller itself (not its database)
case "$NETWORK" in
  11 | 11.* | uos) CTL_FLAVOUR=uos COMPOSE_FILE_NAME=compose.unifi-os.yaml CTL_SERVICE=unifi-os ;;
  10.6 | 10.6.* | classic) CTL_FLAVOUR=classic COMPOSE_FILE_NAME=compose.network-10.6.yaml CTL_SERVICE=unifi-network-application ;;
  unihosted) CTL_FLAVOUR=uos COMPOSE_FILE_NAME=compose.unifi-os-unihosted.yaml CTL_SERVICE=unifi-os-server ;;
  vm)
    CTL_FLAVOUR=uos
    CTL_HOST="${UB_CTRL_HOST:?NETWORK=vm needs UB_CTRL_HOST (the VM IP address; see deploy/vm/create-vm.sh wait)}"
    CTL_INFORM_PORT=8080
    ;;
  *) echo "unknown NETWORK=$NETWORK (use 11.1.61, 10.6 or vm)" >&2; exit 2 ;;
esac

CTL_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../deploy/dev-controller" && pwd)"
CTL_COMPOSE_FILE="$CTL_DIR/$COMPOSE_FILE_NAME"
CTL_DATA="$UB_DATA_DIR/controller-$UB_INSTANCE"
CTL_USER="${UB_CTRL_USER:-unibridge-dev}"
CTL_PASS="${UB_CTRL_PASS:-unibridge-dev-pass}" # dev only
CTL_SITE="${UB_CTRL_SITE:-default}"
CTL_INFORM_URL="http://${CTL_HOST}:${CTL_INFORM_PORT}/inform"
if [ "$CTL_FLAVOUR" = uos ]; then
  if [ "$NETWORK" = vm ]; then CTL_UI_PORT=11443; else CTL_UI_PORT="${UB_CTRL_UI_PORT}"; fi
  CTL_BASE="https://${CTL_HOST}:${CTL_UI_PORT}"
  CTL_PROXY=/proxy/network
else
  CTL_BASE="https://${CTL_HOST}:${UB_CTRL_HTTPS_PORT}"
  CTL_PROXY=
fi

for tool in curl jq; do
  command -v "$tool" > /dev/null || { echo "$tool is required" >&2; exit 2; }
done

# Container engine: podman when present (rootless works), else docker. Override with UB_CTRL_ENGINE=docker|podman.
if [ -n "${UB_CTRL_ENGINE:-}" ]; then
  CTL_ENGINE="$UB_CTRL_ENGINE"
elif command -v podman > /dev/null; then
  CTL_ENGINE=podman
else
  CTL_ENGINE=docker
fi

ctl_compose() {
  if [ "$NETWORK" = vm ]; then
    echo "NETWORK=vm has no compose project: use deploy/vm/create-vm.sh (create, wait, logs, destroy)" >&2
    return 2
  fi
  if [ "$CTL_ENGINE" = podman ]; then
    podman compose -f "$CTL_COMPOSE_FILE" "$@"
  else
    docker compose -f "$CTL_COMPOSE_FILE" "$@"
  fi
}

# ctl_vm_logs DIR: copy the logs of the VM into DIR (never fails).
ctl_vm_logs() {
  "$CTL_DIR/../vm/create-vm.sh" logs "$1" > /dev/null 2>&1 || true
}

# CTL_TMP has the session (cookies and CSRF token). A script can give its own CTL_TMP to the scripts that it runs, so
# that all of them use one session. Only the script that made the directory removes it.
CTL_TMP_OWN=""
[ -n "${CTL_TMP:-}" ] || { CTL_TMP="$(mktemp -d)"; CTL_TMP_OWN=1; }
CTL_JAR="$CTL_TMP/cookies"
CTL_CSRF=""
ctl_tmp_rm() { [ -z "$CTL_TMP_OWN" ] || rm -rf "$CTL_TMP"; }

# ctl_login: log in as the dev admin; fills the cookie jar and CTL_CSRF.
ctl_login() {
  local path hdr
  if [ "$CTL_FLAVOUR" = uos ]; then path=/api/auth/login; else path=/api/login; fi
  : > "$CTL_JAR"
  hdr="$(curl -sk -m 30 -c "$CTL_JAR" -D - -o "$CTL_TMP/login.out" -X POST \
    -H 'content-type: application/json' \
    -d "$(jq -nc --arg u "$CTL_USER" --arg p "$CTL_PASS" '{username:$u,password:$p}')" \
    "$CTL_BASE$path")" || return 1
  case "$(printf '%s' "$hdr" | head -1)" in *" 200"*) ;; *) return 1 ;; esac
  CTL_CSRF="$(printf '%s' "$hdr" | tr -d '\r' | awk -F': ' 'tolower($1)=="x-csrf-token" || tolower($1)=="x-updated-csrf-token" {print $2}' | tail -1)"
  printf '%s' "$CTL_CSRF" > "$CTL_TMP/csrf"
  if [ "$CTL_FLAVOUR" = uos ]; then
    [ -n "$CTL_CSRF" ]
  else
    # The classic API answers 200 with an HTML placeholder while it boots: require the JSON envelope.
    jq -e '.meta.rc == "ok"' "$CTL_TMP/login.out" > /dev/null 2>&1
  fi
}

# ctl_session: use the session in CTL_TMP if it still works, else log in. UniFi OS limits the number of logins.
ctl_session() {
  if [ -s "$CTL_JAR" ] && [ -f "$CTL_TMP/csrf" ]; then
    CTL_CSRF="$(cat "$CTL_TMP/csrf")"
    if ctl_network_up; then return 0; fi
  fi
  ctl_login
}

# ctl_api METHOD PATH [JSON]: call the Network API. PATH is relative to the proxy root, e.g. /api/s/default/stat/device.
ctl_api() {
  local method="$1" path="$2" data="${3:-}"
  local args=(-sk -m 30 -b "$CTL_JAR" -X "$method" -H 'content-type: application/json')
  [ -n "$CTL_CSRF" ] && args+=(-H "X-CSRF-Token: $CTL_CSRF")
  [ -n "$data" ] && args+=(-d "$data")
  curl "${args[@]}" "$CTL_BASE$CTL_PROXY$path"
}

# ctl_cmd METHOD PATH [JSON]: like ctl_api, but fail unless the controller answers meta.rc=ok.
# The error text has only the reason: a good reply can contain the device key.
ctl_cmd() {
  local out rc
  out="$(ctl_api "$@")" || { echo "$1 $2: no answer" >&2; return 1; }
  rc="$(jq -r '.meta | if .rc == "ok" then "ok" else (.msg // "no meta.rc") end' <<< "$out" 2> /dev/null)" || rc="not JSON"
  [ "$rc" = ok ] || { echo "$1 $2 failed: ${rc:-empty reply}" >&2; return 1; }
  printf '%s\n' "$out"
}

# ctl_wait TIMEOUT_SECONDS MESSAGE CMD...: poll a shell function until it succeeds, every CTL_POLL seconds (default 5).
ctl_wait() {
  local timeout="$1" msg="$2"
  shift 2
  local deadline=$((SECONDS + timeout))
  until "$@"; do
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "timeout after ${timeout}s waiting for: $msg" >&2
      return 1
    fi
    sleep "${CTL_POLL:-5}"
  done
}

# ctl_inform_up: the inform port answers (any HTTP status, 400/404 included).
ctl_inform_up() {
  local code
  code="$(curl -s -m 5 -o /dev/null -w '%{http_code}' "$CTL_INFORM_URL" || true)"
  [ -n "$code" ] && [ "$code" != 000 ]
}

# ctl_inform_ready: the Network application itself answers informs. It refuses this empty one with HTTP 400.
# While it starts, the port is closed or answers something else.
ctl_inform_ready() {
  [ "$(curl -s -m 5 -o /dev/null -w '%{http_code}' -X POST "$CTL_INFORM_URL" || true)" = 400 ]
}

# ctl_api_up: the controller front end answers with a JSON status.
ctl_api_up() {
  if [ "$CTL_FLAVOUR" = uos ]; then
    curl -sk -m 5 "$CTL_BASE/api/system" | jq -e . > /dev/null 2>&1
  else
    curl -sk -m 5 "$CTL_BASE/status" | jq -e ".meta.up == true" > /dev/null 2>&1
  fi
}

# ctl_network_up: the Network application answers the current session. Log in first.
ctl_network_up() { ctl_cmd GET "/api/s/$CTL_SITE/stat/sysinfo" > /dev/null 2>&1; }
