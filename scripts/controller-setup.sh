#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Complete the first-run setup of the dev controller headlessly: local admin, default site, no cloud sign-in.
# Idempotent: when the dev admin can already log in, it only waits for the Network API.
# Variables: NETWORK (11.1.61|10.6), UB_CTRL_USER, UB_CTRL_PASS (dev only), UB_CTRL_TIMEOUT.
here="$(dirname "${BASH_SOURCE[0]}")"
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
trap ctl_tmp_rm EXIT

setup_uos() {
  # The UniFi OS wizard (what the browser does): start -> "set up offline" -> POST the account.
  local sid
  sid="$(curl -sk -m 30 -c "$CTL_JAR" -X POST -H 'content-type: application/json' \
    -d '{"sendTrace":false,"type":"webui"}' "$CTL_BASE/api/setup/start" | jq -r .setupId)"
  [ -n "$sid" ] && [ "$sid" != null ] || { echo "setup/start failed" >&2; return 1; }
  curl -sk -m 30 -b "$CTL_JAR" -c "$CTL_JAR" -X POST "$CTL_BASE/api/setup/offline" > /dev/null
  # The call returns when the console finished provisioning (about 30 s; allow 5 minutes).
  curl -sk -m 300 -b "$CTL_JAR" -c "$CTL_JAR" -X POST -H 'content-type: application/json' \
    -d "$(jq -nc --arg u "$CTL_USER" --arg p "$CTL_PASS" --arg s "$sid" \
      '{name:"unibridge-dev",timezone:"UTC",optimizeNetwork:false,sendDiagnostics:false,
        username:$u,password:$p,setupId:$s,updateFirmware:false}')" \
    -o "$CTL_TMP/setup.out" -w '%{http_code}' "$CTL_BASE/api/setup" > "$CTL_TMP/setup.code"
  case "$(cat "$CTL_TMP/setup.code")" in
    200) ;;
    *) echo "POST /api/setup failed: HTTP $(cat "$CTL_TMP/setup.code") $(head -c 300 "$CTL_TMP/setup.out")" >&2; return 1 ;;
  esac
}

setup_classic() {
  # The classic wizard: create the default admin (default site comes with it), then mark the controller installed.
  local out
  out="$(curl -sk -m 60 -X POST -H 'content-type: application/json' \
    -d "$(jq -nc --arg u "$CTL_USER" --arg p "$CTL_PASS" '{cmd:"add-default-admin",name:$u,email:"dev@example.invalid",x_password:$p}')" \
    "$CTL_BASE/api/cmd/sitemgr")"
  [ "$(jq -r '.meta.rc // empty' <<< "$out")" = ok ] || { echo "add-default-admin failed: $out" >&2; return 1; }
  ctl_login || { echo "login after setup failed" >&2; return 1; }
  ctl_api POST /api/cmd/system '{"cmd":"set-installed"}' > /dev/null
}

ctl_wait "${UB_CTRL_TIMEOUT:-600}" "controller API at $CTL_BASE" ctl_api_up
if ctl_login; then
  echo "dev admin '$CTL_USER' already exists"
else
  echo "running first-run setup ($CTL_FLAVOUR)"
  "setup_$CTL_FLAVOUR"
  ctl_wait "${UB_CTRL_TIMEOUT:-600}" "the login of the dev admin" ctl_login
fi
# Do not log in again while the Network application starts: UniFi OS limits the number of logins.
ctl_wait "${UB_CTRL_TIMEOUT:-600}" "Network application API" ctl_network_up
ctl_api GET "/api/s/$CTL_SITE/stat/sysinfo" | jq -r '.data[0] | "network \(.version) (\(.build)), site '"$CTL_SITE"', login ok as '"$CTL_USER"'"'
echo "devices: $(ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq '.data | length')"
