# Deploy unibridge

You can run unibridge in two ways:

- As one container, from the [container image](#container-image).
- As a systemd service, from the [Debian package](#debian-package). Use it, for example, on a Raspberry Pi 3
  with a 64-bit OS.

The next six sections apply to both. Before you upgrade the UniFi Network version of the console, read
[upgrade-unifi.md](upgrade-unifi.md).

## Targets

unibridge keeps the targets (the switches and their units) in its database. An admin changes them in the admin UI or with
the admin API, and unibridge restarts only the units of that target. You do not need to restart unibridge.

The config file keeps the settings that unibridge needs to start: `controller`, `admin`, `database`, `events`, `debug`
and `log`.

### Import from the config file

At the first start with an empty database, unibridge imports the `targets` of `unibridge.yaml`, one time. If one target
cannot start (for example a variable is not set), the start fails and nothing is imported.

The import keeps these references: `username_env`, `password_env`, and an option with a secret name such as `token` whose
value is only `${VAR}`. The variable must stay in the environment of unibridge. unibridge stores all other values as they
are at the import, also the values of other `${VAR}`. It stores other secret values encrypted.

After the import, unibridge ignores the block and writes a warning at each start. Remove the block from the file. Until
you do that, the file must still be valid: a `${VAR}` without a value in the block stops the start.

`unibridge config check` checks only the file. It does not check the targets in the database. Problems of those targets
are in the log and in the admin UI.

### Upgrade from a version with targets in the file

1. Back up the database.
2. Keep your `unibridge.yaml` and environment as they are, then upgrade and start unibridge. It imports the targets.
   The adoption of the units stays.
3. Make sure that the log has no `target cannot start` error. Then remove the `targets` block from the file.

If you go back to an older version, it uses the targets of the YAML file again. Changes that you made in the admin UI are
not in the file. Keep a copy of the block until you are sure that you do not go back.

### Stored secrets

A password or a token that you enter in the admin UI (or that the import found as a value in the file) is stored
encrypted in the database. The key is in the file `<database path>.key`, for example `/data/unibridge.db.key`.
unibridge creates it with mode 0600 when it stores the first secret. The API never returns a secret value.

Know these risks:

- A person who can read the database and the key file can read the passwords. The encryption protects a copy of the
  database without the key, for example a backup.
- A backup does not have the key. Copy the key file too and keep it apart from the backup, or enter the secrets again
  after a restore. Without the correct key, the targets with stored secrets do not start until you enter them again.
- An admin of the UI can change the address of a target and so send the stored password to another host. Make only
  people admins who can know the device passwords. An environment variable does not prevent this: an admin can also use
  its name for another target.

If you do not want stored secrets, use environment variables.

## Controller API

This is optional. unibridge works without it. With it, an admin connects unibridge to the API of the UniFi Network
application, to prepare the config of a new switch before its first push. unibridge does not connect by itself.

Only UniFi OS consoles work (also UniFi OS Server). A standalone Network application has no API keys.

1. In UniFi, make an API key for a local admin: open **Integrations** and create an API key. The key has all rights of
   that admin. Use an admin that you make only for unibridge, so that you can remove it.
2. In the unibridge admin UI, open "Configuration" and set up the "Controller API": the address, for example
   `https://192.0.2.1`, the short name of the site (`default` for the first site) and the API key.
3. Most consoles have a certificate that they made themselves. Get the certificate in the form and compare its SHA-256
   fingerprint with the one on the console itself, for example over SSH with
   `openssl x509 -noout -fingerprint -sha256 -in <certificate file>`. A browser uses the same network path as unibridge,
   so it cannot show an attacker on that path. Use the fingerprint only when both are the same. A certificate of a known
   CA needs no fingerprint.
4. Test the connection, then save it.

The API key can be a value that you enter, which unibridge stores encrypted, or the name of an environment variable
(A-Z, 0-9 and `_`) of unibridge, for example `UNIFI_API_KEY` in `/etc/unibridge/unibridge.env`.

- When the address or the fingerprint changes, for example because the console has a new certificate, enter the API key
  again.
- A stored API key uses the same key file as the [stored secrets](#stored-secrets). The key file belongs to the backup:
  without it, you must enter the API key again after a restore.
- An admin of unibridge can send the value of an environment variable to any address. Make only people admins who can
  have these values.
- To stop the access, remove the connection in unibridge and delete the API key in UniFi.

### Copy the switch config to UniFi

The first push of an adopted switch brings the UniFi config, which does not know the VLANs of the switch. You can copy the
port config of the switch into UniFi first. This is called a seed. It is possible only before the first push is applied.

1. Adopt the switch in UniFi. Do not approve the held plan.
2. In unibridge, open the unit and choose "Copy the switch config to UniFi".
3. Read the plan. Select the missing VLANs that UniFi has to create. A new network is VLAN-only, without a gateway and
   DHCP. Ports with "Allow All" on **all** UniFi devices of the site carry it, too.
4. Check the ports that are not copied and their reasons. unibridge never writes a protected port or the uplink: set
   those in UniFi yourself.
5. Choose "Write to UniFi". UniFi then sends a new push. unibridge holds it: check the plan and approve it.
   When that plan still changes a copied port, wait for the next one: UniFi can send a push in the middle of the seed, too.
   A push without changes gives no plan. When the safety gate is off, or has `first-push` in `auto_approve`, unibridge
   applies the push without your approval.

Nothing is rolled back. When a write fails, the list of the writes says which ones are done: check them in UniFi, then
make a new plan. A write with an unknown result can be made or not. To undo a seed, change the ports and remove the new
networks in UniFi.

## Why host networking

The TP-Link switch answers every ESCP request with a broadcast to UDP port 29809. unibridge must see these
broadcasts. A bridged container network does not forward them, so the compose file uses `network_mode: host`.
The Debian package uses the host network directly. Inform to the controller is only outbound HTTP, so host
networking costs nothing there. Consequence: the admin listener (`admin.listen`) binds on the host. Keep it on
`127.0.0.1` and put a reverse proxy with TLS in front of it if you need remote access.

## Firewall

| Direction | Protocol and port | Purpose |
| --- | --- | --- |
| unibridge to controller | TCP 8080 | Inform (`controller.inform_url`) |
| unibridge to switch | UDP 29808 | ESCP requests, management VLAN |
| switch to unibridge | UDP 29809 | ESCP replies (broadcast), management VLAN |
| you to unibridge | TCP 8088 (default) | Admin API and web UI |

The unibridge host needs a leg in the management VLAN of the switch (the broadcast does not cross VLANs).
The controller never connects to unibridge.

## Health

The admin listener answers on `/healthz`. From the host:

```sh
curl -fsS http://127.0.0.1:8088/healthz
```

Use that URL in your monitoring. unibridge has no `healthcheck` subcommand. When the process stops with an
error, the restart policy starts it again (`unless-stopped` in the compose file, `on-failure` in the systemd
unit). The container image is distroless (no shell and no curl), so the compose file has no `healthcheck`.

## Logs

unibridge writes its logs to stderr. Results of commands such as `user create` and `db backup` go to stdout.

| Setting | Flag | Environment variable | Config | Default |
| --- | --- | --- | --- | --- |
| Format: `json` or `text` | `--log-format` | `UNIBRIDGE_LOG_FORMAT` | `log.format` | `text` when stderr is a terminal, `json` for everything else |
| Level: `debug`, `info`, `warn` or `error` | `--log-level` | `UNIBRIDGE_LOG_LEVEL` | `log.level` | `info` |

The order is flag, environment variable, config, default: the first one that is set wins. An empty value counts as
not set. A wrong value is an error. Only an environment variable that a flag replaces is not
checked. Write the flags after the command: `unibridge run --log-level debug --config FILE`.
An error that occurs before the config is read uses the flag, the environment variable or the default. When the config
has an error, unibridge still uses its `log` block if it can read it.

- **Container image**: a container has no terminal, so the default is `json`. The example config also sets it. With a
  terminal (`docker run -t`, `docker compose run`) and without `log.format`, the format is `text`.
- **Debian package**: the config of the package sets `text`, because `journalctl` shows the line as it is. Set
  `log.format: json` if a log collector reads the journal. An older config that you keep in an update has no `log`
  block. Then the format is `json`. Add the block to get `text`.

With `json`, each line is one object:

```json
{"time":"2027-01-15T10:00:00.1Z","level":"INFO","msg":"event","target":"office-sw","driver":"tplink-ess","unit":"office-sw/1","kind":"plan.held","message":"config push held for approval (3 changes): [first-push]","plan_id":4}
```

These attributes have the same name in all lines, when they apply: `target`, `driver`, `unit`, `plan_id` and `error`.
Only a crash of the Go runtime writes other text, because it does not use the logger.

The logs mask secrets as `[redacted]` in both formats and at all levels: the device passwords, the tokens and the inform
keys, also in a reply or an error of the controller or of a driver. unibridge finds them in two ways:

- It knows the values: the device passwords (stored or from `password_env`), the secret options such as `token`, and the
  environment variables with a name that ends in `PASS`, `PASSWORD`, `PASSPHRASE`, `TOKEN`, `SECRET`, `KEY` or `PSK`.
  A value with fewer than 8 characters is masked only as a whole word. A value with fewer than 4 characters is not
  masked, so do not use such a short one. Also do not use a password that is a usual name, such as `password`: it is
  masked only as a whole word, and not before `:` or `=`.
- It knows the form: the value after a name such as `password`, `token` or `authkey`, and hex strings with 32 or more
  digits.

Read a debug log before you publish it: it still has MAC addresses, IP addresses and names.

## Container image

The image has the static `unibridge` binary with the admin web UI inside. It is based on distroless
(`gcr.io/distroless/static-debian13:nonroot`), runs as user 65532 and keeps its SQLite database in the `/data`
volume. Images exist for `linux/amd64` and `linux/arm64`.

Image: `ghcr.io/dusansimic/unibridge`. These tags exist:

| Tag | Moves when | Use for |
| --- | --- | --- |
| `X.Y.Z` | never (one release) | production (pin) |
| `X.Y.Z-alpha.N` | never (one pre-release) | test a pre-release |
| `stable` | each new tag without `-` (`vX.Y.Z`) | follow releases |
| `latest` | every commit on `main` that passes CI | testing, not production |

`stable` does not exist before the first stable release. Until then, use a fixed tag or `latest`.

### Install

1. Create a directory and copy the files from `deploy/`:
   `compose.yaml`, `unibridge.env.example` (as `unibridge.env`) and `../unibridge.example.yaml` (as `unibridge.yaml`).
2. Edit `unibridge.yaml`:
   - `controller.inform_url`: the inform URL of the controller. The host must be an IP address.
   - `database.path`: keep `/data/unibridge.db`.
   - `admin.listen`: keep `127.0.0.1:8088` unless you know why not.
   - `targets`: one entry per real switch. Credentials are names of environment variables. unibridge imports this block
     at the first start, see [Targets](#targets).
3. Put the credentials in `unibridge.env` and run `chmod 600 unibridge.env`.
4. Set the image tag in `compose.yaml`. The file uses `:stable`. This tag does not exist before the first
   stable release. Until then, use a fixed tag (for example `0.1.0-alpha.1`) or `latest`.
5. Check the config, then start:

```sh
docker compose run --rm --no-deps --entrypoint /unibridge unibridge config check --config /etc/unibridge/unibridge.yaml   # optional
docker compose up -d        # or: podman compose up -d
docker compose logs -f unibridge
```

The image starts `/unibridge run --config /etc/unibridge/unibridge.yaml`. To run another subcommand,
replace the entrypoint with `--entrypoint /unibridge` (see the next sections).

### First user

The admin UI has no default account. Create the first admin from the command line. The command reads the
password from standard input (a terminal prompts twice; a pipe reads one line). The username can have 1 to 64
bytes without spaces, and the password 8 to 256 bytes.

```sh
docker compose run --rm --no-deps -i --entrypoint /unibridge unibridge \
  user create --config /etc/unibridge/unibridge.yaml --username admin --admin
```

Both commands use the same `/data` volume, so the new user is in the same database.
Then open `http://127.0.0.1:8088` and sign in.

### Upgrade

1. Back up the database (below).
2. Change the image tag in `compose.yaml` (or pull `:stable`).
3. `docker compose pull && docker compose up -d`.

The binary applies database migrations when it starts. Do not downgrade after a migration: restore the backup
and use the old image together.

### Backup

`unibridge db backup` makes a consistent copy of the SQLite database while the service runs.
The output file must not exist.

```sh
docker compose exec unibridge /unibridge db backup --config /etc/unibridge/unibridge.yaml --out /data/backup-$(date +%F).db
```

`exec` needs a running container; because the image has no shell, build the file name on the host as above.
Copy the file out of the volume (`docker cp` or a bind mount) and keep it off the host. To restore: stop the
service, put the file in the volume as `unibridge.db`, remove `unibridge.db-wal` and `unibridge.db-shm`, start.

The backup does not have the key file of the [stored secrets](#stored-secrets). Copy `unibridge.db.key` too, if it exists.
The stored API key of the [controller API](#controller-api) needs it too.

The database holds the targets, the unit identities and inform keys. Without it, the controller sees every unit as a new
device and you must forget and adopt them again.

### Rootless podman

The same compose file works with `podman compose`. On SELinux hosts the `:z` flag on the config mount relabels
the file. Rootless podman with host networking works for ESCP, because UDP port 29809 is above 1024.

## Debian package

The package installs these items:

| Item | Path |
| --- | --- |
| Binary (with the web UI) | `/usr/bin/unibridge` |
| Config | `/etc/unibridge/unibridge.yaml` |
| Credentials (only root can read it) | `/etc/unibridge/unibridge.env` |
| systemd service, user `unibridge` | `unibridge.service` |
| Database (created at the first start) | `/var/lib/unibridge/unibridge.db` |

If you installed the binary by hand before, first read [Replace a manual install](#replace-a-manual-install).

### Install the package

1. Check the architecture of the OS. The result must be `arm64` or `amd64`. There is no 32-bit package.

```sh
dpkg --print-architecture
```

2. Download and install the package. Set `V` to the release that you want.

```sh
V=0.1.0-alpha.1
A=$(dpkg --print-architecture)
curl -fLO https://github.com/dusansimic/unibridge/releases/download/v$V/unibridge_${V}_linux_${A}.deb
sudo apt install ./unibridge_${V}_linux_${A}.deb
```

3. Edit the config with `sudoedit /etc/unibridge/unibridge.yaml`:
   - `controller.inform_url`: the inform URL of the controller. The host must be an IP address.
   - `targets`: one entry per real switch. Set `address` to the address of the switch. unibridge imports this block at
     the first start, see [Targets](#targets).
4. Put the credentials in the env file with `sudoedit /etc/unibridge/unibridge.env`. The variable names must
   match `username_env` and `password_env` in the config.
5. Check the config:

```sh
unibridge config check --config /etc/unibridge/unibridge.yaml
```

6. Start the service. The install does not start it.

```sh
sudo systemctl enable --now unibridge
```

7. Create the first admin user. Do this after the first start, because the start creates
   `/var/lib/unibridge`. The user `unibridge` cannot create this directory itself.

```sh
sudo runuser -u unibridge -- unibridge user create --config /etc/unibridge/unibridge.yaml --username admin --admin
```

8. The admin UI listens only on the host. To open it, start an SSH tunnel on your computer. Then open
   `http://127.0.0.1:8088` and sign in.

```sh
ssh -L 8088:127.0.0.1:8088 user@unibridge-host
```

Read the logs with `journalctl`. See [Logs](#logs) for the format and the level.

```sh
journalctl -u unibridge -f
```

The commands that you run yourself do not read `unibridge.env`. If you use `${VAR}` in `unibridge.yaml`, give
the variable to these commands too (`... -- env VAR=value unibridge ...`).

### Update

1. Download the new package.
2. Back up the database.
3. Install the package. The service restarts if it runs. Your config and database stay.

```sh
V=0.1.0-alpha.2
A=$(dpkg --print-architecture)
BACKUP=/var/lib/unibridge/before-$V.db   # must not exist
curl -fLO https://github.com/dusansimic/unibridge/releases/download/v$V/unibridge_${V}_linux_${A}.deb &&
sudo runuser -u unibridge -- unibridge db backup \
  --config /etc/unibridge/unibridge.yaml --out "$BACKUP" &&
sudo apt install ./unibridge_${V}_linux_${A}.deb
```

The `&&` stops the sequence when a command fails. Correct the problem before you continue. If you do the update
again, set `BACKUP` to a new file name. Write down the name: you need it to go back.

Then look at the web UI. The backup file holds the targets, the unit identities and inform keys. Keep a copy off the host.
It does not have the key file of the [stored secrets](#stored-secrets).

### Go back

The binary applies database migrations when it starts. An older version must not use a newer database
structure. To see if the structure changed, run this in a clone of the repository. No output means no change.

```sh
git diff --name-only v0.1.0-alpha.1 v0.1.0-alpha.2 -- db/migrations
```

If the structure did not change, download the old package and install it:

```sh
OLD=0.1.0-alpha.1   # the version that you go back to
A=$(dpkg --print-architecture)
curl -fLO https://github.com/dusansimic/unibridge/releases/download/v$OLD/unibridge_${OLD}_linux_${A}.deb &&
sudo apt install --allow-downgrades ./unibridge_${OLD}_linux_${A}.deb
```

If the structure changed, or if you are not sure, also restore the backup. You lose the changes that you made
after the backup. First set `BACKUP` to the file that you made before the update, and `DB` to the value of
`database.path` in your config.

```sh
OLD=0.1.0-alpha.1   # the version that you go back to
BACKUP=/var/lib/unibridge/before-0.1.0-alpha.2.db
DB=/var/lib/unibridge/unibridge.db
A=$(dpkg --print-architecture)
curl -fLO https://github.com/dusansimic/unibridge/releases/download/v$OLD/unibridge_${OLD}_linux_${A}.deb &&
sudo systemctl stop unibridge &&
sudo apt install --allow-downgrades ./unibridge_${OLD}_linux_${A}.deb &&
sudo install -o unibridge -g unibridge -m 0600 "$BACKUP" "$DB" &&
sudo rm -f "$DB-wal" "$DB-shm" &&
sudo systemctl start unibridge
```

The install does not start a stopped service. That is why the last command is necessary. If a command fails, the
service stays stopped. Correct the problem, then do the remaining commands.

### Remove

```sh
sudo apt remove unibridge
```

This stops and disables the service. It keeps `/etc/unibridge` and `/var/lib/unibridge`. `apt purge` also
removes the config files.

### Replace a manual install

A unit file in `/etc/systemd/system` hides the unit of the package. A binary in `/usr/local/bin` comes first in
`PATH`. Remove both before you install the package:

```sh
sudo systemctl disable --now unibridge
sudo rm /usr/local/bin/unibridge /etc/systemd/system/unibridge.service
sudo systemctl daemon-reload
```

If `apt` asks about a config file, keep your version. Then make sure of these points:

- `database.path` points to your database, and the user `unibridge` can write it. The service can write only
  below `/var/lib/unibridge` and in its private `/tmp`.
- Only root can read `/etc/unibridge/unibridge.env` (`sudo chmod 600`).
