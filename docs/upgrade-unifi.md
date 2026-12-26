# Checklist: upgrade the UniFi Network version of the console

unibridge speaks the UniFi inform protocol. A new UniFi Network version can change this protocol or the way the
controller treats devices that are not real Ubiquiti hardware. Run this checklist before you upgrade the
Network application of the UCG Ultra (or any other console that adopts unibridge units).

## Before

- [ ] Read the release notes of the new Network version. Look for: device adoption, inform, device
      attestation or certificate checks, switch port profile changes, changes of `system_cfg` or
      `mgmt_cfg`, a new database format.
- [ ] Check the project issues of unifi-emu and disunified for reports about the new version.
- [ ] Run the dev controller with the **current** version and the e2e test, to have a known good baseline:
      `mise run e2e`.
- [ ] If the new version exists as a dev controller image, run the e2e against it
      (see [dev-controller.md](dev-controller.md), "Upgrade the dev controller version").
      If the e2e fails, do not upgrade the console. Open an issue.
- [ ] Record a replay set with the **current** version, if `testdata/` does not have one for it
      (see "Record a replay set" below). After the upgrade it is too late.
- [ ] Take a UniFi backup of the console (Settings, System, Backups) and download it.
- [ ] Back up the unibridge database: `unibridge db backup` (see [deploy.md](deploy.md)).
- [ ] Write down the adopted units: names, MACs, which ports are protected, the current port profiles.
- [ ] Make sure you can reach the switch another way if management breaks: console cable is not possible on
      the TL-SG108E, so know the factory reset procedure (hold reset 5 seconds) and the default IP.
- [ ] Plan a window in which a short loss of the switch management is acceptable.

## Upgrade

- [ ] Upgrade the Network application only. Do not change the unibridge version in the same step.
- [ ] Watch the unibridge logs and the admin UI events while the controller restarts: the units should
      reconnect (`inform.state connected`) within a few minutes.

## After

- [ ] The controller lists every unit as adopted and connected.
- [ ] The units still report ports, link state and counters.
- [ ] Change a harmless setting in the controller (for example a port name) and check that unibridge holds
      or applies the plan as expected, and that the switch is still reachable.
- [ ] The unibridge events show no new errors (`cfg.error`, `inform.error`).
- [ ] If anything is wrong: stop the unibridge container first (this stops all writes to the switch), then
      restore the console backup. Units that the controller forgot must be adopted again.

## After a successful upgrade

- [ ] Record the new Network version in `docs/hardware.md`.
- [ ] Record a replay set with the new version (see "Record a replay set" below).
- [ ] Update the dev controller image pin (see [dev-controller.md](dev-controller.md)).

## Record a replay set

A replay set has the replies of one Network version. `mise run test:go` plays every `testdata/network-*/` set through
unibridge, so a later change of unibridge cannot break this version without a failed test. How it works:
[architecture.md](architecture.md), "Record mode and replay tests".

| Set | Source |
| --- | --- |
| `testdata/network-<version>/` | The real console (UCG Ultra) |
| `testdata/network-<version>-community/`, `testdata/network-10.6.109/` | The dev controller containers |

From a dev controller container:

```sh
E2E_RECORD=/tmp/ub-record mise run e2e      # NETWORK=10.6 for the other flavour; the set is in /tmp/ub-record/e2e-sw-1
```

From the console. Use a separate unibridge with one `sim` unit and a new database, never the real switch. Work in a new
directory outside the checkout, so that git cannot add the private files (`record/.salt`, `record.yaml`, `record.db`):

1. Use this target. The replay test makes the same unit (`US8`, 8 ports, port 1 protected). Set `inform_url` to the console.

   ```yaml
   controller:
     inform_url: http://192.0.2.1:8080/inform   # the address of the console
   admin:
     listen: 127.0.0.1:18088     # not the port of a unibridge that already runs
   debug:
     record_dir: record          # must not exist yet
   database:
     path: record.db             # must not exist yet
   targets:
     - name: record-sw
       driver: sim
       options: { ports: "8", link_flap: "0" }
       units:
         - { index: 1, model: US8, ports: { uplink: 1, protected: [1] } }
   ```

2. Make an admin user, because the new database has none. Then start unibridge. The log must have the warning
   `the record mode is on`. Log in at `http://127.0.0.1:18088` to approve plans.

   ```sh
   unibridge user create --config record.yaml --username admin --admin
   unibridge run --config record.yaml
   ```

3. Do these steps in UniFi. Wait for two informs (20 s) after each one. Do not restart unibridge.
   1. Adopt the unit. Approve the first push in unibridge.
   2. Set the native VLAN of port 3 to VLAN 10, with VLAN 20 tagged. Approve the plan when it is held.
   3. Forget the unit. Wait for the event `forgotten`.
4. Stop unibridge.

Then make the set:

1. **Read every file before you commit it.** The repository is public, and a pushed secret cannot be taken back. Look for
   passwords, keys, names, public IP addresses, MAC addresses of real clients, and your time zone. Compare with the real values
   too: `grep -rF '<value>' record/record-sw-1`. If a secret is there, correct `internal/redact/fixture.go`, delete the
   recording and record again. Do not edit the files by hand.
2. Copy only the numbered files to `testdata/network-<version>/`. Do not copy `.salt`.
3. Add `set.json` with the source and with the `controller.forget_after` that you used (default 5; `scripts/e2e.sh` uses 2):

   ```json
   {"source": "UCG Ultra, Network 11.1.61, recorded 2027-01-15", "forget_after": 5}
   ```

4. Make the golden file, read it, then run the test without `-update`:

   ```sh
   mise exec -- go test ./internal/core -run 'TestReplay/network-<version>$' -update   # only the new set
   mise exec -- go test ./internal/core -run TestReplay
   ```

   `golden.json` must show the held first push, the VLAN change with its gate reasons, and the forget. If a file has
   `[redacted]`, or a pseudonym such as `id-1a2b3c4d` in a key, where unibridge needs the real text, add the field and
   its form to the lists in `internal/redact/fixture.go` and record again. The unibridge log and events (`unhandled.key`)
   show the real names of the unknown `system_cfg` keys.
5. Forget the `record-sw` device in UniFi if it is still there. Delete the record directory and the database.
