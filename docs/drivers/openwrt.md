# Driver: openwrt

Driver for the Wi-Fi of an OpenWrt access point. It runs on the device and uses the programs `uci`, `ubus`, `iw` and
`hostapd`. UniFi sets the WLANs and the radios, and unibridge writes them into `/etc/config/wireless`.

> **Nobody has tested this driver on a real access point.** The tests use an OpenWrt virtual machine with simulated
> radios. Before you use it, keep a second way into the device (a cable on a LAN port), and save a backup of
> `/etc/config/wireless`.

| Tested | Result |
| --- | --- |
| OpenWrt 25.12.7, x86-64 virtual machine with simulated radios (`mac80211_hwsim`) | works |
| Real access points, other CPUs, real radios and real radar checks (DFS) | **not tested** |
| OpenWrt 24.10 and older | **not tested**, the Wi-Fi scripts are not the same |

## Requirements

- OpenWrt with `/etc/config/wireless` (run `wifi config` if the file is not there) and `wpad` or `hostapd`.
  `wpad-basic-mbedtls` of the default image can do WPA3. The driver asks hostapd and offers no WPA3 without it.
- The small binary `unibridge-agent`. It has the drivers `openwrt` and `linux-bridge` and nothing else: no database, no
  web interface and no connection to a controller.
- Space for the binary: 10 to 12 MB. Memory: about 18 MB (measured on x86-64 with 4 WLANs). On a device with 8 or
  16 MB of flash it usually does not fit. How much the file system of OpenWrt compresses it is not measured.
- unibridge on another computer, with a `remote` target.

## Install

### 1. Choose the archive

```sh
. /etc/openwrt_release; echo "$DISTRIB_ARCH"   # on the device
```

| `DISTRIB_ARCH` | Archive | Binary |
| --- | --- | --- |
| `x86_64` | `linux_amd64` | 10.9 MB |
| `i386_pentium4` | `linux_386` | 10.5 MB |
| `aarch64_*` | `linux_arm64` | 10.2 MB |
| `arm_*` (32 bit, all) | `linux_armv5` | 10.6 MB |
| `mips_*` (ath79 and others) | `linux_mips_softfloat` | 12.0 MB |
| `mipsel_*` (ramips and others) | `linux_mipsle_softfloat` | 12.0 MB |

There is no build for MIPS64, PowerPC and RISC-V.
The files are `unibridge-agent_<version>_<archive>.tar.gz` on the release page, about 4 MB. From a checkout,
`mise run build:agent` puts the binaries into `dist/agent/`.

### 2. Make the token and the certificate

Do this on your computer, in the directory with the archive. `192.168.1.1` is the address of the access point.

```sh
openssl rand -hex 32 > token
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -days 825 -nodes -subj /CN=unibridge-agent \
  -addext "subjectAltName=IP:192.168.1.1" -keyout key.pem -out cert.pem
```

The certificate is its own CA. unibridge gets `cert.pem` as `ca_file`. Make a new one before it expires.

### 3. Copy the files

`scp -O` is necessary: the SSH server of OpenWrt has no SFTP.

```sh
cd unibridge-agent_*_linux_*/            # the unpacked archive
ssh root@192.168.1.1 'mkdir -p /etc/unibridge-agent && chmod 700 /etc/unibridge-agent'
scp -O unibridge-agent root@192.168.1.1:/usr/sbin/unibridge-agent
scp -O deploy/openwrt/unibridge-agent.init root@192.168.1.1:/etc/init.d/unibridge-agent
scp -O deploy/openwrt/unibridge-agent.config root@192.168.1.1:/etc/config/unibridge-agent
scp -O ../token ../cert.pem ../key.pem root@192.168.1.1:/etc/unibridge-agent/
ssh root@192.168.1.1 'chmod 600 /etc/unibridge-agent/*; chmod 755 /usr/sbin/unibridge-agent /etc/init.d/unibridge-agent'
```

### 4. Set the options and start

