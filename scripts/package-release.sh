#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Package dist/unibridge-linux-{amd64,arm64} (from `mise run build:all`) into release archives:
#   dist/release/unibridge_<version>_linux_<arch>.tar.gz and dist/release/checksums.txt
# Usage: scripts/package-release.sh VERSION   (VERSION without the leading v)
set -euo pipefail
version="${1:?usage: package-release.sh VERSION}"
cd "$(dirname "${BASH_SOURCE[0]}")/.."
out=dist/release
rm -rf "$out"
mkdir -p "$out"
for arch in amd64 arm64; do
  name="unibridge_${version}_linux_${arch}"
  stage="$(mktemp -d)/$name"
  mkdir -p "$stage"
  install -m 0755 "dist/unibridge-linux-$arch" "$stage/unibridge"
  cp LICENSE THIRD_PARTY_NOTICES.md README.md unibridge.example.yaml "$stage/"
  tar -C "$(dirname "$stage")" -czf "$out/$name.tar.gz" "$name"
done
(cd "$out" && sha256sum ./*.tar.gz | sed 's# \./# #' > checksums.txt)
cat "$out/checksums.txt"
