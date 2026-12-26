# Driver: linux-bridge

Driver for a Linux switch: one VLAN-aware bridge, with software ports (veth, TAP, ordinary network cards) or with the
hardware ports of a switch chip (DSA). It uses netlink
([`github.com/vishvananda/netlink`](https://github.com/vishvananda/netlink)) and the ethtool ioctl, not the output of
`ip` and `bridge`.

> **Nobody has tested this driver on real switch hardware.** The tests use a real kernel bridge with veth ports in a
> network namespace. The parts for DSA come from the kernel documentation and source. Before you use it on a switch, keep a
> second way into the device (serial console, or a port that is not in the bridge), and check each change with `bridge vlan show`.

| Tested | Result |
| --- | --- |
| Linux 7.3 (Fedora 44, amd64), kernel bridge with veth ports | works |
| Ubuntu 24.04 kernel (amd64 and arm64, in CI), kernel bridge with veth ports | works |
| Switch chips with DSA or switchdev, OpenWrt | **not tested** |

## Requirements

- The bridge exists and has `vlan_filtering 1`, with the protocol 802.1Q. The driver never turns the filtering on, because
  that changes all ports, also the protected ones. Old OpenWrt targets with `swconfig` do not work.
- Linux only, with the capability `CAP_NET_ADMIN`. `Open` fails without it. There is no user name and no password.
- unibridge or `unibridge driver serve` runs on the device itself, in the network namespace of the bridge.
- A CPU that the `unibridge` binary supports: amd64, arm64 or 32-bit arm. The binary is about 18 MB. It does not build for MIPS, because
  the SQLite library does not support it.

## Options

`address` is the name of the bridge interface. An unknown option is an error.

| Option | Default | Meaning |
| --- | --- | --- |
| `ports` | none, required | Interface names in the order of the port numbers: `lan1,lan2,lan3`. The first is port 1. When it is missing, the error lists the members of the bridge. |
| `mgmt_interface` | none | The interface that has the management address: the bridge (`br0`) or a VLAN interface on it (`br0.99`). See [Management VLAN](#management-vlan). |
| `state_file` | none | Absolute path of the file that keeps the changes for the next boot. See [Reboot](#reboot-and-owner-of-the-config). |
| `dsa_counters` | `false` | Set `true` when the kernel driver of the switch chip has hardware counters. See [Counters](#counters). |

The driver does not number ports by itself: a new interface would move the numbers, and then a protected port number would
name another port. For the same reason, do not change the order of `ports` later without a check of `protected`.

A member of the bridge that is not in `ports` (for example a Wi-Fi interface) is not reported and never changed.

### On the device (remote driver)

```sh
export DRIVER_TOKEN=...   # a long random value
unibridge driver serve --driver linux-bridge --address br-lan \
  --option ports=lan1,lan2,lan3,lan4 --option mgmt_interface=br-lan.99 \
  --option state_file=/etc/unibridge/br-lan.json \
  --protected 1 \
  --listen 0.0.0.0:9443 --token-env DRIVER_TOKEN --tls-cert cert.pem --tls-key key.pem
```

```yaml
targets:
  - name: hall-sw
    driver: remote
    address: https://10.0.99.12:9443
    credentials:
      password_env: HALL_SW_TOKEN
    options:
      ca_file: /etc/unibridge/hall-sw-ca.pem
    units:
      - model: US8
        ports: { uplink: 1, protected: [1] }
```

Set the protected ports in both places. unibridge does not send them to the server, and the driver can refuse only the
ports that it knows.

### In the same process

```yaml
targets:
  - name: host-sw
    driver: linux-bridge
    address: br0
    options:
      ports: "eth1,eth2,eth3,eth4"
      mgmt_interface: br0
      state_file: /var/lib/unibridge/br0.json
    units:
      - model: US8
        ports: { uplink: 1, protected: [1] }
```

The systemd unit of the Debian package has no `CAP_NET_ADMIN`. Add it with `systemctl edit unibridge`:

```ini
[Service]
AmbientCapabilities=CAP_NET_ADMIN
```

A container needs the host network and `--cap-add NET_ADMIN`. The user in the container must get the capability too.

## Facets and capabilities

| Capability | Value | Note |
| --- | --- | --- |
| `vlan_8021q`, `pvid`, `port_enable`, `port_no_vlan`, `port_tagged_only` | true | |
| `vlan_max`, `vlan_id_max` | 4094 | The limit of the kernel. A switch chip can have a smaller table. Then the kernel refuses the write, and the change gets that error. |
| `byte_counters` | true, or false with DSA | See [Counters](#counters) |
| `port_speed` | false | The driver reads the speed and does not set it |
| `mirror`, `lag_static`, `lacp`, `fdb`, `igmp_global`, `port_names`, `mgmt_vlan` | false | Not in this version. A bond that exists already can be one port of the bridge. |

The driver has the system facet only to report the management VLAN. NTP, timezone and syslog settings from UniFi are accepted
and do nothing, the same as for a target without a system facet. A push that moves the management VLAN is refused. UniFi can say
1 (its default) or the VLAN that the device uses now.

| UniFi / neutral model | Kernel |
| --- | --- |
| Port untagged or tagged in a VLAN | VLAN entry of the port, with or without the flag `untagged` |
| `pvid` | The flag `pvid` of one VLAN entry. The port must carry that VLAN. |
| Native network "none" (only tagged VLANs) | No entry has the flag `pvid`, so the kernel drops untagged frames |
| All VLANs blocked (`no_vlan`) | The port has no VLAN entry, so the kernel drops all frames of the port |
| `status` (port enable) | Interface up or down |
| Link, speed, duplex | Carrier, ethtool link settings. A driver without link settings gives speed 0. |
| VLAN exists | At least one port in `ports` carries it |

A VLAN is not an object in a Linux bridge. So a new UniFi network that no writable port carries makes no change. A removed network
leaves the ports that unibridge manages. A protected port, or a port that is not in the UniFi port map, keeps the VLAN, and the push has
no error for it. Change that port by hand if it must lose the VLAN.

A port of a refused LAG or mirror session keeps its VLANs too, also a removed one. Then the removal gets an error, and each
later push gets it again and waits for approval (`vlan-removal`). Remove the LAG or the mirror session in UniFi to end this.
A push does not enable such a port when it is disabled.

An apply writes only to a port that a change in the plan names, and a restore after a reboot only to a port in the state file. The driver writes
the new VLAN before it removes the old one, disables ports first and enables ports last. After the writes it reads the bridge again: a
change that is not in effect gets an error.

## Management VLAN

A wrong VLAN change can cut the way to the device. The safety gate holds each change of the management VLAN, but only the owner of
the device knows which interface carries the management traffic. Set `mgmt_interface`, and the driver reads the VLAN of that interface from the
kernel before each plan:

- the bridge itself: the PVID in the entries of the bridge (`bridge vlan show dev br0`);
- a VLAN interface on the bridge: its VLAN id.

Without the option the VLAN is unknown, so the gate holds **every** PVID and VLAN membership change for approval.
The driver does not guess. It never changes the entries of the bridge interface itself.

Always protect the port to the controller (`uplink`, `protected`).

## Reboot and owner of the config

The kernel forgets the VLANs at a reboot. The boot config of the system (UCI on OpenWrt, systemd-networkd, ifupdown) then makes the
bridge again with its own values. The driver does not write that config: each system has another format, and a second writer could break it.

| Owner | Settings |
| --- | --- |
| Boot config of the system | The bridge, its members, VLAN filtering, the entries of the bridge itself, VLAN interfaces, protected ports, members that are not in `ports` |
| unibridge | VLANs, PVID and enable of the ports in `ports` that are not protected |

- **With `state_file`**, the driver saves the VLANs and the enable of a port when UniFi asked for them and the port has them: after an apply,
  or when a push needs no change on that port. When it starts and sees that the kernel has a new boot or that the bridge was made again, it
  writes the saved settings to these ports. This does not wait for a new approval: the port had these settings before, and UniFi wanted
  them. A restart of the process alone writes nothing, unless an earlier restore failed for a port: then the next start writes all saved
  settings again. A port that is not in the newest UniFi config is not in the file. Before Linux 5.14, the driver cannot see
  that a container with the bridge was started again without a reboot of the host.
- **Without `state_file`**, the changes are lost at a reboot, and the controller does not know it: it sends the config again only
  with the next change. The driver logs a warning at start.

Notes:

- Start the driver after the network is ready. If the system sets the ports again later (for example `/etc/init.d/network reload`), the saved state is
  not written again until the bridge is made again and the driver restarts, or until the next push.
- When you change these ports in the boot config, stop the driver first, then delete the state file. Then the boot config wins at the next start.
  A driver that runs writes the file again with the next push.
- On OpenWrt, add the file to `/etc/sysupgrade.conf` to keep it in a firmware upgrade.

Example for OpenWrt (`/etc/config/network`): UCI makes the bridge, the uplink `lan1` and the management VLAN 99.

```
config device
	option name 'br-lan'
	option type 'bridge'
	option vlan_filtering '1'
	list ports 'lan1'
	list ports 'lan2'
	list ports 'lan3'
	list ports 'lan4'

config bridge-vlan
	option device 'br-lan'
	option vlan '1'
	list ports 'lan1:u*'
	list ports 'lan2:u*'
	list ports 'lan3:u*'
	list ports 'lan4:u*'

config bridge-vlan
	option device 'br-lan'
	option vlan '99'
	list ports 'lan1:t'
```

## Counters

Packets, bytes and errors come from the interface statistics of the kernel. For a DSA port they can be wrong: the switch chip forwards most
frames without the CPU, and the kernel counts these frames only if the kernel driver of the chip has hardware counters
(`get_stats64`). A program cannot see if it has them. So when a listed port is a DSA port, the driver reports `byte_counters: false` and 0 for
all counters of that port. To check your switch, send traffic between two ports and look at `ip -s link show lan2`. If the
numbers follow the traffic, set `dsa_counters: "true"`. The driver does not see that a bond has DSA ports below it, so check the counters of
such a port in the same way.

## Identity

The MAC of the target is the permanent MAC of port 1. A port without one (for example veth) gives the MAC of the bridge, and that MAC can change
when a member joins the bridge, unless the boot config sets it. A new MAC makes a new device in UniFi. In that case, and when two targets share the MAC of port 1, set
`mac` of the unit in the unibridge config.

## Limits

- Each port in `ports` must exist. When one goes away (for example the TAP port of a stopped VM), the unit becomes unhealthy and gets no
  config until the port is back or is removed from `ports`.
- Not supported: 802.1ad (QinQ) bridges, VLAN tunnels, MSTP, VLAN options per port. The driver does not change them.
- `disabled` in UniFi sets the interface down. A program such as `netifd` or NetworkManager can set it up again.
- Changes that another program makes are visible after the next poll. The driver does not change them back.

## Recovery

The driver never changes the protected ports. If a change cuts the management path, connect to a protected port or to the console. A reboot
**without** the state file restores the boot config: stop the driver first, then delete the file.

## Tests

- `go test ./internal/driver/linuxbridge/...` runs the driver against a fake kernel, and against a real kernel bridge with veth ports.
  The second part starts a child process in a new user and network namespace, so it needs no root and never touches the
  network of the host. It needs `ip` and `bridge` (iproute2) and unprivileged user namespaces. If they are missing, these tests are skipped;
  `UB_REQUIRE_NETNS=1` makes that an error (CI sets it).
- The engine tests in `internal/core` run with this driver behind `driver: remote` on the same kind of bridge.
- There is no `hardware` test, because no switch was available.
