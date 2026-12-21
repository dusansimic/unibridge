#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Official UniFi OS Server in a libvirt VM: a Debian 13 cloud image that installs Ubiquiti's official
# installer on first boot (cloud-init). Used locally as a fallback controller and by the experimental
# "e2e-vm" CI job (.github/workflows/e2e.yml). See docs/dev-controller.md.
# Needs: virt-install, virsh, qemu-img, curl, jq, ssh, and for the cloud-init seed xorriso or genisoimage.
#
# Usage: deploy/vm/create-vm.sh [create|wait [timeout_seconds]|ip|logs [dir]|destroy]
#   create   make the disk and the VM and start it (returns at once; the install takes 10 to 25 minutes)
#   wait     wait for an IPv4 address and for the end of the installer; progress goes to stderr and the IP
#            address is the only line on stdout. Default timeout 2400 s. On failure it prints the install log tail.
#   ip       print the IPv4 address of the VM
#   logs     copy the install log, the cloud-init logs and the UniFi OS Server logs over SSH (default dir
#            $VM_DIR/logs). Never fails because of one missing file.
#   destroy  stop the VM and delete its disk
# Env:   VM_NAME (default unibridge-uos)   VM_DIR (default ~/.local/share/unibridge-vm)
#        LIBVIRT_URI (default qemu:///session)   VM_NETWORK (default user; CI uses network=default, which
#        gives the VM an address like 192.168.122.x that the host can reach. "user" has no address, so
#        wait/ip/logs need VM_NETWORK=network=default and qemu:///system)
#        VM_CPU (virt-install --cpu value; empty = virt-install default, e.g. host-passthrough)
#        VM_CPUS (2)  VM_MEMORY_MB (4096)  VM_DISK_GB (32; the installer needs 15 GB free in /home)
#        VM_SSH_KEY (default ~/.ssh/id_ed25519.pub; the private key is the same path without .pub)
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VM_NAME="${VM_NAME:-unibridge-uos}"
VM_DIR="${VM_DIR:-$HOME/.local/share/unibridge-vm}"
LIBVIRT_URI="${LIBVIRT_URI:-qemu:///session}"
VM_NETWORK="${VM_NETWORK:-user}"
VM_CPUS="${VM_CPUS:-2}"
VM_CPU="${VM_CPU:-}"
VM_MEMORY_MB="${VM_MEMORY_MB:-4096}"
VM_DISK_GB="${VM_DISK_GB:-32}"
VM_SSH_KEY="${VM_SSH_KEY:-$HOME/.ssh/id_ed25519.pub}"
VM_SSH_PRIV="${VM_SSH_KEY%.pub}"
DEBIAN_IMAGE_URL="https://cloud.debian.org/images/cloud/trixie/latest/debian-13-generic-amd64.qcow2"
FW_API="https://fw-update.ubnt.com/api/firmware-latest?filter=eq~~product~~unifi-os-server&filter=eq~~channel~~release"
UI_PORT=11443 # UniFi OS Server: web UI and /proxy/network API (443 inside the container)

log() { echo "$@" >&2; }
virsh_() { virsh -c "$LIBVIRT_URI" "$@"; }
vm_ip() {
  local src
  for src in lease arp; do
    virsh_ domifaddr "$VM_NAME" --source "$src" 2> /dev/null | awk '/ipv4/ {split($4, a, "/"); print a[1]; found=1; exit} END {exit !found}' && return 0
  done
  return 0
}
# The serial console log is written by libvirt (root with qemu:///system): read it directly or through sudo -n.
console_log() { echo "$VM_DIR/$VM_NAME-console.log"; }
console_tail() { # console_tail LINES
  local f
  f="$(console_log)"
  tail -n "$1" "$f" 2> /dev/null || sudo -n tail -n "$1" "$f" 2> /dev/null || echo "(no console log at $f)"
}
qemu_log() { # libvirt's QEMU log of the domain (system libvirt: /var/log/libvirt/qemu, session: ~/.cache)
  local f
  for f in "/var/log/libvirt/qemu/$VM_NAME.log" "$HOME/.cache/libvirt/qemu/log/$VM_NAME.log"; do
    tail -n "$1" "$f" 2> /dev/null && return 0
    sudo -n tail -n "$1" "$f" 2> /dev/null && return 0
  done
  echo "(no QEMU log found)"
}
vm_diag() { # state of the domain and the DHCP leases, for logs
  virsh_ domstate "$VM_NAME" --reason 2>&1 || true
  virsh_ domifaddr "$VM_NAME" --source lease 2>&1 || true
  case "$VM_NETWORK" in
    network=*) virsh_ net-dhcp-leases "${VM_NETWORK#network=}" 2>&1 || true ;;
  esac
}
ssh_() { # ssh_ IP COMMAND...
  local ip="$1"
  shift
  ssh -i "$VM_SSH_PRIV" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
    -o BatchMode=yes -o ConnectTimeout=10 "ubnt@$ip" "$@"
}
need() {
  local tool
  for tool in "$@"; do
    command -v "$tool" > /dev/null || { echo "$tool is required" >&2; exit 2; }
  done
}

