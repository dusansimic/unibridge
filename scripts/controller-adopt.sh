#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Adopt every pending device of the dev controller through its API (like clicking "Adopt").
# Usage: scripts/controller-adopt.sh [--wait SECONDS] [MAC...]
#   --wait N   also wait up to N seconds until each adopted device is connected (state 1)
#   MAC...     only adopt these devices (default: all pending devices)
# Env ADOPT_OK_STATES (default "1"): device states that count as connected. A device whose first config push
# is held for approval stays in state 5 (provisioning), so the e2e flow before approval uses "1 5".
# Exit code 0 when at least one device was adopted or nothing was pending; 1 on API errors or timeouts.
here="$(dirname "${BASH_SOURCE[0]}")"
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
trap 'rm -rf "$CTL_TMP"' EXIT

wait_s=0
ok_states=" ${ADOPT_OK_STATES:-1} "
state_ok() { [ -n "$1" ] && [[ "$ok_states" == *" $1 "* ]]; }
if [ "${1:-}" = --wait ]; then wait_s="$2"; shift 2; fi
only=("$@")

ctl_login || { echo "login failed (run controller:setup first)" >&2; exit 1; }

# Pending devices: not adopted yet. State 2 on the wire is "pending adoption" for both dialects.
pending() {
  ctl_api GET "/api/s/$CTL_SITE/stat/device" | jq -r '.data[] | select((.adopted // false) == false) | .mac'
}

adopted=()
for mac in $(pending); do
  if [ "${#only[@]}" -gt 0 ] && ! printf '%s\n' "${only[@]}" | grep -qix "$mac"; then continue; fi
  out="$(ctl_api POST "/api/s/$CTL_SITE/cmd/devmgr" "$(jq -nc --arg m "$mac" '{cmd:"adopt",mac:$m}')")"
  if [ "$(jq -r '.meta.rc // empty' <<< "$out")" != ok ]; then
    echo "adopt $mac failed: $out" >&2
    exit 1
  fi
  echo "adopt sent: $mac"
  adopted+=("$mac")
done
[ "${#adopted[@]}" -gt 0 ] || { echo "no pending devices"; exit 0; }

if [ "$wait_s" -gt 0 ]; then
  for mac in "${adopted[@]}"; do
    deadline=$((SECONDS + wait_s))
    until state_ok "$(ctl_api GET "/api/s/$CTL_SITE/stat/device/$mac" | jq -r '.data[0] | select(.adopted == true) | .state // empty')"; do
      [ "$SECONDS" -lt "$deadline" ] || { echo "timeout: $mac not connected after ${wait_s}s" >&2; exit 1; }
      sleep 3
    done
    echo "connected: $mac"
  done
fi
