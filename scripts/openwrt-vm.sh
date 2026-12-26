#!/usr/bin/env bash
# SPDX-License-Identifier: BSD-2-Clause
# Test the driver openwrt and unibridge-agent in an OpenWrt VM with simulated radios (mise run test:openwrt).
# Local only: it needs qemu-system-x86_64, qemu-img, curl, openssl and ssh, and it is faster with /dev/kvm.
#
# The script downloads the OpenWrt image, checks its sha256 and boots it with QEMU user-mode networking. The ports
# are on 127.0.0.1 only (scripts/ports.sh). It installs the packages for the simulated radios, boots the VM again
# without network access, installs the agent and runs the Go test internal/driver/openwrt/vm_test.go.
#
# To use a VM that runs already (with the packages, and a forward of a host port to its port 9443), set
# UB_OPENWRT_SSH to a command that runs its arguments as root in the VM, and UB_OPENWRT_ADDR to 127.0.0.1:PORT.
#
# With UB_OPENWRT_E2E=1 the script runs scripts/e2e.sh with the agent as the access point, in place of the Go test:
# a dev controller (NETWORK) changes WLANs, and they arrive in OpenWrt.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck source=scripts/ports.sh
source "$root/scripts/ports.sh"

version=25.12.7
url=https://downloads.openwrt.org/releases/$version/targets/x86/64
image=openwrt-$version-x86-64-generic-ext4-combined.img.gz
packages="kmod-mac80211-hwsim wpad-mbedtls wifi-scripts iw-full ip-full rpcd-mod-iwinfo"
cache=${UB_OPENWRT_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/unibridge/openwrt-$version}
work=$(mktemp -d)

cleanup() {
	if [ -f "$work/vm.pid" ]; then
		kill "$(cat "$work/vm.pid")" 2>/dev/null || true
	fi
	rm -rf "${work:?}"
}
trap cleanup EXIT

need() {
	for program in "$@"; do
		command -v "$program" >/dev/null || {
			echo "openwrt-vm: $program is missing" >&2
			exit 1
		}
	done
}

wait_ssh() {
	for _ in $(seq 90); do
		if "$UB_OPENWRT_SSH" true 2>/dev/null; then
			return 0
		fi
		sleep 1
	done
	echo "openwrt-vm: the VM does not answer" >&2
	tail -n 30 "$work/console" >&2 || true
	return 1
}

# boot starts the VM. With restrict=on it has no network but the forwarded ports.
boot() {
	local accel=()
	if [ -w /dev/kvm ]; then
		accel=(-enable-kvm)
	fi
	qemu-system-x86_64 "${accel[@]}" -m 512 -smp 2 -display none -monitor none -serial "file:$work/console" \
		-pidfile "$work/vm.pid" -daemonize -drive "file=$work/disk.qcow2,if=virtio,format=qcow2" \
		-nic "user,model=virtio-net-pci,net=192.168.1.0/24,host=192.168.1.2,dns=192.168.1.3,restrict=$1,hostfwd=tcp:127.0.0.1:$UB_OPENWRT_SSH_PORT-192.168.1.1:22,hostfwd=tcp:127.0.0.1:$UB_OPENWRT_AGENT_PORT-192.168.1.1:9443"
	wait_ssh
}

shutdown_vm() {
	local pid
	pid=$(cat "$work/vm.pid")
	"$UB_OPENWRT_SSH" 'sync; poweroff' || true
	for _ in $(seq 60); do
		kill -0 "$pid" 2>/dev/null || break
		sleep 1
	done
	kill "$pid" 2>/dev/null || true
	rm -f "${work:?}/vm.pid"
}

vm() { "$UB_OPENWRT_SSH" "$@"; }

# wlan SSID ENCRYPTION NETWORK: the WLAN is on both radios with these settings.
wlan() {
	local section sections n=0
	mapfile -t sections < <(sed -n "s/^\(wireless\.ub_[^.]*\)\.ssid='$1'\$/\1/p" "$work/wireless")
	for section in "${sections[@]}"; do
		grep -qxF "$section.encryption='$2'" "$work/wireless" && grep -qxF "$section.network='$3'" "$work/wireless" &&
			n=$((n + 1))
	done
	[ "$n" -eq 2 ] || {
		echo "openwrt-vm: the WLAN $1 is not correct" >&2
		return 1
	}
}