cmd="${1:-create}"
case "$cmd" in
  destroy)
    need virsh
    virsh_ destroy "$VM_NAME" 2> /dev/null || true
    virsh_ undefine "$VM_NAME" --remove-all-storage --nvram 2> /dev/null || true
    exit 0 ;;
  ip)
    need virsh
    vm_ip
    exit 0 ;;
  wait)
    need virsh ssh curl jq
    timeout="${2:-2400}"
    deadline=$((SECONDS + timeout))
    if [ "$VM_NETWORK" = user ]; then
      echo "wait needs a network with a host-reachable address: set VM_NETWORK=network=default (and LIBVIRT_URI=qemu:///system)" >&2
      exit 2
    fi
    fail() { # fail MESSAGE: print the logs that help and stop
      log "ERROR: $1"
      if [ -n "${ip:-}" ]; then
        log "--- uos-install.log (tail) ---"
        ssh_ "$ip" 'sudo tail -n 80 /var/log/uos-install.log 2>&1; echo "--- cloud-init status ---"; cloud-init status --long 2>&1; echo "--- cloud-init-output.log (tail) ---"; sudo tail -n 40 /var/log/cloud-init-output.log 2>&1' >&2 || log "(VM not reachable over SSH)"
      fi
      exit 1
    }
    ip=""
    log "waiting for an IPv4 address of $VM_NAME"
    next_diag=$((SECONDS + 60))
    until ip="$(vm_ip)" && [ -n "$ip" ]; do
      if [ "$SECONDS" -ge "$deadline" ]; then
        { vm_diag; echo "--- console (tail) ---"; console_tail 80; } >&2
        fail "no IPv4 address after ${timeout}s"
      fi
      if virsh_ domstate "$VM_NAME" 2> /dev/null | grep -q 'shut off'; then
        { vm_diag; echo "--- console (tail) ---"; console_tail 80; echo "--- QEMU log (tail) ---"; qemu_log 60; } >&2
        fail "the VM stopped before it got an address"
      fi
      if [ "$SECONDS" -ge "$next_diag" ]; then
        { vm_diag; echo "--- console (tail) ---"; console_tail 15; } >&2
        next_diag=$((SECONDS + 60))
      fi
      sleep 5
    done
    log "VM address $ip; waiting for the installer (marker /var/lib/uos-install.done)"
    while true; do
      if state="$(ssh_ "$ip" 'if [ -f /var/lib/uos-install.done ]; then echo done; elif [ -f /var/lib/uos-install.failed ]; then echo failed; else echo running; fi' 2> /dev/null)"; then
        case "$state" in
          done) break ;;
          failed) fail "the UniFi OS Server installer failed" ;;
        esac
      fi
      [ "$SECONDS" -lt "$deadline" ] || fail "installer not finished after ${timeout}s"
      sleep 10
    done
    # Versions for the CI log. Best effort: none of this may fail the wait.
    log "UniFi OS Server installed on $ip. Versions (best effort):"
    ssh_ "$ip" 'sudo uosserver status 2>&1 | head -n 30' >&2 || true
    until curl -sk -m 5 "https://$ip:$UI_PORT/api/system" | jq -e . > /dev/null 2>&1; do
      [ "$SECONDS" -lt "$deadline" ] || { log "UI at https://$ip:$UI_PORT did not answer; continuing"; break; }
      sleep 5
    done
    curl -sk -m 10 "https://$ip:$UI_PORT/api/system" 2> /dev/null | jq -c '.' 2> /dev/null | head -c 600 >&2 || true
    log ""
    echo "$ip"
    exit 0 ;;
  logs)
    need virsh ssh
    out="${2:-$VM_DIR/logs}"
    mkdir -p "$out"
    ip="$(vm_ip || true)"
    vm_diag > "$out/domain.txt" 2>&1
    qemu_log 5000 > "$out/qemu.log"
    console_tail 5000 > "$out/console.log"
    if [ -z "$ip" ]; then
      echo "no VM address; no logs copied" | tee "$out/NO-VM.txt" >&2
      exit 0
    fi
    uos_user='sudo su -s /bin/bash uosserver -c'
    fetch() { # fetch NAME REMOTE_COMMAND
      ssh_ "$ip" "$2" > "$out/$1" 2>&1 || echo "(command failed: $2)" >> "$out/$1"
    }
    fetch uos-install.log 'sudo cat /var/log/uos-install.log'
    fetch cloud-init.log 'sudo cat /var/log/cloud-init.log'
    fetch cloud-init-output.log 'sudo cat /var/log/cloud-init-output.log'
    fetch cloud-init-status.txt 'cloud-init status --long'
    fetch uosserver-status.txt 'sudo uosserver status'
    fetch journal-uosserver.log 'sudo journalctl -u uosserver -u uosserver-updater --no-pager -n 2000'
    fetch podman-logs.log "$uos_user 'cd ~; podman logs uosserver' 2>&1"
    fetch podman-ps.txt "$uos_user 'cd ~; podman ps -a' 2>&1"
    fetch df.txt 'df -h; free -m'
    log "VM logs in $out"
    exit 0 ;;
  create) ;;
  *) echo "usage: $0 [create|wait [timeout]|ip|logs [dir]|destroy]" >&2; exit 2 ;;
