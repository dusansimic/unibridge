#!/bin/sh
# SPDX-License-Identifier: BSD-2-Clause
set -e
# Do nothing on an upgrade.
if [ "$1" = remove ] && [ -d /run/systemd/system ]; then
  systemctl disable --now unibridge.service
fi
