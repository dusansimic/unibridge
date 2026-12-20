#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Show the logs of the dev controller containers. Extra arguments go to compose, e.g. --tail 100 -f.
here="$(dirname "${BASH_SOURCE[0]}")"
# shellcheck source=lib/controller.sh
. "$here/lib/controller.sh"
ctl_compose logs "${@:---tail=200}"