Change `/etc/config/unibridge-agent` on the device (see [Options](#options)). Then:

```sh
uci set unibridge-agent.main.enabled=1
uci commit unibridge-agent
/etc/init.d/unibridge-agent enable
/etc/init.d/unibridge-agent restart
logread -e unibridge-agent
```

The `lan` zone of the OpenWrt firewall accepts the connection. When unibridge is in another zone, open the port.

To keep the settings in a firmware upgrade, add `/etc/unibridge-agent/` to `/etc/sysupgrade.conf`. Install the binary
and the init script again after the upgrade.

### 5. Add the target in unibridge

```yaml
targets:
  - name: hall-ap
    driver: remote
    address: https://192.168.1.1:9443
    credentials:
      password_env: HALL_AP_TOKEN
    options:
      ca_file: /etc/unibridge/hall-ap-cert.pem
    units:
      - model: UAL6        # UniFi U6 Lite
```

## Options

In `/etc/config/unibridge-agent`, section `main`:

| Option | Default | Meaning |
| --- | --- | --- |
| `enabled` | `0` | `1` starts the agent. |
| `listen` | `192.168.1.1:9443` | Address and port of the agent. |
| `token_file` | `/etc/unibridge-agent/token` | The bearer token. |
| `tls_cert`, `tls_key` | set in the example | TLS. Do not remove them, see [Security](#security). |
| `networks` | `0=lan` | The OpenWrt interface of each VLAN, see [Networks and VLANs](#networks-and-vlans). |
| `radios` | all, sorted by name | The `wifi-device` sections in the order of the radio numbers: `radio0,radio1`. |
| `mgmt_wlan` | not set | See [Management path](#management-path). Set it to `none` for an access point with a cable. |
| `log_level` | `info` | `debug`, `info`, `warn` or `error`. |

`networks`, `radios` and `mgmt_wlan` are driver options. Without the init script, give them as
`--option NAME=VALUE` to `unibridge-agent driver serve --driver openwrt`. The full `unibridge` binary has the driver too.

## Networks and VLANs

A WLAN of UniFi has a VLAN, or none. The driver puts the WLAN into the OpenWrt interface that `networks` names for that
VLAN. It does not write `/etc/config/network`: make the VLANs and the interfaces first. The driver offers only the VLANs
in `networks`, and it refuses another one.

Example with the uplink `lan1`, the untagged network and VLAN 20 (`option networks '0=lan,20=iot'`):

```
config device
	option name 'br-lan'
	option type 'bridge'
	list ports 'lan1'

config bridge-vlan
	option device 'br-lan'
	option vlan '1'
	list ports 'lan1:u*'

config bridge-vlan
	option device 'br-lan'
	option vlan '20'
	list ports 'lan1:t'

config interface 'lan'
	option device 'br-lan.1'
	option proto 'dhcp'

config interface 'iot'
	option device 'br-lan.20'
	option proto 'none'
```

`proto none` gives the access point no address in that network. netifd adds the Wi-Fi interface to the bridge with the
VLAN of its interface as the untagged one.

## Radios

The radio number in unibridge is the position in `radios`, from 1.

| UniFi | `/etc/config/wireless` |
| --- | --- |
| Radio on or off | `disabled` |
| Channel | `channel`. Automatic is `auto`. |
| Width | `htmode`. The generation stays: `HT`, `VHT`, `HE` or `EHT`. A radio without `htmode` can do 20 MHz only. |
| TX power | `txpower` in dBm. Automatic removes the option. The range is 1 dBm to the highest value that `iw phy` reports for the band. |
| Country | `country` of **all** `wifi-device` sections. When they are not the same, unibridge reads no country. |

- Set the correct country. It decides which channels and which power are legal. A channel that the country does not
  allow does not start, and the old settings come back.
- The driver does not change a `channels` list. With channel `auto`, hostapd chooses from that list.
- The widths are those of `/etc/board.json` for the generation that the radio uses. Without them: 20 and 40 MHz, and
  80 MHz for VHT, HE and EHT on 5 and 6 GHz.
- A change of a radio setting stops and starts all WLANs of that radio, also the ones that are not from unibridge.

## WLANs

| UniFi security | `encryption` |
| --- | --- |
| Open | `none` |
| WPA2 | `psk2+ccmp` |
| WPA2/WPA3 | `sae-mixed` |
| WPA3 | `sae` |

The driver writes no other value: netifd makes an **open** network from a value that it does not know.

Each WLAN on each radio is one `wifi-iface` section with the name `ub_<id>_<radio>`, for example `ub_w1_radio0`. A UCI
name can have only letters, digits and `_`, so in the id `Z` is written as `ZZ`, `_` as `Z0` and `-` as `Z1`. An id
has 1 to 32 letters, digits, `_` or `-`. Other parts: hidden SSID (`hidden`), client isolation (`isolate`). A radio
can have 8 WLANs of unibridge. Some hardware can run fewer, see [Apply and rollback](#apply-and-rollback).

## Owner of the config

| Owner | Settings |
| --- | --- |
| unibridge | The sections `ub_*`. On the radios: `disabled`, `channel`, `htmode`, `txpower`, `country` |
| You | All other sections and options, `/etc/config/network`, the firewall |

- **Do not edit the `ub_*` sections.** unibridge writes the full section: an option that you add goes away with the next
  apply, and the plan shows the WLAN as changed.
- Your own WLANs are never changed. One that is not disabled is in the status of unibridge without an
  id and without clients, also when its radio is off.
- A WLAN of your own with the **same SSID** as one of UniFi is a second access point with that name. Clients can
  connect to each of them. Disable or delete yours. The default WLAN `OpenWrt` of a new device has no key: disable or delete it.
- `uci commit` writes the file `/etc/config/wireless` again **without its comments**. Keep your notes in another place.
- A radio that you remove from the option `radios` keeps its `ub_*` sections, and its WLANs stay on the air as they are.
  unibridge does not see them any more, and the agent logs a warning at its start. Delete these sections yourself.
- UCI keeps the config, so a reboot, a restart of the agent and `wifi reload` lose nothing. There is no state file.

## Management path

A change of the Wi-Fi can cut the way to the device. The safety gate holds such a change until you approve it. Only you
know whether that way goes over the Wi-Fi:

| `mgmt_wlan` | Changes that are held |
| --- | --- |
| `none` | No WLAN of this device carries management traffic: it is managed over a cable. The usual access point. |
| `SSID1,SSID2` | The delete of such a WLAN, each change of a WLAN on a radio that carries one, all settings of these radios, and the country. |
| no option | Not known: each delete and change of a WLAN, each radio setting and the country. The agent logs a warning. |

A change of **another** WLAN on the same radio counts too: hostapd runs all WLANs of a radio, so a WLAN that does not
start can stop the others, and the driver does not put a changed WLAN back.

**Change `mgmt_wlan` after you rename such a WLAN in UniFi.** When an SSID of the list is not on an enabled WLAN of a
radio that is on, the way is not known: the rules of "no option" are valid, and the agent logs a warning. A WLAN that
gets an SSID of the list is held too, because clients can move to it. The driver reads this from the config: a radio that
is on but does not start still counts.

In all three cases, a radio with an enabled `sta`, `mesh` or `adhoc` section (the uplink of a repeater or mesh node) has
management traffic: its settings, each new or changed WLAN on it, and the country are held.

On other radios a new WLAN is not held: when it stops the other WLANs of its radio, the driver removes it again.

## Apply and rollback

1. When another program has changes of the Wi-Fi config that are not saved (`/tmp/.uci/wireless`, for example `uci set`
   without `uci commit`), the driver refuses the plan and the apply. Save or revert these changes. The driver does not
   see changes that LuCI has not applied yet: apply or revert them before you approve a plan.
   `ubus call network reload` in step 4 also activates changes that you saved in `/etc/config/network` but did not
   activate yet. Do that yourself before you approve a plan or change a WLAN in UniFi.
2. When the config changed after the plan was made, the apply writes nothing.
3. It stages the changes in a private directory, reads them back, and commits only when they are exactly right. The
   keys go to `uci` through standard input, never as arguments.
4. It runs `ubus call network reload` and waits up to 40 seconds for the radios. This takes some seconds. The work
   finishes also when the reload cuts the connection to unibridge.
5. **A radio that does not start** after a change of its settings or of the country gets the old settings back, and the
   change gets an error. When the old country comes back, all radios that this apply changed get their old settings.
   This is true also when the radio is not in the option `radios`, because the country is written to all radios. A
   change of a WLAN is not rolled back: the old WLAN can be open when UniFi says otherwise.
6. **A new WLAN that stops the other WLANs of its radio** (for example, the hardware cannot run so many) is removed, and
   the change gets an error.
7. **A WLAN that runs without a key** although it needs one is disabled at once. When that fails, the driver
   tries again until the time of the apply (50 seconds) is over. The change gets an error that says whether the WLAN
   stopped.

The corrections in 5, 6 and 7 write the config again. This saves also the changes of another program that appear during
the apply. So do not change the Wi-Fi config of the device while an apply runs.

A stop or restart of the agent waits for the end of an apply, 65 seconds or less. A loss of power during an apply can
leave a radio with settings that do not work: then the next config push or a change on the device must correct it.

On a DFS channel the radio listens for radar for one minute or more before it sends. The apply does not wait for that:
it reports success while hostapd checks.

## Facets and capabilities

The driver has the facet wireless only, with one unit (index 1). Capabilities: VLAN, hidden SSID, client isolation,
channel, width, TX power, radio on/off, country, client counters, and WPA3 when hostapd has SAE. The MAC of the device
is the MAC of the first radio, else of `br-lan`. Set `mac` of the unit in unibridge when this changes.

The status has the channel, width, TX power, noise and airtime use of each radio, the counters of each WLAN and, for
each client of a unibridge WLAN, signal, rates, counters and connection time.

## Switch ports

The driver does not manage Ethernet ports. For the switch ports of the same device, run a second agent with the driver
[`linux-bridge`](linux-bridge.md) on another port, and add a second target in unibridge. The init script runs the
driver `openwrt` only, so make a second one, for example `/etc/init.d/unibridge-switch` (mode 755):

```sh
#!/bin/sh /etc/rc.common

USE_PROCD=1
START=95

start_service() {
	procd_open_instance
	procd_set_param command /usr/sbin/unibridge-agent driver serve --driver linux-bridge --address br-lan \
		--option ports=lan1,lan2,lan3,lan4 --option mgmt_interface=br-lan.1 --protected 1 \
		--listen 192.168.1.1:9444 --token-file /etc/unibridge-agent/token \
		--tls-cert /etc/unibridge-agent/cert.pem --tls-key /etc/unibridge-agent/key.pem
	procd_set_param respawn 3600 5 0
	procd_set_param stderr 1
	procd_close_instance
}
```

Read [linux-bridge.md](linux-bridge.md) before you use it: ports, protected port, reboot. The two drivers together on
one device are **not tested**.

## Security

- **The keys are in clear text** in `/etc/config/wireless`, as OpenWrt stores them. While netifd sets up a radio, it
  also gives the keys as arguments to its scripts, so each process on the device can see them then.
- The token gives full control over the Wi-Fi of the device. Keep the file at mode 0600.
- A plan from the agent carries the keys. **Use TLS.** Without it, the token and the keys go over the network in clear
  text, and the agent logs a warning.
- The agent runs as root. It puts no key and no token into its arguments, its log or its errors.
- Listen only on the management network.

## Limits

- Access point WLANs only. Station, mesh, repeater (WDS), 802.11r, rate limits, MAC filters and Wi-Fi 7 multi-link are
  not managed.
- WPA2/WPA3 Enterprise is not supported.
- When a radio has no hardware (for example a USB stick that is gone), each plan fails with an error.

## Remove

```sh
/etc/init.d/unibridge-agent stop
/etc/init.d/unibridge-agent disable
for s in $(uci -q show wireless | sed -n 's/^wireless\.\(ub_[A-Za-z0-9_]*\)=wifi-iface$/\1/p'); do
  uci delete "wireless.$s"
done
uci commit wireless
wifi reload
rm /usr/sbin/unibridge-agent /etc/init.d/unibridge-agent /etc/config/unibridge-agent
rm -r /etc/unibridge-agent
```

The radio settings (channel, width, power, country) stay as they are.

## Tests

- `go test ./internal/driver/openwrt/` runs the driver against a fake OpenWrt, with outputs recorded from OpenWrt 25.12.7.
- `mise run test:openwrt` starts an OpenWrt virtual machine with QEMU (user-mode network, ports on 127.0.0.1), installs
  the agent with its init script and checks it through the `remote` driver, with a Wi-Fi client on the second simulated
  radio. It takes some minutes, needs `qemu-system-x86_64`, `openssl` and `ssh`, and does not run in CI.
- `mise run e2e:openwrt` uses the same virtual machine as the access point of a dev UniFi controller
  (`docs/dev-controller.md`): changes of WLANs in the controller go through unibridge and the agent to OpenWrt.
