# Driver: mikrotik

> **NOBODY HAS TESTED THIS DRIVER ON REAL MIKROTIK HARDWARE.**
> It is tested only with RouterOS CHR (the virtual machine edition) 7.24.8 (long-term) and 7.25.3 (stable) in a VM.
> CHR has no switch chip. So hardware offloading, SFP ports, link speed and hardware counters are not tested.
> Use it first on a switch where you have a serial console, and have nothing important behind it.

Driver for MikroTik switches and routers with RouterOS version 7. It uses the REST API of RouterOS over HTTPS. It
needs no extra software on the device.

SwOS (the other operating system of some MikroTik switches) is not supported. A device that can start both must start
RouterOS. RouterOS 6 is refused.

## Tested versions

| Device | RouterOS | Result |
| --- | --- | --- |
| CHR in QEMU/KVM, 6 virtio interfaces | 7.24.8 (long-term) | The [VM tests](#tests) pass |
| CHR in QEMU/KVM, 6 virtio interfaces | 7.25.3 (stable) | The [VM tests](#tests) pass |
| Real MikroTik hardware (CRS, CSS, hEX and others) | none | **Not tested** |
| SwOS | none | Not supported |

## Facets

| Facet | Supported | Note |
| --- | --- | --- |
| switch | yes | VLAN, PVID, port enable |
| system | partly | The driver reads the management VLAN. It never writes a system setting. NTP, syslog and timezone settings of UniFi are accepted and ignored. A change of the management VLAN gets an error. |

## Capabilities (as reported by the driver)

| Capability | Value | Note |
| --- | --- | --- |
| `vlan_8021q` | true | Bridge VLAN filtering |
| `vlan_max`, `vlan_id_max` | 4094 | |
| `pvid`, `port_enable` | true | |
| `port_no_vlan` | true | See [Port in no VLAN](#port-in-no-vlan) |
| `port_tagged_only` | true | A port with only tagged VLANs gets `frame-types=admit-only-vlan-tagged`. RouterOS keeps the PVID, but no frame gets it. |
| `byte_counters` | true | Bytes, packets and errors of each interface |
| `port_speed` | false | The driver reads the speed, but does not write it |
| `mirror`, `lag_static`, `lacp` | false | |
| `igmp_global`, `fdb`, `mgmt_vlan`, `port_names` | false | |

The port media comes from the default interface name: `ether` is `GE`, `sfp` is `SFP`, `sfp-sfpplus` is `SFP+`,
`sfp28` is `SFP28`, `qsfpplus` is `SFP+` and `qsfp28` is `QSFP28`. The speeds of a port come from the device
(`/interface/ethernet/monitor`). The driver reads them once, at start.

## Options

Set in the target `options` map of the config file, or as options of the target in the admin UI. The user name and
the password come from the credentials of the target. Both are required.

| Option | Default | Meaning |
| --- | --- | --- |
| `bridge` | the only bridge | Name of the bridge. You must set it when the device has more than one bridge. |
| `ports` | all interfaces of the type `ether` (SFP ports too), in natural order of their default names | Comma list of interface names. Port 1 is first. See [Port numbers](#port-numbers). |
| `timeout` | `10s` | Time limit for each request (Go duration, 1s to 60s) |
| `cert_sha256` | none | SHA-256 fingerprint of the certificate of the device (hex, colons allowed). Only this certificate is accepted. |
| `ca_file` | none | PEM file with the CA certificate (or the self-signed certificate) to trust in place of the system CAs |

`address` is `host`, `host:port` or `https://host[:port]`. It must not hold a user name or a password.

### TLS rules

- The driver uses HTTPS with TLS 1.2 or newer. `http://` is accepted only for `localhost` and a loopback address
  (for tests and tunnels), because HTTP shows the password on the network.
- With no option, the certificate must come from a system CA and must have the host name or IP address of `address`.
- With `ca_file`, the certificate must come from that file. The name or IP address is still checked.
- With `cert_sha256`, the certificate must be exactly this one. Its name, expiry date and issuer are not checked.
  When the device sends another certificate, the error shows the fingerprint that it sent.
- Set only one of `ca_file` and `cert_sha256`. No option turns the check off.
- The driver does not use a proxy and does not follow redirects.

## Config example

```yaml
targets:
  - name: lab-mikrotik
    driver: mikrotik
    address: https://192.0.2.10
    credentials:
      username_env: LAB_MIKROTIK_USER
      password_env: LAB_MIKROTIK_PASS
    options:
      cert_sha256: "00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff:00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff"
      # or: ca_file: /etc/unibridge/mikrotik-ca.pem
      ports: ether1,ether2,ether3,ether4,ether5
    units:
      - model: US8
        ports: { uplink: 1, protected: [1] }
```

## Prepare the device

Run the commands in a terminal of RouterOS (WinBox, SSH or the serial console). The addresses and names are examples:
the switch is `192.0.2.10`, the uplink is `ether1` and the management VLAN is 99.

### 1. Keep a way back

A wrong VLAN setting cuts your access to the device. Before you change something, have one of these:

- a serial console;
- a port that is not in the bridge, with its own IP address;
- at least Safe Mode of RouterOS: press `Ctrl+X` in the terminal (or use the **Safe Mode** button
  of WinBox). RouterOS then removes your changes when the connection is lost. Press `Ctrl+X` again to keep them.

Make a backup too: `/export file=before-unibridge`.

### 2. Make a user for unibridge

```
/user/group/add name=unibridge policy=read,write,api,rest-api
/user/add name=unibridge group=unibridge password="use-a-long-random-password"
```

These four policies are enough. `/user/group/add` removes every policy that it does not list. Do not use the user
`admin` or the group `full`. For a unibridge that must only read, leave out `write`: then each change gets an error.

### 3. Turn on HTTPS

Make a certificate for the IP address (or the name) that unibridge uses, and give it to the `www-ssl` service:

```
/certificate/add name=unibridge-https common-name=192.0.2.10 subject-alt-name=IP:192.0.2.10 \
    days-valid=3650 key-usage=digital-signature,key-encipherment,tls-server,key-cert-sign
/certificate/sign unibridge-https
/ip/service/set www-ssl certificate=unibridge-https disabled=no
```

The signature takes some seconds. Limit the `www-ssl` service to the hosts that need it (see `/ip/service`), and keep
the firewall closed for other networks.

### 4. Get the fingerprint of the certificate

On the device:

```
/certificate/print detail where name=unibridge-https
```

The field `fingerprint` is the value for `cert_sha256`. The terminal can show it on two lines: join them. From the
unibridge host you can also run:

```sh
openssl s_client -connect 192.0.2.10:443 </dev/null 2>/dev/null | openssl x509 -noout -fingerprint -sha256
```

Compare the two values. In the admin UI, write the fingerprint with colons, as `openssl` shows it. Without colons it
looks like a secret, and the UI accepts it only when you mark the option as a secret.

For `ca_file` in place of `cert_sha256`, save the certificate that `openssl s_client` shows
(`openssl s_client ... | openssl x509 > mikrotik-ca.pem`) and compare its fingerprint too.

### 5. Make the bridge layout

The driver needs one bridge with VLAN filtering. It changes the VLAN table and the ports of this bridge only. You make
the bridge, the management path and the uplink:

```
/interface/bridge/add name=bridge
/interface/bridge/port/add bridge=bridge interface=ether1
/interface/bridge/port/add bridge=bridge interface=ether2
/interface/bridge/port/add bridge=bridge interface=ether3
# ... each port that unibridge manages

# The management VLAN: an address of the device on VLAN 99, carried tagged by the uplink.
/interface/vlan/add name=mgmt interface=bridge vlan-id=99
/ip/address/add address=192.0.2.10/24 interface=mgmt
/interface/bridge/vlan/add bridge=bridge vlan-ids=99 tagged=bridge,ether1
```

Make one VLAN table entry for each VLAN ID. A device with the factory configuration often has a bridge already: use it
and check `/interface/bridge/port/print`.

### 6. Turn on VLAN filtering

**You turn on VLAN filtering. The driver never does it.** Traffic is filtered at once, and you can lose access to the
device. Check the VLAN table and the PVIDs first, then use Safe Mode or the serial console:

```
/interface/bridge/vlan/print
/interface/bridge/port/print
/interface/bridge/set bridge vlan-filtering=yes
```

Open a new connection to the device. When it works, leave Safe Mode with `Ctrl+X`.
[Bridge VLAN table](https://manual.mikrotik.com/docs/bridging-and-switching/user-guides/bridge-vlan-table/) of the
MikroTik manual shows more layouts for management access.

### 7. Start unibridge and check the port numbers

At start the driver writes one log line with the port numbers, for example `1=ether1 2=ether2 3=ether3`. Check that
the number of your uplink is the port in `protected`. **A wrong number protects the wrong port.**

## Layouts that are refused

The driver checks the layout at start and on each read. It does not repair a layout. It stops with an error:

| The device has | How to fix it |
| --- | --- |
| No bridge | Make one (step 5) |
| More than one bridge, and no option `bridge` | Set the option `bridge`. The error lists the names. |
| A bridge with `vlan-filtering=no` | Turn it on yourself (step 6) |
| A bridge that is disabled, dynamic or managed (for example by CAPsMAN) | Use a bridge that you made |
| A bridge with another `ether-type` than `0x8100`, or with `mvrp=yes` | `/interface/bridge/set bridge ether-type=0x8100 mvrp=no` |
| A device port that is not protected and not an enabled static port of the bridge | Add it to the bridge, or list it in `protected`, or leave it out with `ports` |
| A port with `tag-stacking=yes` | `/interface/bridge/port/set [find interface=ether2] tag-stacking=no` |
| An interface list as a bridge port, or in a VLAN table entry | Name each interface |
| A VLAN table entry with several VLAN IDs (`vlan-ids=10,20` or `10-20`) | Make one entry for each VLAN |
| A disabled VLAN table entry | Remove it, or enable it |
| An interface with a comma in its name | Rename it |
| A bridge, a bridge port or a VLAN member with other characters in its name than letters (A to Z), digits, spaces and `_ . : / + ( ) < > @ # = ~ -`, or with another first character than a letter, a digit, `_` or `<` | Rename it. RouterOS can read such a name as another interface, for example `*3` as an ID. |

A disabled interface is not a problem: a port that unibridge disables stays in the bridge.

## Port numbers

UniFi and `protected` use port numbers. By default, the list has every interface of the type `ether`, in the natural
order of the default names: `ether2` comes before `ether10`, and SFP ports (for example `sfp-sfpplus1`) come after the
`ether` ports. A rename of an interface does not change the numbers.

With the option `ports` you choose the interfaces and their order, for example
`ports: sfp-sfpplus1,ether1,ether2`. A port that leaves the bridge never changes the numbers. Without the option
`ports`, restart unibridge when the ethernet interfaces of the device change.

The list of ports is in the start log (see step 7) and in the port names that unibridge shows.

## Mapping: UniFi to RouterOS

| UniFi / neutral model | RouterOS | Note |
| --- | --- | --- |
| VLAN exists | Static entry in `/interface/bridge/vlan` | The name is the comment of the entry. The driver writes a name only on a new entry, and never changes the comment of an entry that exists. |
| VLAN removed | Delete the static entry | VLAN 1 and the VLANs of the device are never removed |
| Port untagged in the PVID | `pvid` of `/interface/bridge/port` | RouterOS adds the untagged membership itself (a dynamic entry) |
| Port tagged in a VLAN | `tagged` of the VLAN entry | |
| Port with no untagged VLAN | `frame-types=admit-only-vlan-tagged` | |
| Port membership | also `ingress-filtering=yes` | Always |
| All VLANs blocked (`no_vlan`) | In no VLAN entry, `frame-types=admit-only-vlan-tagged`, `ingress-filtering=yes` | See [Port in no VLAN](#port-in-no-vlan) |
| "Allow All" (`tag_all`) | tagged in every VLAN of the table | A push without any VLAN changes nothing |
| `status` (port enable) | `disabled` of `/interface/ethernet` | |
| `speed`, `duplex` | not written | The change gets an error |
| `mirror_port`, `lag` | not written | The change gets an error |
| `name` | not written | Stored in unibridge only |
| Management VLAN | read only | See [Management VLAN](#management-vlan) |

### Port in no VLAN

UniFi can block all VLANs of a port. It sends the same for a disabled port. The driver then takes the port out of each
VLAN entry, lets it admit only tagged frames, and turns on ingress filtering. RouterOS then forwards no frame from or to
this port. The VM tests check this with untagged, priority-tagged and tagged frames. RouterOS can still send its own
frames from an enabled port, for example spanning tree (`protocol-mode=rstp`) and neighbor discovery (LLDP, CDP).

- RouterOS always has a PVID for a port. The driver does not change it here, and does not report it: no frame gets it.
- When you enable the port again in UniFi, UniFi sends its VLANs, and the driver sets them again.

A port of a LAG or a mirror port is another case: this device type has no LAG and no mirror in unibridge, so UniFi gets a
commit error, and the port keeps its VLANs. When UniFi then removes one of these VLANs, the VLAN stays on the device, and
the change gets an error (`still has members`). Each later push gets this error again and waits for approval
(`vlan-removal`). Remove the LAG or the mirror session in UniFi to end this.
A push does not enable such a port when it is disabled.

### Apply order

Apply writes in this order:

1. New VLAN entries, with their members.
2. Changes of VLAN entries that add a name, or move a name between `tagged` and `untagged` (one request).
3. One change for each bridge port: PVID, frame types and ingress filtering together, so the port moves in one step.
4. Changes of VLAN entries that remove a name.
5. Port enable and disable.
6. Removal of VLAN entries.

RouterOS 7.24.8 and 7.25.3 have a fault: when one request changes several ports of a VLAN entry, and the PVID of these
ports is that VLAN, some ports lose the VLAN. The tables of RouterOS do not show it. So in steps 1, 2 and 4 the driver
sends one more request for each port whose old or new PVID is the VLAN. Do the same when you change an entry by hand.

So a port gets its new VLANs before it loses the old ones. One VLAN entry can get two changes, in step 2 and in
step 4. A port that goes from tagged to untagged in a VLAN stays tagged until step 4, because a tagged entry wins over
the PVID.

Apply reads the device first and writes only what differs, so a second apply writes nothing. Directly before each write
to the VLAN table, it reads the table again and computes the write from this new reading (see
[Protected ports](#protected-ports) for changes by hand). At the end it reads the device again. A change that is not
in effect gets an error.

A failed step does not stop the steps that do not depend on it. The changes of a port with a failed step get an error:

- When a write of step 1 or 2 fails for a port, the driver does not change this bridge port. It keeps its old PVID.
- When a step of a port fails, the driver does not do step 4 for this port, so it keeps its old VLANs. It also does not
  remove a VLAN entry that the port must leave first.
- When a VLAN or PVID change of a port fails, the driver does not enable this port. It could come up in a VLAN that UniFi
  blocks. A disable does not wait for the VLANs of the port. But it is in step 5: when the time limit of the apply (60 s)
  ends before that, for example because the device does not answer, the port stays enabled and the change gets an error.
- One case can cut off a device: a port that goes from untagged to tagged in a VLAN sends this VLAN with a tag from
  step 1 or 2 on. When a later step of this port fails, a device that does not know tags has no connection. Push the
  configuration again, or set the port by hand.
- When a write of step 4 fails, the port already has its new PVID, and it can also keep old VLANs.

When the plan has only a PVID change for a port, the driver never changes the frame types or the ingress filtering of
this port. When the new PVID needs other frame types than `admit-only-vlan-tagged`, the change gets an error.

## Protected ports

`ProtectedPorts` (the `protected` list of the unit, in device port numbers) is enforced twice:

1. Changes for a protected port get the tag `protected-port` in the plan and an error result in Apply.
2. A write guard checks each request before it is sent. It refuses a request that changes a protected port, the bridge
   interface, a bond or any other interface that is not a device port.

So **a new VLAN is not added to the uplink**. Add it by hand. Look at the entry first, because `tagged=` replaces the
full list:

```
/interface/bridge/vlan/print where bridge=bridge
/interface/bridge/vlan/set [find vlan-ids=20 dynamic=no] tagged=ether1,ether2
```

Here `ether2` is a port that had VLAN 20 before, and `ether1` is the uplink.

A VLAN with a protected port as a member is not removed: the change gets an error. When the uplink has a VLAN that UniFi
does not know, each push has this error. Until one push has no error, unibridge holds each push for approval as a first
push. Add the VLAN in UniFi, or remove it from the uplink by hand.

Do this when no apply runs. RouterOS has no compare-and-set. The driver reads the table again directly before each
write, but a change by hand in the few milliseconds between the read and the write can be lost. Print the entry
afterwards and check it.

## VLANs of the device itself

A VLAN where the device has its own traffic (a VLAN interface on the bridge, or the bridge as a member of the VLAN) is
a VLAN of the device. The driver shows these VLANs to UniFi. It never removes them and never changes how the bridge is
in a VLAN. Ports can join and leave these VLANs as other VLANs.

## Management VLAN

unibridge holds a plan for approval when it changes the VLAN that carries the management traffic. The driver finds that
VLAN from the IP address that it connects to:

| The address of the connection is on | Management VLAN |
| --- | --- |
| A VLAN interface on the bridge | Its `vlan-id` |
| A VLAN interface on the bridge with `use-service-tag=yes` | unknown |
| The bridge interface | The `pvid` of the bridge |
| The bridge interface with `frame-types=admit-only-vlan-tagged` | unknown |
| Another path (for example a port that is not in the bridge), or an address that the device does not have (NAT, port forward) | unknown |

Two more cases:

- The host of unibridge is also in the subnet of another address of the device, and that address is on another VLAN or
  outside the bridge. Then the VLAN is unknown.
- unibridge reaches the device through a router (the host is not in the subnet of this address). Then the VLAN is known
  only if every other address of the device is outside the bridge or on the same VLAN.

When the VLAN is unknown, unibridge holds **each** PVID and membership change, and each disable of a port, for
approval. To avoid that, connect unibridge to the management subnet of the device.

## Errors while planning

- **Permanent:** port settings that can never work (a VLAN ID out of the range 1 to 4094, a port that is tagged and
  untagged in one VLAN, or a port that has VLANs and no VLAN at the same time). unibridge reports them to
  UniFi as a commit error and does not try again.
- **Temporary:** the device does not answer, the layout is refused, or a port number does not exist. unibridge tries the
  push again until you solve the problem.

## Limits

- **No test on hardware.** See the top of this page.
- Some switch chips cannot do bridge VLAN filtering in hardware. Then RouterOS does the VLAN filtering in software on
  the CPU, and the speed is much lower. The
  [bridging and switching](https://manual.mikrotik.com/docs/bridging-and-switching/) pages of the manual name the chips
  that can. Check your device before you use it.
- RouterOS runs the requests of one user one at a time. Do not use the user of unibridge for other tools.
- The web service of RouterOS has a session limit (`max-sessions`, 20 on the tested versions).
- One bridge only. Other bridges are not changed.
- On some devices a VLAN can span several switch chips, or hardware ports and software ports. There RouterOS can add
  dynamic VLAN entries for the CPU by itself (`added by switch-cpu` in the manual). The driver can then take the VLAN
  as a [VLAN of the device](#vlans-of-the-device-itself) and keep its entry when UniFi removes the VLAN. This is not
  tested, because CHR has no switch chip.
- A collect takes 6 requests. A poll of 10 s or more is a good value.
- The driver does not change a port whose VLANs UniFi does not manage (for example a refused LAG). When such a port has
  `ingress-filtering=no`, which somebody set by hand, tagged frames from it get into every VLAN, also into a new one.
  Set `ingress-filtering=yes` on each bridge port.
- An apply reads the VLAN table once more for each write to it.
- No speed setting, no mirror, no LAG, no port names, no PoE, no FDB.
- The changes are in the running configuration and in the flash at once. RouterOS has no separate save.

## Recovery

- Safe Mode does not help for changes of unibridge: it protects only changes of your own terminal session.
- Connect with the serial console, or a port outside the bridge, or WinBox over the MAC address (when it is allowed).
  Then fix the VLAN table, or turn the filtering off: `/interface/bridge/set bridge vlan-filtering=no`.
- The last way is a reset of the configuration (reset button, or `/system/reset-configuration`) or Netinstall. See the
  manual of your device.

Keep the uplink in `protected` so the driver does not touch it, and do not remove the management path by hand.

## Tests

- `go test ./internal/driver/mikrotik/...` uses the fake device of package `mikrotiktest`. It needs no network.
- The same scenarios, and tests with real frames, link state, counters, TLS, a read-only user and a move of the
  management path, run on a RouterOS CHR virtual machine. These tests are local only (not in CI). They need Linux,
  QEMU and KVM.

To get an image, download the raw CHR disk image from MikroTik and check it. The file
`https://download.mikrotik.com/routeros/<version>/chr-<version>.img.zip.sha256` has the checksum:

```sh
version=7.25.3
curl -fLO "https://download.mikrotik.com/routeros/$version/chr-$version.img.zip"
curl -fL "https://download.mikrotik.com/routeros/$version/chr-$version.img.zip.sha256"
sha256sum "chr-$version.img.zip"
unzip "chr-$version.img.zip"
UB_CHR_IMAGE="$PWD/chr-$version.img" mise run test:chr
```

Give `UB_CHR_IMAGE` as an absolute path. Do not put the image into the repository. The test does not change the file.
It starts one VM with 256 MB of memory and one CPU, and takes one to two minutes. The VM has user-mode networking with
`restrict=on`: it cannot reach your network. The other interfaces of the VM are UDP sockets on `127.0.0.1`, where the
test sends and receives Ethernet frames. The free license of CHR limits the speed of each interface to 1 Mbit/s,
which is enough here.

## Sources

- [REST API](https://manual.mikrotik.com/docs/developer-guides/rest-api)
- [Bridging and switching](https://manual.mikrotik.com/docs/bridging-and-switching/)
- [Bridge VLAN table](https://manual.mikrotik.com/docs/bridging-and-switching/user-guides/bridge-vlan-table/)
