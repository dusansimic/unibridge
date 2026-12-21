#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Start the dev controller containers (podman compose when podman exists, else docker compose).
# NETWORK=11.1.61 (default) or NETWORK=10.6. Does not wait; run controller:status for that.
here="$(dirname "${BASH_SOURCE[0]}")"
# NETWORK=vm: the VM is managed by deploy/vm/create-vm.sh (no compose project, no UB_CTRL_HOST needed).
if [ "${NETWORK:-}" = vm ]; then exec "$here/../deploy/vm/create-vm.sh" create; fi
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
mkdir -p "$CTL_DATA"
echo "starting controller $NETWORK ($CTL_FLAVOUR) as project unibridge-ctl-$UB_INSTANCE"
echo "  inform $CTL_INFORM_URL   UI/API $CTL_BASE"
ctl_compose up -d