# check_wlans: the Wi-Fi config of OpenWrt after the scenarios of scripts/e2e.sh, before it deletes the WLANs.
check_wlans() {
	echo "openwrt-vm: check the Wi-Fi config of OpenWrt"
	vm "uci -X show wireless | grep -v '\.key='" | tee "$work/wireless"
	wlan e2e-wpa2 psk2+ccmp iot
	wlan e2e-wpa3 sae lan
	if grep -E "ssid='(e2e-open|e2e-eap)'" "$work/wireless"; then
		echo "openwrt-vm: a WLAN that must not be there" >&2
		exit 1
	fi
	[ "$(grep -c "\.country='DE'" "$work/wireless")" -eq 2 ]
	if vm 'logread; ps w' | grep -F E2e-Wifi-Key; then
		echo "openwrt-vm: a passphrase is in the log or the process list" >&2
		exit 1
	fi
}

if [ "${1:-}" = check ]; then # scripts/e2e.sh calls this
	check_wlans
	exit
fi

need go openssl

if [ -z "${UB_OPENWRT_SSH:-}" ]; then
	need qemu-system-x86_64 qemu-img curl sha256sum gzip ssh

	mkdir -p "$cache"
	curl -fsSL -o "$work/sha256sums" "$url/sha256sums"
	sum=$(awk -v name="*$image" '$2 == name {print $1}' "$work/sha256sums")
	[ -n "$sum" ] || {
		echo "openwrt-vm: no checksum of $image in sha256sums" >&2
		exit 1
	}
	if [ ! -f "$cache/$image" ]; then
		curl -fsSL -o "$cache/$image.part" "$url/$image"
		mv "$cache/$image.part" "$cache/$image"
	fi
	echo "$sum  $cache/$image" | sha256sum -c --quiet - || {
		echo "openwrt-vm: remove $cache/$image and run the test again" >&2
		exit 1
	}
	# The image has data after the gzip stream, so gzip ends with status 2.
	gzip -dc "$cache/$image" >"$work/base.img" 2>/dev/null || [ $? -eq 2 ]
	qemu-img create -q -f qcow2 -b "$work/base.img" -F raw "$work/disk.qcow2" 512M

	# A new OpenWrt lets root log in without a password on its LAN.
	cat >"$work/ssh" <<-EOT
		#!/bin/sh
		exec ssh -p $UB_OPENWRT_SSH_PORT -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \\
			-o ConnectTimeout=3 -o BatchMode=yes root@127.0.0.1 "\$@"
	EOT
	chmod +x "$work/ssh"
	export UB_OPENWRT_SSH=$work/ssh
	export UB_OPENWRT_ADDR=127.0.0.1:$UB_OPENWRT_AGENT_PORT

	echo "openwrt-vm: install the packages"
	boot off
	"$UB_OPENWRT_SSH" 'uci set network.lan.gateway=192.168.1.2; uci add_list network.lan.dns=192.168.1.3; uci commit network; /etc/init.d/network restart >/dev/null 2>&1 </dev/null &'
	sleep 5
	wait_ssh
	"$UB_OPENWRT_SSH" "apk update >/dev/null && apk add $packages >/dev/null"
	shutdown_vm
	echo "openwrt-vm: boot without network access"
	boot on
	# shellcheck disable=SC2016 # the VM expands it
	"$UB_OPENWRT_SSH" 'for i in $(seq 30); do [ -d /sys/class/ieee80211/phy1 ] && exit 0; sleep 1; done; echo "no simulated radios" >&2; exit 1'
	"$UB_OPENWRT_SSH" 'grep -q wifi-device /etc/config/wireless 2>/dev/null || wifi config'
fi
: "${UB_OPENWRT_ADDR:?set UB_OPENWRT_ADDR together with UB_OPENWRT_SSH}"

