#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Stop and remove the dev controller containers. Data stays in .data/controller-<instance>/ unless --purge.
# Rootless podman: the data is owned by sub-uids, so --purge deletes it inside the user namespace.
here="$(dirname "${BASH_SOURCE[0]}")"
# NETWORK=vm: the VM is managed by deploy/vm/create-vm.sh (no compose project, no UB_CTRL_HOST needed).
if [ "${NETWORK:-}" = vm ]; then exec "$here/../deploy/vm/create-vm.sh" destroy; fi
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
ctl_compose down --remove-orphans -t 10 || true
if [ "${1:-}" = --purge ]; then
  if [ "$CTL_ENGINE" = podman ]; then podman unshare rm -rf "$CTL_DATA"; else rm -rf "$CTL_DATA"; fi
  echo "removed $CTL_DATA"
fi
