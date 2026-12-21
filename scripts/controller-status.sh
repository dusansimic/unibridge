#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Wait until the dev controller answers on the inform port and on its API (timeout 10 minutes).
# Usage: scripts/controller-status.sh [--once]
here="$(dirname "${BASH_SOURCE[0]}")"
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"

report() {
  printf 'controller %s (%s)  inform=%s api=%s\n' "$NETWORK" "$CTL_FLAVOUR" \
    "$(ctl_inform_up && echo up || echo down)" "$(ctl_api_up && echo up || echo down)"
}

if [ "${1:-}" = --once ]; then
  report
  ctl_inform_up && ctl_api_up
  exit
fi
start=$SECONDS
ctl_wait "${UB_CTRL_TIMEOUT:-600}" "inform port $CTL_INFORM_PORT" ctl_inform_up
ctl_wait "${UB_CTRL_TIMEOUT:-600}" "controller API at $CTL_BASE" ctl_api_up
report
echo "healthy after $((SECONDS - start))s"