echo "openwrt-vm: install the agent"
(cd "$root" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o "$work/agent" ./cmd/unibridge-agent)
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -days 2 -nodes -subj /CN=unibridge-agent \
	-addext "subjectAltName=IP:127.0.0.1,IP:192.168.1.1" -keyout "$work/key.pem" -out "$work/cert.pem" 2>/dev/null
openssl rand -hex 32 >"$work/token"

vm '[ ! -x /etc/init.d/unibridge-agent ] || /etc/init.d/unibridge-agent stop; mkdir -p /etc/unibridge-agent && chmod 700 /etc/unibridge-agent'
vm 'cat > /usr/sbin/unibridge-agent && chmod 755 /usr/sbin/unibridge-agent' <"$work/agent"
vm 'cat > /etc/init.d/unibridge-agent && chmod 755 /etc/init.d/unibridge-agent' <"$root/deploy/openwrt/unibridge-agent.init"
vm 'cat > /etc/config/unibridge-agent' <"$root/deploy/openwrt/unibridge-agent.config"
for file in token cert.pem key.pem; do
	vm "umask 077; cat > /etc/unibridge-agent/$file" <"$work/$file"
done
vm 'uci set unibridge-agent.main.enabled=1; uci commit unibridge-agent; /etc/init.d/unibridge-agent enable; /etc/init.d/unibridge-agent start'

export UB_OPENWRT_TOKEN UB_OPENWRT_URL=https://$UB_OPENWRT_ADDR UB_OPENWRT_CA=$work/cert.pem
UB_OPENWRT_TOKEN=$(cat "$work/token")

if [ "${UB_OPENWRT_E2E:-0}" != 1 ]; then
	echo "openwrt-vm: test"
	cd "$root"
	go test -count=1 -tags openwrtvm -run '^TestVM$' -v -timeout 15m ./internal/driver/openwrt/
	exit
fi

echo "openwrt-vm: test with a dev controller"
# VLAN 1 is lan and VLAN 20 is iot. The radios are 2.4 GHz and 5 GHz, without WLANs.
vm 'cat >/tmp/setup.sh' <<'EOT'
cat >/etc/config/wireless <<'X'
config wifi-device 'radio0'
	option type 'mac80211'
	option path 'virtual/mac80211_hwsim/hwsim0'
	option band '2g'
	option channel '1'
	option htmode 'HE20'
	option country 'US'

config wifi-device 'radio1'
	option type 'mac80211'
	option path 'virtual/mac80211_hwsim/hwsim1'
	option band '5g'
	option channel '36'
	option htmode 'HE80'
	option country 'US'
X
uci -q batch <<'X'
set network.v1=bridge-vlan
set network.v1.device=br-lan
set network.v1.vlan=1
add_list network.v1.ports=eth0:u*
set network.v20=bridge-vlan
set network.v20.device=br-lan
set network.v20.vlan=20
add_list network.v20.ports=eth0:t
set network.lan.device=br-lan.1
set network.iot=interface
set network.iot.device=br-lan.20
set network.iot.proto=none
set unibridge-agent.main.networks=0=lan,20=iot
set unibridge-agent.main.mgmt_wlan=none
commit network
commit unibridge-agent
X
ubus call network reload
sleep 5
/etc/init.d/unibridge-agent restart
EOT
vm 'sh /tmp/setup.sh </dev/null >/tmp/setup.log 2>&1 &'
sleep 8
wait_ssh

E2E_AP=1 E2E_AP_URL=$UB_OPENWRT_URL E2E_AP_TOKEN=$UB_OPENWRT_TOKEN E2E_AP_CA=$UB_OPENWRT_CA E2E_AP_CHECK="$root/scripts/openwrt-vm.sh check" \
	"$root/scripts/e2e.sh"

if vm 'uci -X show wireless' | grep -F "='e2e-"; then
	echo "openwrt-vm: a deleted WLAN is still there" >&2
	exit 1
fi
echo "openwrt-vm: PASS"
