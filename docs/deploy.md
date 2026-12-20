# Deploy unibridge

unibridge runs as one container. The image has the static `unibridge` binary with the admin web UI inside.
It is based on distroless (`gcr.io/distroless/static-debian13:nonroot`), runs as user 65532 and keeps its
SQLite database in the `/data` volume. Images exist for `linux/amd64` and `linux/arm64`.

Image: `ghcr.io/dusansimic/unibridge`. These tags exist:

| Tag | Moves when | Use for |
| --- | --- | --- |
| `X.Y.Z` | never (one release) | production (pin) |
| `stable` | a new non-prerelease `vX.Y.Z` tag is the newest | follow releases |
| `latest` | every commit on `main` that passes CI | testing, not production |

## Why host networking

The TP-Link switch answers every ESCP request with a broadcast to UDP port 29809. The container must see
these broadcasts, and a bridged container network does not forward them. So the compose file uses
`network_mode: host`. Inform to the controller is only outbound HTTP, so host networking costs nothing there.
Consequence: the admin listener (`admin.listen`) binds on the host. Keep it on `127.0.0.1` and put a reverse
proxy with TLS in front of it if you need remote access.

## Firewall

| Direction | Protocol and port | Purpose |
| --- | --- | --- |
| unibridge to controller | TCP 8080 | Inform (`controller.inform_url`) |
| unibridge to switch | UDP 29808 | ESCP requests, management VLAN |
| switch to unibridge | UDP 29809 | ESCP replies (broadcast), management VLAN |
| you to unibridge | TCP 8088 (default) | Admin API and web UI |

The unibridge host needs a leg in the management VLAN of the switch (the broadcast does not cross VLANs).
The controller never connects to unibridge.

## Install

1. Create a directory and copy the files from `deploy/`:
   `compose.yaml`, `unibridge.env.example` (as `unibridge.env`) and `../unibridge.example.yaml` (as `unibridge.yaml`).
2. Edit `unibridge.yaml`:
   - `controller.inform_url`: the inform URL of the controller. The host must be an IP address.
   - `database.path`: keep `/data/unibridge.db`.
   - `admin.listen`: keep `127.0.0.1:8088` unless you know why not.
   - `targets`: one entry per real switch. Credentials are names of environment variables.
3. Put the credentials in `unibridge.env` and run `chmod 600 unibridge.env`.
4. Check the config, then start:

```sh
docker compose run --rm --no-deps --entrypoint /unibridge unibridge config check --config /etc/unibridge/unibridge.yaml   # optional
docker compose up -d        # or: podman compose up -d
docker compose logs -f unibridge
```

The image starts `/unibridge run --config /etc/unibridge/unibridge.yaml`. To run another subcommand,
replace the entrypoint with `--entrypoint /unibridge` (see the next sections).

## First user

The admin UI has no default account. Create the first admin from the command line. The command reads the
password from standard input (a terminal prompts twice; a pipe reads one line). The minimum length is checked.

```sh
docker compose run --rm --no-deps -i --entrypoint /unibridge unibridge \
  user create --config /etc/unibridge/unibridge.yaml --username admin --admin
```

Both commands use the same `/data` volume, so the new user is in the same database.
Then open `http://127.0.0.1:8088` and sign in.

## Health

The image is distroless: no shell and no curl. The binary has no `healthcheck` subcommand, so the compose file
has no `healthcheck`. The restart policy (`unless-stopped`) restarts the process when it exits. From the host:

```sh
curl -fsS http://127.0.0.1:8088/healthz
```

Use that URL in your monitoring.

## Upgrade

1. Back up the database (below).
2. Change the image tag in `compose.yaml` (or pull `:stable`).
3. `docker compose pull && docker compose up -d`.

The binary applies database migrations when it starts. Do not downgrade after a migration: restore the backup
and use the old image together.

Before you upgrade the UniFi Network version of the console, read [upgrade-unifi.md](upgrade-unifi.md).

## Backup

`unibridge db backup` makes a consistent copy of the SQLite database while the service runs.
The output file must not exist.

```sh
docker compose exec unibridge /unibridge db backup --config /etc/unibridge/unibridge.yaml --out /data/backup-$(date +%F).db
```

`exec` needs a running container; because the image has no shell, build the file name on the host as above.
Copy the file out of the volume (`docker cp` or a bind mount) and keep it off the host. To restore: stop the
service, put the file in the volume as `unibridge.db`, remove `unibridge.db-wal` and `unibridge.db-shm`, start.

The database holds the unit identities and inform keys. Without it, the controller sees every unit as a new
device and you must forget and adopt them again.

## Rootless podman

The same compose file works with `podman compose`. On SELinux hosts the `:z` flag on the config mount relabels
the file. Rootless podman with host networking works for ESCP, because UDP port 29809 is above 1024.
