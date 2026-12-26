#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Sourced by mise ([env] _.source). Derives per-worktree ports and paths from
# the mise config root so that several worktrees can run side by side.
root="${MISE_PROJECT_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
sum="$(printf '%s' "$root" | cksum | cut -d' ' -f1)"
o=$(( sum % 500 * 10 ))
export UB_INSTANCE="ub$(printf '%s' "$root" | cksum | cut -d' ' -f1 | xargs printf '%08x' | cut -c1-6)"
export UB_ADMIN_PORT=$((18000 + o))
export UB_WEB_PORT=$((15173 + o))
export UB_CTRL_PORT=$((18080 + o))
export UB_CTRL_HTTPS_PORT=$((18443 + o))
export UB_CTRL_UI_PORT=$((11443 + o))
export UB_OPENWRT_SSH_PORT=$((24000 + o))
export UB_OPENWRT_AGENT_PORT=$((24005 + o))
export UB_DATA_DIR="$root/.data"
export UB_ADMIN_ADDR="127.0.0.1:$UB_ADMIN_PORT"
