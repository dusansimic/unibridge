#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Run the fake controller and unibridge (config/dev.yaml) together. Ctrl+C stops both.
# The fake controller listens where config/dev.yaml sends informs: 127.0.0.1:$UB_CTRL_PORT.
set -euo pipefail
: "${UB_CTRL_PORT:?run through mise}"
cd "$(dirname "${BASH_SOURCE[0]}")/.."
mkdir -p "$UB_DATA_DIR"
go build -o "$UB_DATA_DIR/unibridge" ./cmd/unibridge
pids=()
cleanup() { kill "${pids[@]}" 2> /dev/null || true; wait 2> /dev/null || true; }
trap cleanup EXIT INT TERM
"$UB_DATA_DIR/unibridge" dev fake-controller --listen "127.0.0.1:$UB_CTRL_PORT" --scenario "${UB_SCENARIO:-demo}" &
pids+=($!)
sleep 1
"$UB_DATA_DIR/unibridge" run --config config/dev.yaml &
pids+=($!)
echo "admin UI/API: http://$UB_ADMIN_ADDR   fake controller state: http://127.0.0.1:$UB_CTRL_PORT/devctl/state"
wait -n "${pids[@]}"
