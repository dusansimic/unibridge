# Driver: tplink-ess

Driver for the TP-Link TL-SG108E V6 (Easy Smart switch). It uses
[`github.com/davidlukac/escp-go`](https://github.com/davidlukac/escp-go) (v0.11.0), which speaks
ESCP, the UDP management protocol of the switch.

Tested firmware: `1.0.0 Build 20230218` and `1.0.0 Build 20250710` (the owner's unit: hardware V6.0,
`1.0.0 Build 20250710 Rel.71093`). Older firmware is not supported. The driver refuses to write on a
firmware build that escp-go did not verify (see `allow_unverified_firmware`).

## Facets

| Facet | Supported | Note |
| --- | --- | --- |
| switch | yes | VLAN, PVID, port enable, speed and duplex, mirror, static LAG |
| system | no | The switch has no management VLAN and no NTP, syslog or timezone settings that unibridge can push. `Describe` does not list `FACET_SYSTEM`. |

## Capabilities (as reported by the driver)

| Capability | Value | Source |
| --- | --- | --- |
| `vlan_8021q` | true | 802.1Q mode |
| `vlan_max` | 32 | Read from the switch (ESCP TLV 802.1Q max). The table counts VLAN 1. If the switch does not report it, the driver uses 32. |
| `vlan_id_max` | 4094 | IEEE range, checked by escp-go |
| `pvid`, `port_enable`, `port_speed` | true | |
| `mirror` | true | One mirror group, one destination port |
| `lag_static` | true | 2 groups: group 1 takes ports 1-4, group 2 takes ports 5-8. 2 to 4 ports each. |
| `lacp` | false | The switch has static LAG only |
| `igmp_global` | false | escp-go can set IGMP snooping, but `SwitchConfig` has no field for it |
| `fdb` | false | ESCP has no address table read |
| `byte_counters` | false | The switch counts packets only. The driver reports 0 bytes. |
| `mgmt_vlan` | false | No management VLAN on this switch |
| `port_names` | false | Port names are stored in the bridge only |
| `port_no_vlan` | false | See [Port in no VLAN](#port-in-no-vlan) |

Counters: `rx_packets`/`tx_packets` are the "good" frame counters. Bad frames go to `rx_errors`/`tx_errors`.
The counters are 32 bit and wrap. Ports: 8, media `GE`, speeds 10, 100, 1000 Mbps.

## Options

Set in the target `options` map. Credentials come from the target `credentials`
(`username`, `password`). Both are required.

| Option | Default | Meaning |
| --- | --- | --- |
| `timeout` | `3s` | Wait per ESCP attempt (Go duration, at most 30s) |
| `retries` | `2` | Extra attempts per request (0 to 10) |
| `mac` | none | Pin the switch MAC. A device with another MAC is never written. With `mac` set, `address` may be empty and the switch is found by discovery. |
| `broadcast_addr` | `255.255.255.255` | Where discovery probes go, in addition to the switch address. Set it to the subnet broadcast address on a host with several networks. |
| `allow_unverified_firmware` | `false` | Allow writes on a firmware build that escp-go did not verify |
| `switch_port`, `host_port` | 29808, 29809 | UDP ports. For tests with a fake switch only. |

There is no `interface` or `local_addr` option: escp-go binds `0.0.0.0:29809` and cannot bind to one
interface. The switch must be reachable from the host network. In a container use host networking
(or a macvlan network), because the switch replies by broadcast.

`address` is the IPv4 address of the switch (or a host name that resolves to one).

Example (config file; unibridge imports it at the first start, see [deploy.md](../deploy.md#targets)):

```yaml
targets:
  - name: office-sw
    driver: tplink-ess
    address: 10.0.99.11
    credentials:
      username_env: OFFICE_SW_USER
      password_env: OFFICE_SW_PASS
    options:
      mac: "aa:bb:cc:dd:ee:ff"
    units:
      - model: US8
        ports: { uplink: 1, protected: [1] }
```

## Mapping: UniFi to ESCP

| UniFi / neutral model | ESCP (escp-go) | Note |
| --- | --- | --- |
| VLAN exists (`switch.vlan.N`) | `SetDot1QVLAN` | A VLAN needs at least one member port. A VLAN with no members cannot exist on the switch, so the driver reports the create as done and writes nothing. |
| VLAN removed | `DeleteDot1QVLAN` | VLAN 1 is never deleted. A VLAN that loses its last member is deleted. |
| Port untagged / tagged in VLAN | `SetDot1QVLAN` (whole VLAN row) | ESCP replaces the full member list of a VLAN. The driver reads the table, changes the ports in the plan and writes each changed VLAN once. |
| "Allow All" (`tag_all`) | tagged in every VLAN | The driver expands it when it plans. |
| `pvid` | `SetPVIDs` | The VLAN must exist, so VLANs are created first. |
| `status` (port enable) | `SetPort` | Flow control stays as it is, unless the new speed does not allow it. |
| `autoneg`, `speed`, `duplex` | `SetPort` speed | 0 = `auto`. 10 and 100 Mbps: half or full. 1000 Mbps: full only. |
| `mirror_port` | `SetPortMirror` | Sources are mirrored in both directions. |
| `lag` | `SetLAG` | Static LAG. The switch refuses members that differ in speed, flow control or enable state. The error text names the reason. |
| `name` | not written | Stored in the bridge only. |
| Management VLAN | not supported | |

### 802.1Q mode

The switch runs in one VLAN mode at a time (MTU VLAN, port-based VLAN or 802.1Q). The driver needs 802.1Q.
When the switch is in another mode, the plan starts with one extra change: kind `SYSTEM_OTHER`, field
`vlan_mode`, new value `802.1q`, tag `vlan-mode-change`. The switch discards the settings of the old mode and
starts with VLAN 1 on all ports, untagged, PVID 1. The plan is computed against that state. Review such a
plan before approval.

### Port in no VLAN

UniFi can block all VLANs on a port. It is not known what the switch does with a port that is in no 802.1Q VLAN: the port
keeps a PVID, and the switch can put untagged frames into that VLAN. So the driver never plans such a port:

- When a push blocks all VLANs on a port, the port keeps its VLANs, and the push gets a commit error for
  `switch.port.N.vlan`. A port that is disabled is not enabled. Disable the port instead.
- A disabled port keeps its VLANs.
- The destination port of a mirror session keeps its VLANs, without a commit error. A port that was
  disabled is enabled. UniFi does not send the VLANs of such a port. It is not known if the switch still forwards the normal
  traffic of the port. If the port must not have access to a VLAN, move it to another VLAN before you make it a mirror port.
  A new mirror port that carries VLAN 1 waits for approval (`mgmt-path`).
- When a VLAN is removed, and a port has no other VLAN after that or keeps it as PVID, the switch keeps the VLAN. The
  change gets an error, now and with each later push. Each later push also waits for approval (`vlan-removal`), until
  the port is in another VLAN.

So before you delete a network in UniFi, move each port that has only this network to another one. UniFi does not send the
VLANs of a disabled port or a mirror port: make it a normal port that is enabled, move it, then change it back.

When the switch refuses a write during an apply, the driver still does the other writes. Then a port can be in no VLAN
after all. The changes that failed get an error: look at the port and apply the config again (#65).

A test on real hardware can change this (issue #13).

### Apply order

1. VLAN mode, 2. create VLANs (with members), 3. VLAN memberships, 4. PVIDs, 5. port settings, 6. mirror,
7. LAG, 8. delete VLANs. Apply reads the switch first and skips what is done already (idempotent). At the end
it reads the switch again. A change that is not in effect gets an error.

## Protected ports

`ProtectedPorts` (the `protected` list of the unit, in device port numbers) is enforced twice:

1. `ApplyPorts` never puts a protected port in a write. Changes for a protected port get the tag
   `protected-port` in the plan and an error result in Apply. The membership of a protected port stays as it
   is, so a new VLAN is not added to the uplink. Add new VLANs to the uplink by hand on the switch.
2. A write gate in escp-go (`WriteGate`) refuses any write that would change a protected port
   (`tplinkess.ErrProtectedPort`), even if driver code has a bug. The gate also refuses every write method that
   unibridge does not use, and the deletion of VLAN 1.

The ready-made `safety.PortGate()` of escp-go is not used: it refuses every port with a link, and that includes
ordinary access ports. The driver chains `safety.FirmwareGate()` (unless `allow_unverified_firmware`) and its own gate.

## Limits

- One client per switch. The switch keeps one session. Two unibridge processes (or unibridge and the vendor
  utility or a Terraform run) that talk to the same switch break each other. Inside one process escp-go refuses a
  second client (`ErrSwitchInUse`).
- ESCP is slow and has no encryption. Use it on a trusted network. A collect takes 7 requests (ports, 802.1Q
  VLANs, PVIDs, mirror, LAG, statistics) plus one key exchange per session. Use a poll of 15 s or more.
- Total VLANs: 32 (including VLAN 1). LAG: 2 groups. Mirror: 1 group.
- No byte counters, no FDB, no LACP, no STP, no PoE, no 802.1X.
- escp-go has no save command. The System page of the switch has an auto-save flag; the driver does not read or change it.

## Recovery

A wrong configuration can cut the management path. The switch has no console. Recovery is a physical factory
reset with the reset button (see the TP-Link manual for the hold time). Per the TP-Link defaults, the switch then
uses IP `192.168.0.1` and user `admin`; check the manual of your unit. Keep the uplink in `protected` so the
driver does not touch it, and do not remove the management path by hand.

## ESCP broadcast and sharing the port

The switch accepts requests on UDP 29808 and sends every reply as a broadcast to UDP 29809, whatever the source
port of the request. So every client on the host needs to receive on port 29809.

escp-go binds `0.0.0.0:29809` with `SO_REUSEADDR` and `SO_REUSEPORT` (Linux, macOS, BSD). Test result on
Linux (kernel 7.x), with two separate processes that use exactly these socket options:

| Test | Result |
| --- | --- |
| Two processes, with reuse options | Both bind. |
| Datagram to `255.255.255.255:29809` | Both processes receive it. |
| Datagram to `127.255.255.255:29809` | Both processes receive it. |
| Unicast datagram to `127.0.0.1:29809` | Only one process receives it. |
| Two processes, without reuse options | The second bind fails: `address already in use`. |

So several unibridge processes on one host can each manage a different switch: every process sees the
broadcast replies and keeps only the replies of its own switch. A process that binds the port without the reuse
options (for example the old TP-Link Easy Smart utility) blocks the others. Replies are broadcasts, so they
only reach a host in the same Layer 2 network; in a container use host networking. The result for the real
switch depends on it replying by broadcast, as documented by escp-go (captured on real hardware).
Two clients for the **same** switch do not work, because the switch has one session.

## Tests

- `go test ./internal/driver/tplinkess/` uses the fake switch `escptest` of escp-go.
- `go test -tags hardware ./internal/driver/tplinkess/` reads a real switch. Set `UB_HW_ADDR`, `UB_HW_USER` and
  `UB_HW_PASS`. The write test runs only with `UB_HW_WRITE=1` and `UB_HW_PORT=<free port>`. It sets a PVID on the
  port and restores the old state at the end.
