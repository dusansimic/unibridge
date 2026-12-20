#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Fallback dev controller: create a libvirt VM (Debian 13 cloud image, 2 vCPU, 4 GB RAM, 32 GB disk) that
# installs Ubiquiti's official UniFi OS Server installer on first boot (cloud-init).
# NOT run by CI and not run automatically. Needs: virt-install, qemu-img, curl, jq, a user session libvirt
# (qemu:///session) or system libvirt, and about 2 GB of download. See docs/dev-controller.md.
#
# Usage: deploy/vm/create-vm.sh [create|destroy|ip]
# Env:   VM_NAME (default unibridge-uos)  VM_DIR (default ~/.local/share/unibridge-vm)
#        LIBVIRT_URI (default qemu:///session)  VM_SSH_KEY (default ~/.ssh/id_ed25519.pub)
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VM_NAME="${VM_NAME:-unibridge-uos}"
VM_DIR="${VM_DIR:-$HOME/.local/share/unibridge-vm}"
LIBVIRT_URI="${LIBVIRT_URI:-qemu:///session}"
VM_SSH_KEY="${VM_SSH_KEY:-$HOME/.ssh/id_ed25519.pub}"
DEBIAN_IMAGE_URL="https://cloud.debian.org/images/cloud/trixie/latest/debian-13-generic-amd64.qcow2"
FW_API="https://fw-update.ubnt.com/api/firmware-latest?filter=eq~~product~~unifi-os-server&filter=eq~~channel~~release"

for tool in virt-install qemu-img curl jq; do
  command -v "$tool" > /dev/null || { echo "$tool is required" >&2; exit 2; }
done
virsh_() { virsh -c "$LIBVIRT_URI" "$@"; }

cmd="${1:-create}"
case "$cmd" in
  destroy)
    virsh_ destroy "$VM_NAME" 2> /dev/null || true
    virsh_ undefine "$VM_NAME" --remove-all-storage --nvram 2> /dev/null || true
    exit 0 ;;
  ip)
    virsh_ domifaddr "$VM_NAME"
    exit 0 ;;
  create) ;;
  *) echo "usage: $0 [create|destroy|ip]" >&2; exit 2 ;;
esac

[ -r "$VM_SSH_KEY" ] || { echo "SSH public key $VM_SSH_KEY not found (set VM_SSH_KEY)" >&2; exit 2; }
mkdir -p "$VM_DIR"

# 1. Official installer: Ubiquiti's firmware API lists the newest UniFi OS Server release per platform.
#    The linux-x64 entry carries the download link and the sha256 of the installer.
fw="$(curl -fsSL "$FW_API")"
installer_url="$(jq -r '._embedded.firmware[] | select(.platform == "linux-x64") | ._links.data.href' <<< "$fw")"
installer_sha="$(jq -r '._embedded.firmware[] | select(.platform == "linux-x64") | .sha256_checksum' <<< "$fw")"
installer_ver="$(jq -r '._embedded.firmware[] | select(.platform == "linux-x64") | .version' <<< "$fw")"
echo "UniFi OS Server $installer_ver: $installer_url"

# 2. Debian 13 cloud image and a 32 GB copy-on-write disk on top of it.
base="$VM_DIR/debian-13-generic-amd64.qcow2"
[ -f "$base" ] || curl -fL -o "$base" "$DEBIAN_IMAGE_URL"
disk="$VM_DIR/$VM_NAME.qcow2"
qemu-img create -f qcow2 -F qcow2 -b "$base" "$disk" 32G > /dev/null

# 3. cloud-init seed: user "ubnt" with your key, podman, and the installer run on first boot.
seed="$VM_DIR/seed"
mkdir -p "$seed"
sed -e "s#@SSH_KEY@#$(cat "$VM_SSH_KEY")#" \
    -e "s#@INSTALLER_URL@#$installer_url#" \
    -e "s#@INSTALLER_SHA256@#$installer_sha#" \
    "$here/user-data.tmpl" > "$seed/user-data"
printf 'instance-id: %s\nlocal-hostname: %s\n' "$VM_NAME" "$VM_NAME" > "$seed/meta-data"

virt-install --connect "$LIBVIRT_URI" --name "$VM_NAME" \
  --vcpus 2 --memory 4096 \
  --disk "path=$disk,format=qcow2" \
  --import --os-variant debian13 \
  --network user \
  --cloud-init "user-data=$seed/user-data,meta-data=$seed/meta-data" \
  --noautoconsole

cat <<MSG
VM "$VM_NAME" started. The installer runs on first boot (10 to 20 minutes); follow it with:
  virsh -c $LIBVIRT_URI console $VM_NAME        (or: ssh ubnt@<ip> tail -f /var/log/uos-install.log)
IP address:     $0 ip
With the default user-mode network, reach the UniFi OS UI and the inform port through SSH forwards:
  ssh -L 11443:localhost:443 -L 18080:localhost:8080 ubnt@<ip>
Then run the setup against it (see docs/dev-controller.md).
MSG
