#!/bin/bash
# SPDX-License-Identifier: BSD-2-Clause
# Creates the application user and databases for the UniFi Network application.
# Runs once, on first start of an empty mongo data directory.
set -eu
if command -v mongosh > /dev/null 2>&1; then bin=mongosh; else bin=mongo; fi
"$bin" --quiet <<MONGO
use ${MONGO_AUTHSOURCE}
db.auth("${MONGO_INITDB_ROOT_USERNAME}", "${MONGO_INITDB_ROOT_PASSWORD}")
db.createUser({
  user: "${MONGO_USER}",
  pwd: "${MONGO_PASS}",
  roles: [
    "clusterMonitor",
    { db: "${MONGO_DBNAME}", role: "dbOwner" },
    { db: "${MONGO_DBNAME}_stat", role: "dbOwner" },
    { db: "${MONGO_DBNAME}_audit", role: "dbOwner" },
    { db: "${MONGO_DBNAME}_restore", role: "dbOwner" }
  ]
})
MONGO
