# unibridge

unibridge is a Go daemon that shows non-Ubiquiti devices to a UniFi Network controller as adopted UniFi devices.
For each configured unit it runs a UniFi inform session, reports the state of the real device,
and applies the configuration pushed by UniFi to the real device through a driver.

The first driver is `tplink-ess` for the TP-Link TL-SG108E (V6) switch. A `sim` driver is available for development.
An admin API (ConnectRPC) and a web UI show units, held plans, events and users.

**Status: early development.** Nothing here is ready for production use.

unibridge is not affiliated with Ubiquiti or TP-Link.

## Quick start

All tools come from [mise](https://mise.jdx.dev). Install mise, then:

```sh
mise install            # install the pinned tools
mise run web:install    # install web dependencies
mise run gen            # generate code (buf, sqlc)
mise run dev            # run with the simulated targets in config/dev.yaml
```

Create the first admin user:

```sh
go run ./cmd/unibridge user create --config config/dev.yaml --username admin --admin
```

Other tasks: `mise tasks` lists them. Common ones are `lint`, `test`, `build` and `build:all`.
Ports and the data directory depend on the worktree path (see `scripts/ports.sh`), so several worktrees can run together.

## Configuration

See `unibridge.example.yaml` for a commented example and `docs/architecture.md` for the design.
Hardware notes are in `docs/hardware.md`.

## License

BSD-2-Clause. See `LICENSE` and `THIRD_PARTY_NOTICES.md`.
