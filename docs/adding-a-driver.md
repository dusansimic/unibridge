# Adding a driver

A driver connects unibridge to one kind of real device. It reads the device state and writes planned changes.
unibridge core knows the UniFi side only. The driver knows the device side only. Two kinds exist:

- an **in-process driver**: a Go package in this module, registered in `init()`;
- an **out-of-process driver**: a separate program that speaks the ConnectRPC driver services. unibridge reaches it with
  the `remote` driver.

Existing examples: `internal/driver/sim` (simulated switch), `internal/driver/tplinkess` (real switch, see
[drivers/tplink-ess.md](drivers/tplink-ess.md)), `internal/driver/linuxbridge` (kernel bridge, see
[drivers/linux-bridge.md](drivers/linux-bridge.md)), `internal/driver/remote` and `internal/driver/serve`.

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

Rules:

- Implement a facet only if the device supports it. Core uses only the facets that `Describe` lists for the
  target. It does not read the facets of a unit, so each unit must support each facet of the target.
- `Describe` returns `TargetInfo`: vendor, model, firmware, MAC (lower-case, colons) and the units. Unit
  numbers start at 1, as `units[].index` in the config does: core passes that number to the driver. Most devices have
  one unit with index 1. Every method that takes a `unit` must refuse a unit that does not exist, before all other work.
- `SwitchInfo` returns the port list and `Capabilities`. Set a capability to true only if you can read **and** write it.
  Core refuses UniFi settings that the capabilities do not cover. Hardware facts (port count, table size) do not
  change: read them once.
- `CurrentSystem` reads the system settings from the device and never writes. The safety gate uses its `mgmt_vlan` to
  hold changes that can cut the management path. Return the VLAN that carries the management traffic now, not the
  last value that unibridge applied. Return 0 if the driver does not know it, never a guess. If the driver cannot read
  the settings, return an error that matches `errors.ErrUnsupported`. In both cases core holds each PVID and membership
  change for approval. After any other error core does not plan the push and tries again later.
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
   - Never return `RefusedError` for a failed read or write: core would drop the push. The same applies to a port that
     does not exist: the port number comes from the config of unibridge, and the push must wait until that is correct.
   - `Plan*` must accept the settings that the device has now. The conformance test checks this, so it fails for a driver
     that always refuses, also with `errors.ErrUnsupported`.
3. **`Apply*` is idempotent.** Read the device first and skip what is done. Applying the same plan twice must write
   nothing the second time. A plan without changes is valid: write nothing and return no results.
4. Apply returns one `ChangeResult` per change, in order: `ok`, or `error` with a reason. A failed change must not
   stop the other changes unless they depend on it.
5. Use a safe order. For a VLAN switch: create VLANs, memberships, PVIDs, port settings, mirror and LAG, then delete
   VLANs. Do not remove something that is in use.
6. **Read back at the end** and mark a change as failed when it is not in effect.
7. Check that a plan belongs to this device (for example, store the MAC in `Opaque`).
8. If the device replaces whole tables (as ESCP does), compute the full new table from the current one and change only the
   entries in the plan.

### Protected ports

`TargetConfig.ProtectedPorts` are ports that must not change (uplink, management path). The driver **must refuse
writes to them** and must do it even if core is wrong:

- tag changes for a protected port with `protected-port` in `Plan`;
- return an error `ChangeResult` for them in `Apply` and never put them in a write;
- if the device library has a write gate (escp-go has), set it up with the same ports as a second guard.

Core removes protected ports from the desired state before it calls the driver. The driver check is defence in depth.

### Tests

- Call the shared conformance test, package `internal/driver/drivertest`, with an open target and a fake device that
  answers. It checks the unit rule and the facet list. It does not check that a refused `Apply*` writes nothing (see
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
There are three services. Each RPC mirrors a Go facet method. Requests carry a `unit` index.
The server must answer with an error for a unit that `Describe` does not list.

| Service | RPCs |
| --- | --- |
| `TargetService` | `Describe`, `Health` |
| `SwitchService` | `GetSwitchInfo`, `CollectPorts`, `PlanPorts`, `ApplyPorts` |
| `SystemService` | `CurrentSystem`, `PlanSystem`, `ApplySystem` |

A facet that the server does not have must answer `CodeUnimplemented`, and `Describe` must not list it.
A server that has the system facet but not the `CurrentSystem` RPC (for example, an older one) also answers
`CodeUnimplemented` for it, and core treats the management VLAN as unknown.
Map a deadline to `CodeDeadlineExceeded`. The plan and apply rules of section 1 are the same.

To refuse a setting in `PlanPorts` or `PlanSystem`, answer `CodeFailedPrecondition` with the error detail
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
