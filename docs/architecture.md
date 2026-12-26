# Architecture

unibridge is one static Go binary with an embedded web UI. It talks to a UniFi Network controller
by the inform protocol and to real devices through drivers.

```
UniFi Network  <--inform (HTTP, AES-GCM)--  unit session  <-- reconciler --> driver --> device
                                              |  ^                              ^
                                              v  |                              |
                                          snapshot cache <-- collector ---------+
Admin UI (React) <--ConnectRPC--> admin API --> store (SQLite)
```

## Packages

| Path | Purpose |
| --- | --- |
| `cmd/unibridge` | CLI: `run`, `config check`, `user create`, `db backup`, `driver`, `dev`, `version` |
| `internal/config` | YAML config, `${VAR}` expansion, defaults, validation |
| `internal/targets` | The target config in the database: import from the YAML file, checks, safety changes, edits |
| `internal/secretbox` | Encryption of the stored secrets with a key file |
| `internal/controller` | The optional connection to the API of the UniFi Network application: storage, key rules |
| `internal/unifiapi` | Client of that API: API key, certificate pin |
| `internal/seed` | [Seed](#seed): copies the port config of a switch into the controller before the first push |
| `internal/driver` | Registry, `Target`, `SwitchFacet`, `SystemFacet`, `WirelessFacet` interfaces |
| `internal/driver/{sim,tplinkess,linuxbridge,mikrotik,openwrt,remote,serve}` | Drivers and the remote driver adapter and server |
| `internal/driver/serve/servecmd` | The command `driver serve`, for `unibridge` and `unibridge-agent` |
| `cmd/unibridge-agent` | Small binary for OpenWrt devices: only `driver serve` with the drivers `openwrt` and `linux-bridge` |
| `internal/class` | `system_cfg` router and parsers, inform payload builders, commit errors |
| `internal/gate` | Safety gate rules |
| `internal/model/diff` | Diff helpers: current config to desired config as `Change` list |
| `internal/core` | Runtime: units, collector, reconciler, health, events |
| `internal/frontend/inform` | Inform session runner on `oddparts.dev/unifi-emu` |
| `internal/store` | Store interface and SQLite implementation (sqlc, goose) |
| `internal/admin` | ConnectRPC handlers, auth, sessions, SPA embed |
| `internal/logging` | Log format, level and masking of the known secrets for the binary |
| `internal/redact` | Secret masking for logs, events, fixtures and the API |
| `internal/record` | Record mode: writes redacted inform round trips for the replay tests |
| `proto/unibridge` | Protobuf contracts: `model`, `driver`, `admin` (v1) |
| `web/` | Vite React SPA |

## Unit runtime

The UniFi model of a unit decides its kind: a switch (`usw`) or a wireless access point (`uap`, experimental, see
[wireless.md](wireless.md)). Each unit has three loops.

- **collector**: every `poll` it reads the device through the driver and stores a snapshot.
  After `unhealthy_after` failures the unit is unhealthy. One success makes it healthy again.
- **inform**: a session on `inform.NewSessionWith`. It reads only cached data. It stops while the unit is unhealthy,
  so the controller shows the unit as disconnected.
- **reconciler**: on a pending config push it reads the capabilities of the driver again, parses `system_cfg`, removes
  protected ports, asks the driver for a plan, runs the safety gate, then applies the plan or holds it. It saves every
  plan and its result.

The `system_cfg` of an access point has the Wi-Fi keys. unibridge keeps it only in memory: the stored inform state of a
wireless unit has no `system_cfg` and the version `?`. After a restart the unit changes between the versions `?` and `0`
until the controller sends the push again, see [wireless.md](wireless.md). Core masks the keys of each push of the
process in every text of a driver, and gives them to the log before the driver gets them.

### Errors from the driver while planning

- **Refused** (`driver.RefusedError`, permanent): the setting goes to `commit_errors` and to the plan, and the rest of the
  push is planned. A refused system setting does not stop the port changes. Refused port settings are refused together,
  because they depend on each other. Then the management VLAN is not changed either, and the push does not count as the
  first push for the safety gate. The same is true for refused Wi-Fi settings of an access point, and for a push of an
  access point that has no Wi-Fi settings or changes nothing.
- **Every other error** (temporary): nothing of the push is planned. unibridge tries again after 30 seconds and doubles
  the delay with each failure, up to 5 minutes. A new push starts again at 30 seconds. When an
  unhealthy unit becomes healthy, unibridge tries again at once. Only the first failure of a push
  makes an `error` event. The log has each failure.

## VLANs of a port

A port must never carry more VLANs than UniFi says. A push names the VLANs of a port with
`switch.vlan.N.port.M.mode` lines (measured with Network 11.1.61):

| Push | Result |
| --- | --- |
| No line for the port | "Allow All": each VLAN of the push |
| Lines, and not all are `exclude` | The VLANs of the lines |
| Only `tagged` (and `exclude`) lines: native network "none" | The port gets its tagged VLANs and drops untagged frames. A driver without the capability `port_tagged_only` gives a commit error for `switch.port.N.pvid`, and the port gets its tagged VLANs all the same. There is no error when the push disables the port. A driver without `vlan_8021q` gives the error when VLAN 1 is `tagged`: the port keeps it untagged. |
| Only `exclude` lines. UniFi sends this for a port with native network "none" when the last network that it allows is deleted. | `no_vlan`: the port carries nothing. A driver without the capability `port_no_vlan` (or without `vlan_8021q`) gives a commit error, and the port keeps its VLANs. |
| Only lines that are refused, for example for a VLAN over the device limit | There is a commit error for each line, and the port keeps its VLANs. |
| `status=disabled` and no line. UniFi sends this when a user disables the port, and also when a user sets native network "none" and blocks all tagged VLANs. | The port is disabled and gets `no_vlan`. A driver without the capability `port_no_vlan` only disables the port, and the port keeps its VLANs. When the driver cannot disable a port, there is a commit error. |
| Port of a LAG. Without VLAN limits, it has no lines. | "Allow All", or the VLANs of the lines. When the LAG is refused, there is a commit error, and the port keeps its VLANs, also when it has lines. This is so when core refuses the LAG, and also when the driver or the device refuses it later: the driver sets the VLANs only when the LAG is in effect (capability `lag_vlans`). For a driver server without this capability, each port of a LAG keeps its VLANs, with a commit error, also when it has lines. When the lines block all VLANs, the row for `no_vlan` above is true. |
| Destination port of a mirror session (`opmode=mirror`). It never has lines, also when the user limits its VLANs. | `no_vlan`: the port only sends copies of frames. A driver without the capability `port_no_vlan` only sets the mirror session, and the port keeps its VLANs. In both cases the gate holds the push when the port carries the management VLAN. When the session is refused (no support, wrong keys, a second session, a protected source port), there is a commit error for the port, and the port keeps its VLANs. |

A push does not enable a disabled port that keeps VLANs that UniFi blocks or did not ask for. This is so for each row
above where the port keeps its VLANs. A port that is disabled and stays disabled has a commit error for
`switch.port.N.status` that gives the reason. For this, unibridge reads the ports before the plan. When the read fails,
unibridge plans the push again later. To open the port, make it a normal port in UniFi first: then the push sets its
VLANs. A port that is enabled stays enabled.

A port with only tagged VLANs is not such a port, also when the driver does not have `port_tagged_only`: it leaves its old VLANs
and only its PVID is not certain. So a push can enable it, with the commit error. Without this, a trunk port that UniFi disables
could not be enabled again.

## Safety gate

| Rule | Hold when |
| --- | --- |
| `first-push` | The first `system_cfg` after adoption, after a new target, or after an edit of a port, the device or the identity |
| `wide-change` | The plan changes more than `gate.max_ports` ports (default 2) |
| `mgmt-path` | The plan changes PVID or membership of the management VLAN, disables a port that carries it or makes it a mirror port, makes, changes or removes a LAG with a port that carries it, deletes it, or changes the management VLAN itself, or a change has the tag `mgmt-path` |
| `vlan-removal` | The plan deletes a VLAN that a port uses |
| `vlan-mode` | A change has the tag `vlan-mode-change` (the device is not in 802.1Q mode; the switch resets its VLAN table). `gate.auto_approve` cannot skip this rule |
| `country` | The plan changes the Wi-Fi country. `gate.auto_approve` cannot skip this rule |

The uplink port is always protected: unibridge adds it to `ports.protected` when it is not listed, and
`protected` defaults to `[uplink]`. A target without a system facet (for example `tplink-ess`) accepts the NTP,
timezone and syslog keys as no-ops. It refuses only a management VLAN other than 1 or the current one.

The device is the source of truth for the management VLAN of the `mgmt-path` rule. unibridge reads it with
`CurrentSystem` when the unit starts, before each plan and after each apply:

- When the read fails, unibridge does not plan the push. It tries again later (a temporary error, see above).
- When the driver cannot report the VLAN, the VLAN is unknown. Then the rule holds each PVID and membership change, each
  disable of a port, each new mirror port, each change of a LAG, and each delete of a VLAN that a port uses.
- A target without a system facet and without the `mgmt_vlan` capability (for example `tplink-ess`) has no management
  VLAN setting. The rule uses VLAN 1 for it. If it has the capability but no facet, the VLAN is unknown.

For a LAG, the rule looks at each port of the old and the new LAG, also at a port that stays in it: a static LAG on only one
end of a link can cut the traffic or make a loop. A LAG that is in place and does not change holds nothing. The removal
of a LAG with a protected port does not count, also with an unknown management VLAN, because the driver refuses it. When the
switch or the driver refuses a new or changed LAG that this rule holds, each later push tries it again and waits for approval
too, until the cause is gone: correct the LAG in UniFi, or remove a LAG of the uplink that was made by hand on the switch.
The refused LAG and its ports also count for the `wide-change` rule in each of these pushes.

The `mikrotik` driver finds the management VLAN from the IP address that it connects to, and reports 0 (unknown) when
it cannot, for example behind NAT (see [drivers/mikrotik.md](drivers/mikrotik.md#management-vlan)).

A change to a protected port is refused and reported in `commit_errors`. When a push has only refused settings,
there is no plan, and the `plan.applied` event lists them. Unsupported keys are refused and saved as unhandled keys. A held
plan stays held until an admin approves it, another push supersedes it, the controller goes back to the applied push, or
the controller forgets the unit. A restart or an edit that loosens the gate does not release it.
Rules in `gate.auto_approve` are skipped (except `vlan-mode` and `country`).

A push is its `cfgversion` and the SHA-256 of its `system_cfg`. The controller can send other content with the same
`cfgversion` (measured with Network 11.1.61: a change was undone while the push was held, and the controller restarted),
so unibridge compares both:

- Other content is always planned again, also when the version or the changes are the same. The new plan supersedes the
  held plan, and the safety gate checks it. Only when the controller goes back to the push that is
  already applied, nothing is pending: there is no new plan, and the held plan is superseded.
- An approval is for the content of the plan. When the pending push has other content, unibridge refuses the approval
  (`ErrStalePlan`), writes nothing and plans the new content. It checks this again directly before the first write.
- When the content changes while unibridge applies a plan, only the old content is on the device. unibridge plans the push
  that is pending then. It reports the version of the old content only when the pending push has another version and it is
  not the first push after an adoption.
- When the controller goes back to the applied push while unibridge applies a newer one, the device has the newer config.
  So the unit reports the newer version (or `0`, when both have the same version), and the applied push is pending again.
  It gets a plan and goes through the safety gate, as each other push. The controller does not need to send it again.

## Apply

An apply that has started always ends with a result, and the result is saved:

- It has its own time limit (60 seconds for the writes). It does not end when the approval request ends, for example
  because the browser tab closes. A request that ends before the first write starts no apply.
- unibridge saves the result first, and marks the push as applied after that. When the result cannot be saved, unibridge
  keeps it in memory, tries again every 30 seconds, and does nothing else with the unit before it is saved.
- A push does not go on while its older held plan cannot be superseded. unibridge tries it again after 30 seconds, or after
  the longer delay when the planning of this push failed before.
- Before the first write, unibridge saves in the session state which push it writes. When the controller goes back to the
  applied push later, unibridge knows by this mark that the device can have other content, also after a restart or when
  the process was killed in the middle. When the mark cannot be saved, the apply does not start.
- A shutdown waits 5 seconds for a running apply, then it interrupts the writes. The plan is then `failed`, but the push
  is not marked as applied: the next start plans it again. When the controller goes back to the applied push then, the
  unit reports the version `0` (or `?` when the push that the controller wants has the version `0`), because the device has
  only a part of the newer push. No apply starts after the start of a
  shutdown, and an approval that still plans ends at once. After 10 seconds unibridge ends also when a driver ignores the
  interruption. That apply has no result then, as when the process is killed.
- An edit of a target waits for a running apply and saves its result first. When the result cannot be saved, the edit fails
  and the old config starts again with the result, which is saved later.
- When the process is killed during an apply, there is no result. The push is still pending then, and the next start plans
  it again.

## Config of the targets

The database holds the targets. The config file holds only the settings that unibridge needs to start: `controller`,
`admin`, `database`, `events`, `debug` and `log`.

- **Import**: at a start without an import in the database, unibridge imports the `targets` of the file, one time. All of
  them must be able to start, else the start fails and nothing is imported. After that the block is ignored, with a
  warning. The first target that an admin creates also counts as the import.
- **Edits**: the admin API (`ConfigService`, admins only) creates, replaces and deletes targets. Each write needs the
  current `etag`, so that one editor does not overwrite another. An edit restarts only the units of that target. It waits
  for a running apply to finish. When a driver does not stop in time, the edit fails and nothing is
  saved. The target does not run until its driver ends, then the old config starts again.
- **Safety changes**: an update that changes the uplink, the protected ports, the port map, the driver, the address, an
  option, the model, MAC or serial, or that makes the gate looser, or that removes a unit, needs `confirmed`. After a
  change of a port, of the device or of the identity, the next push of the unit counts as a first push: the gate holds
  it, but not when the gate is off or when `first-push` is in `auto_approve`. The adoption stays, except when the unit
  gets another MAC address. A delete always needs `confirmed`. A new unit needs it when its gate does not hold the first push:
  after a delete, a unit with the same id gets the old adoption back, and with it a push that was held.
- **Broken target**: a stored target that cannot be used (for example a variable is not set, or the key file is
  missing) does not stop unibridge. Its units show the error and do nothing. It can be edited and deleted. When the
  problem is solved, a save without a change starts the target.
- **Events**: `config.imported`, `config.created`, `config.updated` and `config.deleted` name the target, the user and
  the changed fields. Each one is written in the transaction of its change. They never have a secret value, and no value
  of an address or an option, because all users can read events.
- **Web UI**: an admin does these edits on the "Configuration" page. It asks before a safety change and never shows a
  stored secret value.

## Controller API

unibridge does not need the API of the UniFi Network application: it talks to the controller by the inform protocol.
An admin can add one connection to that API, to prepare the config of a new switch. There is none by default, and
nothing connects by itself. unibridge writes to it only for a [seed](#seed) that an admin applies.

- **Admin API**: `ControllerService`, admins only. `SaveController` does not connect. `TestController` connects with the
  values of the request. `GetControllerCertificate` makes only a TLS handshake: no HTTP request and no key.
- **Storage**: one row in the database, with an `etag` as for the targets. The API key is a reference to an environment
  variable, or a value that is sealed with the key file of the stored secrets. The API never returns it. The sealed value
  is bound to the address and the fingerprint: a change of the row in the database cannot send the key to another host.
- **Stored key**: `stored: true` works only with the address and the fingerprint that were saved with the key. Else the
  key must be entered again, so a stored key never goes to another host or through a weaker certificate check.
- **TLS**: 1.2 or newer. With a fingerprint, unibridge accepts only the certificate with that SHA-256, on each
  connection. Without one, the certificate must be valid for the CAs of the system and for the address. The client uses
  no proxy and follows no redirect.
- **Errors**: an error never has the key, a header or a response body of the console.
- **Events**: `controller.saved` and `controller.deleted` name only the user, because all users can read events. Each one
  is written in the transaction of its change.

### Seed

After adoption the controller has its default config for the switch, so its first push wants to change a switch that has
VLANs. A seed copies the port config of the device into the UniFi config of that device before the first push. Then the
push changes nothing or only little. It is optional: an admin makes a plan, reads it and applies it (`SeedService`,
admins only; the package is `internal/seed`).

**What it writes.** Only these two requests, in the configured site and for the device with the MAC of the unit:

- `POST rest/networkconf`: a VLAN-only network for each missing VLAN that the admin selected.
- `PUT rest/device/<id>`: `port_overrides`, one request for all ports.

An existing network is never changed, nothing is deleted and nothing is rolled back. A protected port (also the uplink) is
never written. Unknown fields of an override and the overrides of other ports stay as they are.

**When.** Only for an adopted unit whose first push is not on the device. The whole call holds the lock of the unit
(`core.Engine.BeforeFirstPush`), so no push is applied during a seed. The seed does not change the safety gate or a held
plan: the controller sends a new push after the write, and the gate holds it as each first push. A gate that is off, or
that has `first-push` in `auto_approve`, applies that push. The plan says so (`first_push_held`), and the UI shows a
warning.

**Plan.** unibridge reads the config of the device from the driver, and the networks and the overrides from UniFi. It
shows the changes from the UniFi config to the device config, in device port numbers, and each write with its fields. A
port that differs and cannot be copied is listed with the reason, for example a port profile, a voice network, a LAG, a
mirror, half duplex, a VLAN without a network, or a UniFi config that unibridge cannot read. Port names, mirror, LAGs
and system settings are never copied. The controller sends a port without a VLAN as a disabled port. Thus a UniFi port
that blocks all VLANs counts as disabled, and an enabled device port without a VLAN cannot be copied. The port request
sends the overrides of all ports, and UniFi replaces the id of a network that does not exist. So when a port that the
seed does not change has such an id, no port is written, and the plan names that port.

**New networks.** UniFi stores the networks that a port with a custom list does **not** carry. About 0.1 seconds after a
new network, UniFi adds it to that list on all devices, so that these ports do not carry it (measured on 10.6.109 and
11.1.61). This job replaces all overrides of a device, as the request of the seed does. Thus the plan does not count a
new network on a port that has a custom list already, and unibridge waits 3 seconds between the last new network and the
port request, and 3 seconds before it reads the ports back. UniFi sends a disabled network to a switch as an enabled
one, so the plan makes no difference between them.

**Apply.** The plan has a digest of all that the admin sees and all that is written, and the etag of the connection.
unibridge makes the plan again and writes only when the digest is the same. Before the port request it reads the
networks and the device again, and stops when a network (not only its name) or a port that it writes is not as in the
plan. After the request it reads the device again and compares, because UniFi can change a value without an error.

**Result.** The seed is stored before the first write. Before each request its writes are stored as `unknown`, so a stop
of unibridge leaves a true record. Each write ends as `done`, `failed`, `unknown` (sent, without a usable answer: it can
be written or not) or `skipped` (not sent). The first failure stops the seed. The end of the request of the admin stops
it only before the first write. All of it has a time limit of 60 seconds, and no write starts after the start of a
shutdown. A seed that ran when unibridge stopped is `interrupted` after the next start. The next plan of the unit does the same
with a record whose last save failed.

**Events**: `seed.applied` and `seed.failed` have the unit, the user and the counts of the writes, and no name of a
network. The last one is written in the transaction of the result.

## Record mode and replay tests

With `debug.record_dir`, unibridge writes one file for each inform and its answer to `<record_dir>/<target>-<index>/`,
for example `0007-setparam.json`: the sent payload, the HTTP status and the decrypted reply. An inform without an answer
has the status 0, and the first file after a restart of unibridge has `restart`. A file has `cfg_waiting` when a config
push was not applied yet at the time of the answer, for example because its plan was held. The mode is off by default, and
unibridge logs a warning at start when it is on.

- `redact.Fixture` masks the data before the write. It has lists of the known fields and of the form that their values can
  have. Everything else is masked: the values of unknown fields, and values of another form. Plain words such as `enabled`
  stay under a known field. MAC and IP addresses, host names, port names, UUIDs, time zones, unknown field names and
  unknown parts of a `system_cfg` key become pseudonyms that stay the same in one record directory. The file `.salt` in
  that directory makes them. Keep it private. Only the time zone UTC stays readable, because another one, or an NTP pool
  such as `europe.pool.ntp.org`, shows the region of the console.
- A separate goroutine writes the files, so the inform loop never waits. A round trip that cannot be written is lost,
  and its number is missing. A loss just before a restart is not visible in the numbers. The files have mode 0600. The
  recording stops after 9999 files for a unit.

`TestReplay` in `internal/core` plays each `testdata/network-*/` set through the inform session, the reconciler and the
`sim` driver, without timers and without a network. It compares the state of the unit (`cfgversion`, adoption, commit
errors) with each recorded inform, and the plans before and after the approval, gate reasons, commit errors and events
with `golden.json`. It approves a held plan before the first inform that has its version and no `cfg_waiting`. It fails
when a number is missing, when a file has a value that the redaction would mask, or when a value that the session needs
is masked. To record a set, see [upgrade-unifi.md](upgrade-unifi.md).

## Forget

When an admin forgets a unit, the controller sends `setdefault` one time, as the reply to the next inform. The unit
goes back to pending adoption: unibridge writes a `forgotten` event with the reason `setdefault`, drops the held plan
and clears the first-push mark. The mark is cleared at once, also during an apply. The result of that apply is saved, but
it does not mark a push of the next adoption as applied.

The unit can miss that reply. A network error can lose it, and a controller restart before the next inform drops it.
Then the controller refuses every inform with the old key. This is what the controllers do (measured with the
containers in [dev-controller.md](dev-controller.md)):

| Situation | Network 11.1.61 | Network 10.6.109 |
| --- | --- | --- |
| First inform after the forget, also when unibridge was stopped during the forget | 200 with `setdefault` | the same |
| Each later inform with the forgotten key | 400, empty body | the same |
| Inform with the default key after the forget | 404 (pending adoption) | the same |
| Adopted unit with a hostname in `inform_url` | 400, empty body | the same |
| Controller restarts | connection error, then 200 | 503, then 200 |

The `unifi-emu` library reports one difference for the older Network 10.6.106: informs with the default key get a 400
for about a minute after the forget, then 404. A pending unit does not count these replies.

After `controller.forget_after` HTTP 400 replies in a row (default 5, minimum 2) unibridge does the same reset with
the reason `http-400`, and informs again at once. A false reset drops a working adoption, so a 400 counts only when:

- the unit is adopted and does not use the default key;
- the reply has no body (a body names another cause, for example `invalid inform_ip`);
- the reply did not come through an HTTP redirect;
- the host of the inform URL is an IP literal. The controller itself can set a hostname with `set-adopt`.

Any other result starts the count again.

The controller refuses a forget with `api.err.DeviceBusy` while the unit is in state 5 (provisioning), thus while its
first push is held.

## Unit identity

- `model`: UniFi model profile, for example `US8`. The profile needs at least as many ports as the device.
- `mac: auto`: the device MAC with the locally-administered bit set. Fallback: first 6 bytes of SHA-256 of `target/index`.
  When the driver reports no MAC, the unit keeps the last MAC that it had, also after an edit from a fixed MAC to `auto`.
- `serial: auto`: 12 upper-case hex characters of the unit MAC. A serial must have 12 characters or less.
- A new MAC (from the config or the device) is a new device for the controller, and so is a unit whose model changes
  between a switch and an access point. unibridge resets the adoption and the first-push mark, drops the held plan and
  writes a `forgotten` event with the reason `new-mac` or `new-kind`.
- `inform_url` must be an IP literal. unibridge does not send UniFi L2 discovery packets.

## Drivers

In-process drivers register with `driver.Register` and implement `Target` plus the facets they support.
`Plan*` methods never write. `Apply*` methods are idempotent and refuse changes to protected ports.
A remote driver is a `Target` that forwards calls over ConnectRPC (`unibridge.driver.v1`) to a driver server
(`unibridge driver serve`).

## Data

SQLite (`modernc.org/sqlite`, no cgo) with WAL mode, one writer connection and a reader pool.
Migrations are goose files in `db/migrations/sqlite`, embedded in the binary and run on start.
Queries are sqlc files in `db/queries/sqlite`. Timestamps are Unix milliseconds. JSON is stored as text.
A secret of a target is a reference to an environment variable, or a value that is stored encrypted (AES-256-GCM) with
the key in `<database path>.key`. The same is true for the API key of the [controller API](#controller-api). The API
never returns a secret value. The inform auth key is a secret and is redacted in
the API. The table `seeds` keeps each [seed](#seed) with its writes and changes.

## Admin

Passwords use argon2id. A session is a random 32-byte id; the database stores only its SHA-256.
The cookie is `HttpOnly`, `Secure`, `SameSite=Strict`. Sessions have an absolute and an idle lifetime.
An admin can revoke any session.

## Worktrees

`scripts/ports.sh` derives all ports, the instance id and the data directory from the worktree path,
so several worktrees run at the same time without collisions.
