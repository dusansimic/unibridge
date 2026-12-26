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
| `lag_static` | true | 2 groups: group 1 takes ports 1-4, group 2 takes ports 5-8. 2 to 4 ports each. The driver chooses the group, see [LAG](#lag). |
| `lacp` | false | The switch has static LAG only |
| `igmp_global` | false | escp-go can set IGMP snooping, but `SwitchConfig` has no field for it |
| `fdb` | false | ESCP has no address table read |
| `byte_counters` | false | The switch counts packets only. The driver reports 0 bytes. |
| `mgmt_vlan` | false | No management VLAN on this switch |
| `port_names` | false | Port names are stored in the bridge only |
| `port_no_vlan` | false | See [Port in no VLAN](#port-in-no-vlan) |
| `port_tagged_only` | false | See [Port with only tagged VLANs](#port-with-only-tagged-vlans) |
| `lag_vlans` | true | See [LAG](#lag) |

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
| Port untagged / tagged in VLAN | `SetDot1QVLAN` (whole VLAN row) | ESCP replaces the full member list of a VLAN. The driver reads the table, changes the ports in the plan and writes the row again. A VLAN that gets and loses ports is written twice. |
| "Allow All" (`tag_all`) | tagged in every VLAN | The driver expands it when it plans. |
| `pvid` | `SetPVIDs` | The VLAN must exist, so VLANs are created first. |
| `status` (port enable) | `SetPort` | Flow control stays as it is, unless the new speed does not allow it. |
| `autoneg`, `speed`, `duplex` | `SetPort` speed | 0 = `auto`. 10 and 100 Mbps: half or full. 1000 Mbps: full only. |
| `mirror_port` | `SetPortMirror` | Sources are mirrored in both directions. |
| `lag` | `SetLAG` | Static LAG, see [LAG](#lag). |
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
- The destination port of a mirror session keeps its VLANs, without a commit error. UniFi
  does not send the VLANs of such a port. It is not known if the switch still forwards the normal
  traffic of the port. If the port must not have access to a VLAN, move it to another VLAN before you make it a mirror port.
  A new mirror port that carries VLAN 1 waits for approval (`mgmt-path`).
- A disabled port that becomes a mirror port stays disabled, with a commit error for `switch.port.N.status`: it can have
  VLANs that UniFi blocks. Enable it as a normal port first, then make it a mirror port.
- When a VLAN is removed, and a port has no other VLAN after that or keeps it as PVID, the switch keeps the VLAN. The
  change gets an error, now and with each later push. Each later push also waits for approval (`vlan-removal`), until
  the port is in another VLAN.

So before you delete a network in UniFi, move each port that has only this network to another one. UniFi does not send the
VLANs of a disabled port or a mirror port: make it a normal port that is enabled, move it, then change it back.

When a write fails or an apply is interrupted, no port is in no VLAN because of that (see [Apply order](#apply-order)).

A test on real hardware can change this (issue #13).

### Port with only tagged VLANs

UniFi can set the native network of a port to "none" and allow only tagged VLANs. Such a port must drop untagged frames. The
switch always has a PVID for each port. It is not known what it does with an untagged frame when the port is not in the VLAN
of its PVID: it can drop the frame, or put it into that VLAN. When the old native VLAN stays on the port as a tagged VLAN,
the port is in the VLAN of its PVID, and the driver expects that untagged frames go into it. So:

- The port gets its tagged VLANs and leaves its old native VLAN, or keeps it as a tagged VLAN. Its PVID does not change.
- The push gets a commit error for `switch.port.N.pvid`, now and with each later push. There is no error while UniFi disables
  the port.
- The other ports of the push are not affected.

To have a safe port without this error, set the native network to one that nothing else uses.

A test on real hardware can change this (issue #13). When the switch drops the frames of a port that is not in the VLAN of its
PVID, two changes are necessary together: the driver must give each such port a PVID of a VLAN that the port is not in, and the
capability `port_tagged_only` in `internal/driver/tplinkess/facet.go` becomes true. The capability alone is not sufficient,
because the PVID can be one of the tagged VLANs of the port. Then the error would go away and the frames would still get in.

### LAG

The switch has two LAG groups with fixed ports: **group 1 has ports 1-4, group 2 has ports 5-8**. The driver chooses the group
from the ports of the LAG. The number of the LAG in UniFi has no effect. The user cannot see or choose this number. Measured with
UniFi Network 11.1.61:

- UniFi uses the numbers 1 and 2. It refuses a third LAG (`api.err.TooManyAggregate`), because unibridge reports that the
  device has two.
- The first LAG gets 1, the second one gets 2, on any ports. When one is deleted, the other one keeps its number, so the only
  LAG can have the number 2. A new LAG gets the free number.
- A LAG that changes its ports can keep its number or get another one. When two LAGs move in one change, a number can go to a LAG
  on the other side of the switch.
- UniFi does not know the groups. It accepts a LAG of ports 4 and 5, and two LAGs in ports 1-4.

A LAG that no group can have is refused alone, with a commit error for `switch.port.N.lag`, now and with each later push:

- A LAG with ports in 1-4 and in 5-8, for example ports 4 and 5.
- A second LAG in the same group. The group goes to the LAG that has more ports of the LAG that the switch has now. When there
  is no difference, it goes to the one with the lower number in UniFi. So a new LAG does not remove one that works.
- A LAG that changes a protected port. It does not take the group from another LAG.

The ports of a refused LAG stay as they are (see below). So when all ports of a LAG of the switch are in the refused LAG, for
example when UniFi adds port 5 to a LAG of ports 3 and 4, the switch keeps the LAG that it has. If the driver removed it, the
two links could make a loop. The group is then not free for another LAG. A LAG of the switch that has one more port goes away, because UniFi does not have it any more.

In a plan, `lag:1` and `lag:2` are the groups of the switch. A higher number is a LAG that is refused.

The switch takes a LAG only when its ports fit together. If not, it refuses the whole LAG, and the error names the reason:

- The ports have different speeds or flow control, or one has half duplex.
- Some ports are enabled and some are disabled. So **one port that stays disabled refuses the whole LAG**.
- A port is part of a mirror session, or has a bandwidth limit or storm control (set in the web UI of the switch).

The VLANs of the ports are meant for the LAG: with "Allow All", each port has all networks of UniFi. So the driver makes
the LAG first, reads it back, and changes the VLANs only when the LAG is in effect. When it is not:

- The ports of the LAG keep their VLANs, a port that is disabled stays disabled, and each of these changes gets an error
  with the reason. The rest of the push is applied.
- Each later push tries again. When a change of these ports needs approval, for example a change in VLAN 1 (`mgmt-path`),
  each later push waits for it too, until the LAG is correct. The LAG itself needs approval when one of its ports carries
  VLAN 1.
- When only the ports of the LAG would be in VLAN 1, one other port (not of a LAG, if possible) stays in VLAN 1, with an
  error: this VLAN must always have a port.
- The ports can also keep a VLAN that the push deletes. When the table (32 VLANs) is then too small for the new VLANs, the
  driver changes nothing else, and each change gets an error. When the plan finds this, there is one error for `switch`.

A disabled port that must be enabled in a LAG:

- When all ports of the LAG are disabled, the driver makes the LAG, sets the VLANs and then enables the ports.
- When another port is enabled, the driver must enable the port before it makes the LAG. It does this only when UniFi
  allows each VLAN that the port has now. If the port has another VLAN, for example of a deleted network, the LAG is
  refused. Enable the port as a normal port first, then add it to the LAG. When the switch refuses the LAG after that, or
  when the driver cannot set the VLANs of the port, the driver disables the port again.

For a short time, the ports of a new LAG have their old VLANs, which can be different. In the list of refusals that escp-go
measured, there is none for 802.1Q VLANs. Not measured on a real TL-SG108E (issue #13):

- If the switch takes ports with different 802.1Q VLANs. If it refuses them, they keep their VLANs, and the LAG gets an error.
- If the switch changes the VLANs of the ports when it makes the LAG. The driver reads the table again after the LAG, so it
  corrects each port whose VLANs are in the plan. It does not see a change on the other ports of the LAG until the next push.

### Apply order

1. VLAN mode
2. New and changed LAGs. Before them, only the writes that they need: speed and enable state of their ports, and the mirror
   session when it has one of these ports.
3. 802.1Q table:
   1. Create the new VLANs, with their members.
   2. Add ports to VLANs that exist. The port keeps its old VLANs.
   3. Set the PVIDs. A PVID changes only when the port is in the new VLAN.
   4. Take the old VLANs from the ports.
   5. Delete VLANs.
4. Port settings, 5. mirror, 6. LAGs that go away

Apply reads the switch first and skips what is done already (idempotent). At the end it reads the switch again. A
change that is not in effect gets an error.

The switch has no transaction, so a write can fail alone, and an apply can be interrupted after each write. The table is
safe after each write:

- When the driver takes a VLAN from a port, it uses a reading of the VLAN table that is newer than all its writes. When it
  moves a PVID, the reading is newer than all its changes of VLAN members. It also reads the table after each write that
  fails. A write without an answer can be done or not, and only a reading shows it.
- A port loses an old VLAN only when it is in another VLAN, and has all its new VLANs and its new PVID. If not, it keeps
  the old VLAN. So after a failure, a port can be in its old and its new VLANs at the same time. There is one exception:
  a new VLAN that waits for a free place in a full table does not count (see below).
- A change that is skipped gets an error with the write that failed. The next plan does what is left.
- A disabled port is not enabled when its VLANs are not set. It could still have an old VLAN.

**Full table.** When the table does not have room for all new VLANs, the driver first deletes old VLANs whose ports are
all in another VLAN too. Sometimes there is no safe order: the table is full, and each old VLAN is the only VLAN of a
port, or the VLAN of its PVID. For example, a port has only VLAN 20 and must move to the new VLAN 30. The driver also
stops its search for an order after a limit, so it can miss one when many VLANs change at once in a full table. Then the
changes get an error. Take an old VLAN away in UniFi first (repeat this if necessary), and add the new one after that.

What is not measured on a real TL-SG108E (issue #13):

- For a short time, a port that moves is an untagged member of two VLANs. escp-go measured (firmware 20250710) that the
  switch accepts a new VLAN with an untagged port that is also untagged in VLAN 1, and a PVID change of that port. It is
  not measured for a VLAN that exists already, and not with traffic. If the switch refuses it, the port keeps its old VLAN
  and the change gets an error.
- Which traffic a port in two untagged VLANs gets. The driver expects that untagged frames from the port go to the VLAN
  of its PVID, and that the port gets the frames of both VLANs.
- If the switch drops the untagged frames of a port that is not in the VLAN of its PVID (see
  [Port with only tagged VLANs](#port-with-only-tagged-vlans)).

## Protected ports

`ProtectedPorts` (the `protected` list of the unit, in device port numbers) is enforced twice:

1. `ApplyPorts` never puts a protected port in a write. Changes for a protected port get the tag
   `protected-port` in the plan and an error result in Apply, also when the protected port left the LAG, the mirror session or
   the VLAN after the plan was made. The membership of a protected port stays as it
   is, so a new VLAN is not added to the uplink. Add new VLANs to the uplink by hand on the switch.
   There is one exception, and it does not write to the protected port: UniFi deletes a VLAN, and the protected port left
   that VLAN after the plan was made. When the other changes of the push take the last port out of the VLAN, the driver
   deletes it, because the switch cannot keep an empty VLAN. The delete still has an error result.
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
- `TestFailedWriteRandom` tests random ways between two configs with a failure at each write. `UB_ORDER_SEEDS=200`
  tests more of them.
- `go test -tags hardware ./internal/driver/tplinkess/` reads a real switch. Set `UB_HW_ADDR`, `UB_HW_USER` and
  `UB_HW_PASS`. The write test runs only with `UB_HW_WRITE=1` and `UB_HW_PORT=<free port>`. It sets a PVID on the
  port and restores the old state at the end.
