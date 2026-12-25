#!/bin/sh
# SPDX-License-Identifier: BSD-2-Clause
set -e
systemd-sysusers unibridge.conf
if [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  # Restarts only a service that runs. A first install does not start it,
  # because the config is not ready.
  systemctl try-restart unibridge.service
fi
