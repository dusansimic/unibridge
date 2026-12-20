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
- [ ] Record new replay fixtures from the console if the project has a recording mode for it
      (`testdata/network-<version>/`).
- [ ] Update the dev controller image pin (see [dev-controller.md](dev-controller.md)).
