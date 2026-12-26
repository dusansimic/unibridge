# unibridge

unibridge is a Go daemon that shows non-Ubiquiti devices to a UniFi Network controller as adopted UniFi devices.
For each configured unit it runs a UniFi inform session, reports the state of the real device,
and applies the configuration pushed by UniFi to the real device through a driver.

The first driver is `tplink-ess` for the TP-Link TL-SG108E (V6) switch. The driver `mikrotik` is for MikroTik switches
with RouterOS 7; nobody has tested it on real hardware yet. A `sim` driver is available for development.
Wireless access point units are experimental, see [`docs/wireless.md`](docs/wireless.md).
An admin API (ConnectRPC) and a web UI show units, held plans, events and users.

**Status: early development.** Do not use it on a network you cannot reach without it.
unibridge is not affiliated with, endorsed by or sponsored by Ubiquiti Inc., TP-Link or MikroTik.
"UniFi" and "Ubiquiti" are trademarks of Ubiquiti Inc. "TP-Link" is a trademark of TP-Link Corporation Limited.
"MikroTik" and "RouterOS" are trademarks of SIA Mikrotikls.

## Quick start (demo with simulated devices)

All tools come from [mise](https://mise.jdx.dev). No real switch and no real controller is needed.

```sh
mise install                      # install the pinned tools
mise run web:install              # install web dependencies
mise run build                    # build the web UI into the binary: dist/unibridge
```

Create the first admin user (the password is read from a terminal prompt, or one line from stdin).
The demo uses `config/dev.yaml`:

```sh
mise exec -- dist/unibridge user create --config config/dev.yaml --username admin --admin
```

Start the fake controller, two simulated switches and a simulated access point:

```sh
mise run dev:demo
```

Open the admin UI at the address that the task prints (`http://127.0.0.1:<port>`, the port depends on the
worktree path, see `scripts/ports.sh`). Log in, then look at the unit list. The fake controller adopts the
units and pushes a demo config. The first push of each unit is held: open the plan and approve it.

For UI development run `mise run web:dev` (Vite dev server with a proxy to the admin API).
`mise tasks` lists all tasks. Common ones are `lint`, `test`, `build`, `build:all`, `e2e`.

The Playwright tests need a browser: `mise exec -- pnpm --dir web exec playwright install chromium`. Then
`mise run test:ui` runs them with a mock API, and `mise run test:ui:real` runs them against the built binary with
simulated devices. CI runs both.

## Feature status

| Area | Status |
| --- | --- |
| Inform session, adoption, state report (UniFi Network 10.6 and 11.1) | works, tested with real controllers in containers (`mise run e2e`) |
| `sim` driver | works |
| `tplink-ess` driver (TL-SG108E V6): VLAN, PVID, port enable, speed, mirror, static LAG | works in unit tests and on the author's switch; read `docs/drivers/tplink-ess.md` first |
| `linux-bridge` driver (Linux bridge or DSA switch): VLAN, PVID, port enable | works with a kernel bridge in tests; **not tested on real switch hardware**, read `docs/drivers/linux-bridge.md` first |
| `mikrotik` driver (RouterOS 7): VLAN, PVID, port enable, management VLAN read | **not tested on real hardware**; works with a fake device and RouterOS CHR in a VM; read `docs/drivers/mikrotik.md` first |
| `openwrt` driver (Wi-Fi of an OpenWrt access point) and the small `unibridge-agent` binary | works in an OpenWrt VM with simulated radios; **not tested on a real access point**, read `docs/drivers/openwrt.md` first |
| Safety gate: plans are held for approval (first push, wide change, management VLAN path, VLAN removal, VLAN mode change, Wi-Fi country change) | works |
| Wireless units (UniFi access point models): WLANs, radios, clients | **experimental**; not tested on a real access point, see `docs/wireless.md` |
| Protected ports (the uplink is always protected) | works |
| Admin API, sessions, users, event stream | works |
| Web UI (units, plans, events, targets, users) | works, still changing |
| Remote driver and `unibridge driver serve` (unix socket or TCP with token and TLS) | works |
| SQLite storage with migrations, backup command | works |
| Targets in the database, edited with the admin API (imported from the config file at the first start) | works in tests, new |
| Container image (amd64 and arm64) | works, see `docs/deploy.md` |
| Debian package with systemd service (amd64 and arm64) | works in tests; not yet tested on a real Raspberry Pi, see `docs/deploy.md` |
| Other drivers | not yet; see `docs/adding-a-driver.md` |
| Routers, PoE, port statistics beyond packet counters | not yet |
| OAuth login, Postgres storage | not yet |
| Re-adoption flow tested end to end against a real controller | not yet |

## Safety notes

- unibridge changes the configuration of a real switch. A wrong VLAN setting can cut the management path.
- The uplink port is always protected. unibridge refuses any change to a protected port, even if you do not list it.
- The first config push after adoption is always held. Read the plan before you approve it.
- A plan that changes many ports, the management VLAN, removes a used VLAN, switches the VLAN mode
  of the switch or changes the Wi-Fi country is held too. The VLAN mode and country rules cannot be switched off.
- Credentials in the config file are names of environment variables, never the secrets themselves. A secret that an admin
  stores with the admin API is encrypted in the database, see [`docs/deploy.md`](docs/deploy.md#stored-secrets).
- Keep the admin listener on `127.0.0.1`. Use a TLS reverse proxy for remote access and set
  `admin.secure_cookies: true`.
- Try new things against the simulator and the dev controller first (`mise run e2e`).

## Documentation

- Architecture: [`docs/architecture.md`](docs/architecture.md)
- Configuration: [`unibridge.example.yaml`](unibridge.example.yaml); targets: [`docs/deploy.md`](docs/deploy.md#targets)
- Wireless units: [`docs/wireless.md`](docs/wireless.md)
- Deploy with a container or a Debian package: [`docs/deploy.md`](docs/deploy.md)
- Make a release: [`docs/releasing.md`](docs/releasing.md)
- Dev controller and e2e test: [`docs/dev-controller.md`](docs/dev-controller.md)
- Hardware notes: [`docs/hardware.md`](docs/hardware.md)
- Drivers: [`docs/drivers/tplink-ess.md`](docs/drivers/tplink-ess.md), [`docs/drivers/linux-bridge.md`](docs/drivers/linux-bridge.md),
  [`docs/drivers/mikrotik.md`](docs/drivers/mikrotik.md), [`docs/drivers/openwrt.md`](docs/drivers/openwrt.md)
- Write a driver: [`docs/adding-a-driver.md`](docs/adding-a-driver.md)
- Upgrade the controller: [`docs/upgrade-unifi.md`](docs/upgrade-unifi.md)

## License

BSD-2-Clause. See `LICENSE` and `THIRD_PARTY_NOTICES.md`.
