# Adding a driver

A driver connects unibridge to one kind of real device. It reads the device state and writes planned changes.
unibridge core knows the UniFi side only. The driver knows the device side only. Two kinds exist:

- an **in-process driver**: a Go package in this module, registered in `init()`;
- an **out-of-process driver**: a separate program that speaks the ConnectRPC driver services. unibridge reaches it with
  the `remote` driver.

Existing examples: `internal/driver/sim` (simulated switch), `internal/driver/tplinkess` (real switch, see
[drivers/tplink-ess.md](drivers/tplink-ess.md)), `internal/driver/linuxbridge` (kernel bridge, see
[drivers/linux-bridge.md](drivers/linux-bridge.md)), `internal/driver/mikrotik` (REST API, with a fake device and VM
tests, see [drivers/mikrotik.md](drivers/mikrotik.md)), `internal/driver/openwrt` (Wi-Fi, see
[drivers/openwrt.md](drivers/openwrt.md)), `internal/driver/remote` and `internal/driver/serve`.

## 1. In-process driver

### Registry

```go
package mydriver

import (
	"context"

	"github.com/dusansimic/unibridge/internal/driver"
)

func init() { driver.Register("my-driver", "Short description", Open) }

// Open is a driver.Factory.
func Open(ctx context.Context, cfg driver.TargetConfig) (driver.Target, error) { /* ... */ }
```

`driver.Register` panics on a duplicate name. Import the package with a blank import in `cmd/unibridge` so that
`init()` runs. `TargetConfig` has: `Name`, `Driver`, `Address`, `Username`, `Password` (already resolved from the
environment), `Options` (driver-specific strings) and `ProtectedPorts` (device port indices).
Validate the options in `Open` and return a clear error for a bad value. Do not log credentials, and do not
put them into an error: unibridge masks the known ones, but only in its own log.

`Address` never has credentials. unibridge refuses an address with user information (`https://user:password@host`) in the
config and in `driver serve --address`, before it calls `Open`. The error does not show the address. Use
`credentials.username_env` and `credentials.password_env` in the config, and `--username-env` and `--password-env` for
`driver serve`. An `@` is correct only in the path or the abstract name of a unix socket (`unix:///run/driver@1.sock`).
Write it as `%40` in the path of a URL. A relative socket path with an `@` must start with `./`
(`unix://./run/driver@1.sock`). A wrong address can still have a password in another form (`user:password`), so do not
show it in the errors of `Open`.

### Target and facets

A `Target` has `Describe`, `Health` and `Close`. Facets are extra interfaces that core finds with a type assertion:

| Interface | Methods | List in `Describe` as |
| --- | --- | --- |
| `driver.SwitchFacet` | `SwitchInfo`, `CollectPorts`, `PlanPorts`, `ApplyPorts` | `FACET_SWITCH` |
| `driver.SystemFacet` | `CurrentSystem`, `PlanSystem`, `ApplySystem` | `FACET_SYSTEM` |
| `driver.WirelessFacet` | `WirelessInfo`, `CollectWireless`, `PlanWireless`, `ApplyWireless` | `FACET_WIRELESS` |

