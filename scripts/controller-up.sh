#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Start the dev controller containers (podman compose when podman exists, else docker compose).
# NETWORK=11.1.61 (default) or NETWORK=10.6. Does not wait; run controller:status for that.
here="$(dirname "${BASH_SOURCE[0]}")"
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
mkdir -p "$CTL_DATA"
echo "starting controller $NETWORK ($CTL_FLAVOUR) as project unibridge-ctl-$UB_INSTANCE"
echo "  inform http://127.0.0.1:$UB_CTRL_PORT/inform   UI/API $CTL_BASE"
ctl_compose up -d
