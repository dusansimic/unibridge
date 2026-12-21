#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Show the logs of the dev controller containers. Extra arguments go to compose, e.g. --tail 100 -f.
here="$(dirname "${BASH_SOURCE[0]}")"
# NETWORK=vm: the VM is managed by deploy/vm/create-vm.sh (no compose project, no UB_CTRL_HOST needed).
if [ "${NETWORK:-}" = vm ]; then exec "$here/../deploy/vm/create-vm.sh" logs "${1:-.data/vm-logs}"; fi
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
ctl_compose logs "${@:---tail=200}"