A unit with an access point model needs the wireless facet, a unit with a switch model needs the switch facet (see
[Wireless rules](#wireless-rules) and [wireless.md](wireless.md)). Wireless units are experimental.

Rules:

- Implement a facet only if the device supports it. Core uses only the facets that `Describe` lists.
- Facets are per unit (`driver.UnitFacets`): a unit has the facets of its `units[].facets`. A unit without a list has
  the facets of the target. The target must list the facets of all its units. When the target lists `FACET_SYSTEM` and a
  switch unit does not, core treats the management VLAN of that unit as unknown and holds each PVID, VLAN membership
  and LAG change, and more (see [Safety gate](architecture.md#safety-gate)). A method must refuse a unit that does not have
  its facet. For example, a target can have a switch unit and an access point unit.
- `Describe` returns `TargetInfo`: vendor, model, firmware, MAC (lower-case, colons) and the units. Unit
  numbers start at 1, as `units[].index` in the config does: core passes that number to the driver. Most devices have
  one unit with index 1. Every method that takes a `unit` must refuse a unit that does not exist or does not have the
  facet, before all other work.
- `SwitchInfo` returns the port list and `Capabilities`. Set a capability to true only if you can read **and** write it.
  Core refuses UniFi settings that the capabilities do not cover. Hardware facts (port count, table size) do not
  change: read them once. Core calls `SwitchInfo` before each plan, because a driver server can be replaced by another
  version at any time.
- `CurrentSystem` reads the system settings from the device and never writes. The safety gate uses its `mgmt_vlan` to
  hold changes that can cut the management path. Return the VLAN that carries the management traffic now, not the
  last value that unibridge applied. Return 0 if the driver does not know it, never a guess. If the driver cannot read
  the settings, return an error that matches `errors.ErrUnsupported`. In both cases core holds each PVID, membership
  and LAG change for approval, and more (see [Safety gate](architecture.md#safety-gate)). After any other error core does not plan the push and tries again later.
- No `SystemFacet` and `mgmt_vlan: false` in `Capabilities` together tell core that the management VLAN is always
  VLAN 1. If the device can use another management VLAN, implement `CurrentSystem`, also when the driver can only
  answer `errors.ErrUnsupported`. `PlanSystem` gets NTP, timezone and syslog settings with almost each push: return a
  plan without changes for settings that the driver does not manage. An error is not the correct answer for them: a
  refusal shows a commit error in the controller after each push.
- All device indices are **device** port numbers. Core maps UniFi port numbers.
- `Health` must prove that the device answers and the credentials work. Keep it cheap.
- Every method takes a `context.Context`. Respect its deadline: core polls on a timer.
- Make `CollectPorts` fast: few round trips. Do not return fake values. Report 0 for a counter the device lacks and
  set the capability to false (for example `byte_counters`).

### Plan and Apply rules

1. **`Plan*` never writes.** It reads the device, compares it with the desired state and returns a list of
   `Change`. Use `diff.Switch(current, desired)` from `internal/model/diff` for the list, then add the limits of your
   device. Put driver-private data (for example the desired state that Apply needs) in `SwitchPlan.Opaque`.
2. Return an **error** from Plan only for a request that cannot work, or when the device does not answer. Put
   everything else in the plan. Refuse a single change in `Apply`, as an `error` result. Core must know which of the two
   errors it is:

   | Error | Meaning | What core does |
   | --- | --- | --- |
   | `*driver.RefusedError`, or an error that matches `errors.ErrUnsupported` (not one of the operating system, for example `EOPNOTSUPP`) | Permanent: the device can never take this (invalid value, a table that is too small) | Reports the setting as a commit error, plans the rest of the push and does not try again |
   | Every other error, also each timeout | Temporary: the device does not answer | Plans nothing and tries again, first after 30 seconds, then with a longer delay up to 5 minutes. Only the first failure of a push makes an event |

   - In `PlanSystem`, set `Setting` to the field of `SystemConfig`, for example
     `&driver.RefusedError{Setting: "ntp_servers", Reason: "the device has no NTP client"}`. Core calls `PlanSystem` again
     without this field, so refuse one field at a time. Without `Setting`, all system settings of the push are refused.
   - In `PlanPorts`, a refusal is for all port settings of the push, because they depend on each other. Core then also
     does not change the management VLAN, and the push does not count as the first push for the safety gate.
   - `Reason` goes to the admin and to the controller. Do not put credentials into it.
   - When `PlanWireless` refuses the settings, core calls it again: with an empty config, and then with the country, each
     radio and each WLAN added one by one. So it can be called many times for one push. Only the parts that the driver
     refuses are left out, with a commit error for each one, and a refused WLAN is removed from the device. When the
     driver also refuses the empty config, nothing of the Wi-Fi is planned, and the push does not count as the first push.
   - Never return `RefusedError` for a failed read or write: core would drop the push. The same applies to a port that
     does not exist: the port number comes from the config of unibridge, and the push must wait until that is correct.
   - `Plan*` must accept the settings that the device has now. The conformance test checks this, so it fails for a driver
     that always refuses, also with `errors.ErrUnsupported`.
3. **`Apply*` is idempotent.** Read the device first and skip what is done. Applying the same plan twice must write
   nothing the second time. A plan without changes is valid: write nothing and return no results.
4. Apply returns one `ChangeResult` per change, in order: `ok`, or `error` with a reason. A failed change must not
   stop the other changes unless they depend on it. For a wireless plan, a change without a result counts as failed.
5. Use a safe order. Each write can fail, and an apply can be interrupted after each write. For a VLAN switch: create
   VLANs, add ports to VLANs, set PVIDs, and only then take old VLANs from ports and delete VLANs. Port settings and
   mirror come after that. A new LAG is before the VLANs of its ports (see [LAG](#lag)). When a write for a port failed,
   the port keeps its old VLANs, and the skipped change gets an error. Do not remove something that is in use.
6. **Read back at the end** and mark a change as failed when it is not in effect.
7. Check that a plan belongs to this device (for example, store the MAC in `Opaque`).
8. If the device replaces whole tables (as ESCP does), compute the full new table from the current one and change only the
   entries in the plan.

### Wireless rules

`WirelessConfig` has the country, the radio settings and the WLANs. One `WlanConfig` is one WLAN on one radio. Its key
is `radio` and `id`. A country, a radio or a radio field that is not set is not managed. The WLAN list is always managed:
an empty list removes all WLANs that unibridge made. A nil config means no changes. Never change or report in `config`
a WLAN of somebody else. `CollectWireless` reports it in `wlans` with an empty `id`, also when its radio is
off: then the web UI can warn about it in a plan that turns the radio on.

- **Secrets.** A passphrase is only in the desired config and in `WirelessPlan.opaque`. Snapshots, changes, results,
  errors and logs never have it. Never store or log `opaque`. Core also masks the passphrases of a push in the texts of
  your driver, but do not depend on it.
- **Ids.** `WlanState.id` is the `WlanConfig.id` of a WLAN that unibridge made. The controller shows only those WLANs.
- **Never open by mistake.** `WLAN_SECURITY_UNSPECIFIED` and an unknown value are errors. A WLAN with a key must never
  be open, also not for a moment. Write all settings of one WLAN together or not at all. All changes of one WLAN succeed
  or fail together.
- **VLANs.** A device can have a network for some VLANs only. List them in `WirelessCapabilities.vlan_ids` (0 is
  untagged); an empty list means every VLAN. `diff.ValidateWireless` refuses a WLAN in another VLAN. Without the `vlan`
  capability a WLAN can only be untagged.
- **Management path.** Add the tag `mgmt-path` to a change that can cut the way that the device uses for management, for
  example a change of the WLAN or of the radio that carries the management traffic: deletes, all settings of that WLAN, and
  all settings of that radio. If the driver does not know the path, it must tag each such change on every WLAN and radio.
- **A WLAN that UniFi wants and the device cannot do** (for example an unsupported security): core reports a commit error and
  leaves the WLAN out, so the driver removes it. This is on purpose. A WLAN that stays with its old security or old VLAN
  would be different from what UniFi shows.
- **Validation.** Call `diff.ValidateWireless(info, desired)` in `Plan`, and again in `Apply`. In `Plan`, return its
  error as a `*driver.RefusedError`: a new try cannot help. It checks each value against
  the radios and the capabilities, and the width against a fixed channel. It does not know the settings of the device: when only one of channel and width is
  set, the driver must check it with the other one (`diff.WidthFits`). It also does not know which channels the country
  allows. Use
  `diff.Wireless(current, desired)` for the changes: put the passphrases of the device into `current`, but only inside the
  driver. The web UI marks a WLAN that becomes open. For that it reads the `new_value` that this function writes: the
  quoted SSID and the security for a new WLAN (`"Guest" open`), and `open` for a change of the security.
  In a held plan it also marks the changes of a WLAN that is open now: for that it uses the config that the device
  reports.
- **Values that are not known.** Send `client_counters: false` when the device has no counters, security 0 for a WLAN
  that the driver cannot read, and 0 for a signal, a rate or a time that is not known. The web UI then shows a dash.

### VLAN membership of a port

The desired config of a port has one of these forms. A port must never carry a VLAN that UniFi blocks without an error.

| `PortConfig` | Meaning |
| --- | --- |
| `untagged`, `tagged` | The port carries exactly these VLANs. With `tagged` only (UniFi: native network "none"), the port must drop untagged frames. |
| `tag_all` | "Allow All": the port also carries each other VLAN of `vlans`, tagged. |
| `no_vlan` | The port carries no VLAN and drops all frames. It has no PVID, and the other VLAN fields are empty. |
| None of them | Not managed: the port keeps the VLANs that it has. For example, UniFi asked for a LAG or a mirror session that core refused. A new VLAN must not get to this port. |

- Set the capability `port_no_vlan` only if the driver knows `no_vlan` and the device can really block all frames of a
  port. Without it, core never sends `no_vlan`: the port keeps its VLANs, and the push gets a commit error (not when it
  only disables the port or makes it a mirror port). A driver that was made before `no_vlan` works in this way without a change.
  Update a driver server together with unibridge all the same: an older `tplink-ess` driver can delete the last VLAN of a
  port that is not managed.
- Set the capability `port_tagged_only` only if the device drops the untagged frames that come in on a port with only tagged
  VLANs. Core sends no `pvid` for such a port, and `diff.Switch` makes no change for that. So the driver must take the old
  PVID away, or block untagged frames, when it writes the membership. If the VLANs of the port can be correct while the PVID
  is not, add a change of kind `CHANGE_KIND_PORT_PVID` with the new value `none` (see `linuxbridge`): the safety gate reads
  it. Without the capability, core sends the port in the same way and reports a commit error for it. A driver that was made
  before `port_tagged_only` gets this error too.
- UniFi sends the same push for a disabled port and for a port that blocks all VLANs. Such a port has `enabled: false`, and
  also `no_vlan` with the capability.
- `enabled` that is not set means that the port stays as it is: never enable it. Core sends this for a port that keeps VLANs
  that UniFi blocks. Core also reads `enabled` and the VLANs of each port in `CollectPorts` to report such a port.
- The destination port of a mirror session also has `no_vlan` with the capability. The port must still send the copies of
  frames. If the device cannot do that for a port in no VLAN, do not set the capability.
- Report the VLANs of each port in `CollectPorts`. The safety gate reads them when a plan disables a port or makes it a
  mirror port, or changes a LAG: it holds the plan when such a port carries the management VLAN, or when its VLANs are not
  known.
- When the plan removes a VLAN, look at the ports that are not managed too. If the device cannot have a port in no
  VLAN, refuse to remove the last VLAN of a port.
- `diff.Switch` knows these forms. The new value of a change to `no_vlan` is `none`.

### LAG

UniFi sends the VLANs of a LAG for each of its ports, and an "Allow All" LAG gives each port `tag_all`. These VLANs are for
the LAG only: when the device or the driver refuses the LAG, its ports must keep the VLANs that they have. Many devices show
the refusal only at the write. So `Apply` must do this:

1. Make or change the LAG, and check that it is in effect.
2. Only then change the VLANs and the PVID of its ports, and enable a port that is disabled.
3. When the LAG is not in effect, each of these changes gets an error, and the ports stay as they are. The other changes
   of the plan go on. The same is true when `Plan` finds that the LAG cannot work.

`Lag.id` in the desired config is the number that UniFi gave the aggregate (1 or 2, see
[tplink-ess](drivers/tplink-ess.md#lag)). The user cannot choose it, and it says nothing about the ports. When the LAG groups
of the device have fixed ports or other numbers, the driver chooses the group in `Plan` and puts its number into the desired
config before `diff.Switch`. The same config must give the same groups again, so that a second plan has no change. When the device
cannot have a LAG, keep its change in the plan and give it an error in `Apply`: a `RefusedError` stops all port settings.
Name a LAG by its ports in the errors, not by its number.

`diff.Switch` puts the change of a LAG before the changes of the ports, and `diff.LAGID` gives its id. A driver that makes
these changes itself must use the same values, `none` or `ports=2,3`: the safety gate reads the ports from them, and holds
a LAG change with other values. Set the capability
`lag_vlans` when the driver does this. Without it, core does not send the VLANs of a LAG: its ports keep their VLANs, and
each one gets a commit error (`no_vlan` is still possible, it adds nothing). So a driver server that is older than
`lag_vlans` never gives a VLAN to a port of a LAG that it refuses. Update it together with unibridge.

### Protected ports

`TargetConfig.ProtectedPorts` are ports that must not change (uplink, management path). The driver **must refuse
writes to them** and must do it even if core is wrong:

- tag changes for a protected port with `protected-port` in `Plan`;
- return an error `ChangeResult` for them in `Apply` and never put them in a write. Do this for each change with the tag, also
  when the device changed after the plan: the safety gate does not hold the removal of a LAG with this tag.
  A VLAN that becomes empty because of the other changes can go away when the device cannot keep an empty VLAN;
- if the device library has a write gate (escp-go has), set it up with the same ports as a second guard.

Core removes protected ports from the desired state before it calls the driver. The driver check is defence in depth.

### Tests

- Call the shared conformance test, package `internal/driver/drivertest`, with an open target and a fake device that
  answers. It checks the unit rule, the facet list, that `CollectWireless` returns no passphrase and that `PlanWireless`
  without a config changes nothing. It does not check that a refused `Apply*` writes nothing (see
  `TestUnknownUnit` in `internal/driver/sim`) or that `PlanSystem` accepts NTP, timezone and syslog settings. Test both
  in your driver.

  ```go
  func TestConformance(t *testing.T) { drivertest.Run(t, openFake(t)) }
  ```

  For a driver server, call it with the `remote` target (see `TestConformance` in `internal/driver/remote`).
- Write table-driven tests. Use a fake device in the test (escp-go has `escptest`; `internal/driver/sim` is a fake in
  process). Test: describe, collect, plan (no write: count the writes), apply, protected port refusal, idempotency
  (apply twice), plan after apply (no changes), and error paths.
- Run with `CGO_ENABLED=1 go test -race`. Never contact a real device in normal tests.
- Real hardware tests go in `hardware_test.go` with the build tag `hardware`. Read-only checks first. Writes only
  with an explicit environment variable, and they must restore the old state (see `tplinkess/hardware_test.go`).
- Add `docs/drivers/<name>.md`: capabilities, options, mapping from UniFi to the device, limits, recovery.

### Minimal example

```go
package mydriver

import (
	"context"
	"fmt"

	"github.com/dusansimic/unibridge/internal/driver"
	modelv1 "github.com/dusansimic/unibridge/internal/gen/unibridge/model/v1"
)

func init() { driver.Register("my-driver", "Example switch", Open) }

type target struct{ cfg driver.TargetConfig }

var (
	_ driver.Target      = (*target)(nil)
	_ driver.SwitchFacet = (*target)(nil)
)

func Open(_ context.Context, cfg driver.TargetConfig) (driver.Target, error) {
	if cfg.Address == "" {
		return nil, fmt.Errorf("my-driver: address is required")
	}
	return &target{cfg: cfg}, nil
}

func (t *target) Describe(context.Context) (*modelv1.TargetInfo, error) {
	return &modelv1.TargetInfo{
		Name: t.cfg.Name, Driver: "my-driver", Vendor: "Acme", Model: "X1", Mac: "aa:bb:cc:dd:ee:ff",
		Facets: []modelv1.Facet{modelv1.Facet_FACET_SWITCH},
		Units:  []*modelv1.UnitInfo{{Index: 1, Mac: "aa:bb:cc:dd:ee:ff", Facets: []modelv1.Facet{modelv1.Facet_FACET_SWITCH}}},
	}, nil
}

func (t *target) Health(context.Context) error { return nil }
func (t *target) Close() error                 { return nil }

func checkUnit(unit int32) error {
	if unit != 1 {
		return fmt.Errorf("my-driver: no unit %d", unit)
	}
	return nil
}

func (t *target) SwitchInfo(_ context.Context, unit int32) (*modelv1.SwitchInfo, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	return &modelv1.SwitchInfo{
		PortCount: 1,
		Ports:     []*modelv1.PortInfo{{Index: 1, Media: "GE", SpeedCapsMbps: []int32{100, 1000}}},
		Caps:      &modelv1.Capabilities{PortEnable: true},
	}, nil
}

func (t *target) CollectPorts(_ context.Context, unit int32) (*modelv1.SwitchSnapshot, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	return &modelv1.SwitchSnapshot{Ports: []*modelv1.PortState{{Index: 1, LinkUp: true, SpeedMbps: 1000, Enabled: true}}}, nil
}

func (t *target) PlanPorts(ctx context.Context, unit int32, desired *modelv1.SwitchConfig) (*modelv1.SwitchPlan, error) {
	snap, err := t.CollectPorts(ctx, unit)
	if err != nil {
		return nil, err
	}
	// Use diff.Switch(snap.Config, desired) here; drop what the device cannot do.
	_ = snap
	return &modelv1.SwitchPlan{}, nil
}

func (t *target) ApplyPorts(_ context.Context, unit int32, plan *modelv1.SwitchPlan) (*modelv1.ApplyResult, error) {
	if err := checkUnit(unit); err != nil {
		return nil, err
	}
	res := &modelv1.ApplyResult{}
	for i := range plan.GetChanges() {
		res.Results = append(res.Results, &modelv1.ChangeResult{ChangeIndex: int32(i), Error: "not implemented"})
	}
	return res, nil
}
```

## 2. Out-of-process driver

Use this when the driver needs another language, another host, or a privilege that the bridge must not have
(for example raw sockets in a different network).

```
unibridge (driver: remote)  --ConnectRPC-->  driver server (any language)  -->  device
```

### Protocol

The contract is `proto/unibridge/driver/v1/driver.proto` (messages in `proto/unibridge/model/v1/model.proto`).
There are four services. Each RPC mirrors a Go facet method. Requests carry a `unit` index.
The server must answer with an error for a unit that `Describe` does not list, and for a unit without the facet of the
service.

| Service | RPCs |
| --- | --- |
| `TargetService` | `Describe`, `Health` |
| `SwitchService` | `GetSwitchInfo`, `CollectPorts`, `PlanPorts`, `ApplyPorts` |
| `SystemService` | `CurrentSystem`, `PlanSystem`, `ApplySystem` |
| `WirelessService` | `GetWirelessInfo`, `CollectWireless`, `PlanWireless`, `ApplyWireless` |

A facet that the server does not have must answer `CodeUnimplemented`, and `Describe` must not list it.
A server that has the system facet but not the `CurrentSystem` RPC (for example, an older one) also answers
`CodeUnimplemented` for it, and core treats the management VLAN as unknown.
Map a deadline to `CodeDeadlineExceeded`. The plan and apply rules of section 1 are the same.

To refuse a setting in `PlanPorts`, `PlanSystem` or `PlanWireless`, answer `CodeFailedPrecondition` with the error detail
`unibridge.driver.v1.SettingRefused` (`setting`, `reason`). `serve` makes it from a `driver.RefusedError`, and `remote`
makes the `RefusedError` again. Every error without this detail is temporary, also `CodeUnimplemented`:
unibridge tries again, because a proxy that answers HTTP 404 causes the same code.

### Transport and authentication

- A unix socket (`unix:///run/unibridge/my.sock`, mode 0600) or HTTPS. Plain HTTP only for `localhost`.
- The client sends `Authorization: Bearer <token>`. The server must compare it in constant time and answer
  `CodeUnauthenticated` on mismatch. A TCP server must require a token.

### A Go driver as a server

Any in-process driver can run as a server with package `internal/driver/serve`:

```go
err := serve.Run(ctx, serve.Options{
	Listen: "unix:///run/unibridge/sim.sock", // or "0.0.0.0:9443" with TLSCert and TLSKey
	Token:  token,
	Target: target, // any driver.Target
	Logger: slog.Default(),
})
```

`serve.NewHandler(target, token)` returns an `http.Handler` if you want to mount the services yourself.
Facets are found by type assertion; a missing facet is `CodeUnimplemented`.
`internal/...` packages cannot be imported from another Go module, so a driver outside this repository
implements the generated services (from `buf generate` on the proto files) directly.

### Use it from the bridge

The config file (unibridge imports it at the first start, see [deploy.md](deploy.md#targets)):

```yaml
targets:
  - name: lab-sim
    driver: remote
    address: unix:///run/unibridge/sim.sock     # or https://driver-host:9443
    credentials:
      password_env: DRIVER_TOKEN                # used as the bearer token
    options:
      ca_file: /etc/unibridge/driver-ca.pem     # optional, for https
      # insecure_skip_verify: "true"            # only for tests
    units:
      - model: US8
```

Options of the `remote` driver: `token` (or the credentials password), `ca_file`, `insecure_skip_verify`
(default `false`). `Describe` returns the facets of the server, so core uses only those.

### Test it

`internal/driver/remote/remote_test.go` serves a fake `Target` over a unix socket and over TCP and calls it through
the `remote` driver: copy that pattern. Test the token rejection and the `Unimplemented` facet too.

The reference for the behaviour with core is [`internal/core/remote_test.go`](../internal/core/remote_test.go). It runs
the engine with `driver: remote` against a sim driver server on a unix socket. The tests in `core_test.go` that use
`inBothModes` (adoption, held first push, approval, automatic apply, restart, forget) must give the same result with the
driver in process and behind the server. `TestKilledSidecarMakesUnitUnhealthy` stops the server: after
`unhealthy_after` failed polls the unit is unhealthy and the informs stop. When a server listens on the same socket
again, the unit continues without a new adoption.
`TestSIGKILLOfDriverServeMakesUnitUnhealthy` in `cmd/unibridge` does the same with a `unibridge driver serve` process.