esac

need virt-install virsh qemu-img curl jq
[ -r "$VM_SSH_KEY" ] || { echo "SSH public key $VM_SSH_KEY not found (set VM_SSH_KEY)" >&2; exit 2; }
mkdir -p "$VM_DIR"

# 1. Official installer: Ubiquiti's firmware API lists the newest UniFi OS Server release per platform.
#    The linux-x64 entry carries the download link and the sha256 of the installer.
fw="$(curl -fsSL "$FW_API")"
installer_url="$(jq -r '._embedded.firmware[] | select(.platform == "linux-x64") | ._links.data.href' <<< "$fw")"
installer_sha="$(jq -r '._embedded.firmware[] | select(.platform == "linux-x64") | .sha256_checksum' <<< "$fw")"
installer_ver="$(jq -r '._embedded.firmware[] | select(.platform == "linux-x64") | .version' <<< "$fw")"
[ -n "$installer_url" ] && [ "$installer_url" != null ] || { echo "no linux-x64 installer in the firmware API answer" >&2; exit 1; }
echo "UniFi OS Server $installer_ver: $installer_url"

# 2. Debian 13 cloud image and a copy-on-write disk on top of it.
base="$VM_DIR/debian-13-generic-amd64.qcow2"
[ -f "$base" ] || curl -fL -o "$base" "$DEBIAN_IMAGE_URL"
disk="$VM_DIR/$VM_NAME.qcow2"
rm -f "$disk"
qemu-img create -f qcow2 -F qcow2 -b "$base" "$disk" "${VM_DISK_GB}G" > /dev/null

# 3. cloud-init seed: user "ubnt" with your key, podman, and the installer run on first boot.
seed="$VM_DIR/seed"
mkdir -p "$seed"
sed -e "s#@SSH_KEY@#$(cat "$VM_SSH_KEY")#" \
    -e "s#@INSTALLER_URL@#$installer_url#" \
    -e "s#@INSTALLER_SHA256@#$installer_sha#" \
    "$here/user-data.tmpl" > "$seed/user-data"
printf 'instance-id: %s\nlocal-hostname: %s\n' "$VM_NAME" "$VM_NAME" > "$seed/meta-data"

# 4. os-variant: the osinfo-db of older hosts (Ubuntu 24.04) may not know debian13.
os_variant="detect=on,require=off"
if command -v osinfo-query > /dev/null; then
  for v in debian13 debian12 debian11; do
    if [ -n "$(osinfo-query os short-id="$v" 2> /dev/null | tail -n +3)" ]; then os_variant="$v"; break; fi
  done
fi
echo "os variant: $os_variant, network: $VM_NETWORK"

cpu_args=()
[ -n "$VM_CPU" ] && cpu_args=(--cpu "$VM_CPU")
virt-install --connect "$LIBVIRT_URI" --name "$VM_NAME" "${cpu_args[@]}" \
  --vcpus "$VM_CPUS" --memory "$VM_MEMORY_MB" \
  --disk "path=$disk,format=qcow2" \
  --import --os-variant "$os_variant" \
  --network "$VM_NETWORK" \
  --graphics none \
  --serial "file,path=$(console_log)" \
  --cloud-init "user-data=$seed/user-data,meta-data=$seed/meta-data" \
  --noautoconsole

cat <<MSG
VM "$VM_NAME" started. The installer runs on first boot (10 to 25 minutes). Next:
  VM_NETWORK=network=default LIBVIRT_URI=qemu:///system $0 wait    (prints the IP address)
  ssh ubnt@<ip> tail -f /var/log/uos-install.log
With the default user-mode network the VM has no reachable address; use VM_NETWORK=network=default with
LIBVIRT_URI=qemu:///system, then run the e2e test against it:
  NETWORK=vm UB_CTRL_HOST=<ip> E2E_REUSE=1 mise run e2e
(UniFi OS Server ports: inform 8080, UI and API 11443.)
MSG
