# Dev controller

A real UniFi controller for end-to-end tests and manual checks. It runs in containers (or in a VM), never on
the host, and never touches your production console. Everything is driven by `mise` tasks.

| Flavour | `NETWORK=` | What runs | Dialect |
| --- | --- | --- | --- |
| UniFi OS Server (default) | `11.1.61` | UniFi OS Server 6.0.24 with UniFi Network 11.1.61 | UniFi OS (`/proxy/network`, HTTPS 443) |
| Standalone Network | `10.6` | linuxserver `unifi-network-application` 10.6.109 + mongo | classic (HTTPS 8443) |
| Alternative | `unihosted` | UniFi OS Server 6.0.24 (Network 10.6.109) + mongo | UniFi OS |

The default matches the UCG Ultra (Network 11.1.61).

## Pinned images

| Compose file | Image | Digest |
| --- | --- | --- |
| `compose.unifi-os.yaml` | `ghcr.io/oddparts/unifi-os-server:11.1.61-uos6.0.24` | `sha256:fcf2255786818cc37f1cb6d05fc101cf3fbf97233d03fd5f9eb584cf12aeec84` |
| `compose.network-10.6.yaml` | `lscr.io/linuxserver/unifi-network-application:10.6.109` | `sha256:6894641535ce0f052802fa9090789601148f1854fc9a147d88fd7018960f1fc2` |
| `compose.network-10.6.yaml` | `mongo:7.0.50` | `sha256:2e7d41a1f44c2298ee549ab9be485f1e09fc80864b39d55b2a738d7bd8651208` |
| `compose.unifi-os-unihosted.yaml` | `ghcr.io/unihosted/unifi-os-server-docker:6.0.24` | `sha256:c6a8a23da76c5f1aeae90285fd65f3b19d616c37df19700dc908ea2548f54149` |
| `compose.unifi-os-unihosted.yaml` | `mongo:4.4` | `sha256:4be76f674fc4b27859816811b8baa3c51830eb1dbf4ca81a51e26b79edd662ef` |

All digests are manifest lists (amd64 and arm64). mongo 7.0 needs a CPU with AVX on x86; mongo 4.4 does not.
The standalone compose uses its own `init-mongo.sh` to create the application user (same job as the script in
the linuxserver README).

### Why not the unihosted image for 11.1.61

The first choice was `ghcr.io/unihosted/unifi-os-server-docker`. Its newest tag, `6.0.24`, bundles Network
**10.6.109**, and no tag has Network 11 (checked with `skopeo list-tags` and the release notes: "UniFi OS
Server 6.0.24 includes Network 10.6.109"). Ubiquiti's installer for UniFi OS Server 6.0.24 also bundles 10.6.109,
and the Network 11 packages are not on `dl.ui.com` (HTTP 404 for 11.x). The image
`ghcr.io/oddparts/unifi-os-server` (MIT, `github.com/oddparts/unifi-containers`, the same author as the
`unifi-emu` module) installs Network 11 into UniFi OS Server 6 through the product's own updater, and labels the
result: `org.unifi-containers.network-version=11.1.61-38169-1`. Its tag format is
`<Network version>-uos<UniFi OS version>`. It is a test-target build, not for production hosting.
The `-seeded` tag of the same image comes with the owner pre-created (admin/admin); we use the plain tag and
run our own setup so that the flow is the same for every flavour.

## Run it

```sh
mise run controller:up            # NETWORK=10.6 mise run controller:up for the other flavour
mise run controller:status        # waits until inform port and API answer (10 minute timeout)
mise run controller:setup         # first-run wizard, headless
mise run controller:adopt         # adopt all pending devices through the API
mise run controller:logs
mise run controller:down          # data stays in .data/controller-<instance>/
scripts/controller-down.sh --purge   # also delete the data
mise run e2e                      # all of the above plus unibridge with a sim unit
```

Measured on the dev laptop (rootless podman, images already pulled):

| Flavour | up to healthy | setup | e2e total |
| --- | --- | --- | --- |
| 11.1.61 (UniFi OS) | about 50 s | about 11 s | about 90 s |
| 10.6.109 (classic) | about 25 s | a few seconds | about 60 s |

First start also pulls the images (the UniFi OS image is about 1 GB).

Ports come from `scripts/ports.sh` (offset by worktree, so worktrees do not collide). Containers are named
`unibridge-ctl-<instance>`. Run only one controller per worktree at a time; two worktrees can run at once.

| Variable | Container port | Meaning |
| --- | --- | --- |
| `UB_CTRL_PORT` | 8080 | Inform |
| `UB_CTRL_HTTPS_PORT` | 8443 | Network API (classic flavour: UI and API) |
| `UB_CTRL_UI_PORT` | 443 | UniFi OS UI and `/proxy/network` API |

Login: user `unibridge-dev`, password `unibridge-dev-pass` (override with `UB_CTRL_USER` and `UB_CTRL_PASS`).
Development only. Open `https://127.0.0.1:$UB_CTRL_UI_PORT` (UniFi OS) or `https://127.0.0.1:$UB_CTRL_HTTPS_PORT`
(classic) in a browser; the certificate is self-signed. Print the ports with `mise env | grep UB_CTRL`.

## Rootless podman

Works on Fedora with rootless podman 5.x, no sudo. Notes:

- `podman compose` runs the `docker compose` plugin against the podman socket (podman starts the socket on
  demand). No `podman-compose` is needed. The scripts use podman when it exists; set `UB_CTRL_ENGINE=docker` to
  force docker (this is what CI does).
- The UniFi OS image runs systemd as PID 1. The compose file asks for `cgroup: host`, a list of capabilities,
  `apparmor=unconfined` and tmpfs mounts (the runtime contract of the image). Rootless podman accepts all of
  it with cgroups v2.
- SELinux (Fedora): `security_opt: label=disable` is set on every service. Without it, the bind mounts under
  `.data/` are denied and the first start fails with `Permission denied` on `/data` or `/data/db`.
- The data directories belong to sub-uids of your user. `rm -rf` fails on them. Use
  `scripts/controller-down.sh --purge` (it runs `podman unshare rm -rf`).
- Always stop with `controller:down` (it uses `--remove-orphans`). A leftover container of another compose
  file keeps the network and port.

## First-run setup (automated)

`scripts/controller-setup.sh` is idempotent. It needs `curl` and `jq`.

UniFi OS flavours (the calls the browser wizard makes):

1. `POST /api/setup/start` returns a `setupId`.
2. `POST /api/setup/offline` chooses "set up without a Ubiquiti account" (no cloud sign-in).
3. `POST /api/setup` with `{name, timezone, username, password, setupId, updateFirmware:false, ...}` creates the
   owner and finishes provisioning. It returns after about 30 s. Fields that the wizard validates with a schema:
   do not send `advancedSetup:false` (it must be an object), send `username` and `password` for a local account.
4. Log in with `POST /api/auth/login` (the response header `X-Csrf-Token` is needed for every later call), then
   wait until `/proxy/network/api/s/default/stat/sysinfo` answers (Network starts after the console).

Classic flavour:

1. `POST /api/cmd/sitemgr {"cmd":"add-default-admin","name","email","x_password"}` creates the admin and the
   `default` site. No authentication is needed on a fresh controller.
2. Log in with `POST /api/login`, then `POST /api/cmd/system {"cmd":"set-installed"}` ends the wizard.

Readiness gotchas: while it boots, the classic controller answers HTTP 200 with an HTML placeholder on every
path (`/status` has `meta.up=false`), and the UniFi OS console answers on 443 before the Network application is
ready. The scripts test for the JSON answer, not for the status code. A repeated failed login is rate limited
by UniFi OS.

## Adoption and the inform address

unibridge runs on the host. The controller publishes its inform port on the host (`UB_CTRL_PORT`), so
`http://127.0.0.1:$UB_CTRL_PORT/inform` works: this is what `scripts/e2e.sh` and `config/dev.yaml` use.
The controller never connects to the device, so the container does not need to reach unibridge. Using the host
LAN IP also works; `host.containers.internal` only resolves inside containers, so do not use it in unibridge.

Gotchas:

- Port 8080 inside the container is mapped to a different host port. The controller may tell an adopted device
  to inform `http://<controller-ip>:8080/inform` through `mgmt_cfg`. unibridge keeps the configured URL, so
  this has no effect on unibridge. A real device would break; do not use this controller for real devices.
- `scripts/controller-adopt.sh` adopts every device that is not yet adopted (state 2, pending). Adoption of a
  unibridge unit takes a few seconds.
- A unit stays in controller **state 5 (provisioning)** after adoption while the first config push is held for
  approval by the safety gate. `e2e.sh` accepts states 1 and 5 for now (`ADOPT_OK_STATES="1 5"`). Once the
  approve flow exists in the e2e script the test must wait for state 1 (see the TODO in `scripts/e2e.sh`).
- Sim units use a random MAC per database. A new database means a new device in the controller.

## Troubleshooting

- `mise run controller:logs`; for UniFi OS the Network log is inside the container (under `/unifi` or `/data`; search with `find / -name server.log`)
  (`podman exec -it <container> bash`).
- `controller:status` times out: look for `Permission denied` (SELinux, see above) or a port in use.
- Start from zero: `scripts/controller-down.sh --purge`.

## Upgrade the dev controller version

1. Find a newer tag: `skopeo list-tags docker://ghcr.io/oddparts/unifi-os-server | jq -r '.Tags[]' | grep '^11\.'`.
   Read the label `org.unifi-containers.network-version` with `skopeo inspect`.
2. Put the new tag and its digest in `deploy/dev-controller/compose.unifi-os.yaml` and in the table above.
3. `mise run e2e`. Then follow [upgrade-unifi.md](upgrade-unifi.md) before the real console changes.

## CI

`.github/workflows/e2e.yml` runs `mise run e2e` on `ubuntu-24.04` with `UB_CTRL_ENGINE=docker`: nightly, on pull
requests with the label `e2e`, and by hand. Matrix: `11.1.61` (required) and `10.6` (10.6.109, allowed to fail).
Logs are uploaded as an artifact when the run fails. The same compose files are used locally and in CI.

## Fallback: UniFi OS Server in a libvirt VM

Use it when the container is broken for a Network version, or to compare with Ubiquiti's official build.
It is **not** run by CI and was **not run** while writing this document. Files: `deploy/vm/create-vm.sh` and
`deploy/vm/user-data.tmpl`.

- VM: Debian 13 cloud image, 2 vCPU, 4 GB RAM, 32 GB disk, created with `virt-install` and a cloud-init seed.
- Installer: found through Ubiquiti's firmware API:
  `https://fw-update.ubnt.com/api/firmware-latest?filter=eq~~product~~unifi-os-server&filter=eq~~channel~~release`.
  The entry with `platform: linux-x64` has the download link (`_links.data.href`) and `sha256_checksum`. The
  script resolves both at run time and the cloud-init job verifies the checksum, then runs the installer
  (it installs podman and starts UniFi OS Server). The same list is in `https://download.svc.ui.com/v1/software-downloads`.
- The official installer 6.0.24 bundles Network 10.6.109. Getting Network 11.1.61 in the VM needs the console
  update channel to offer it; this was not tested.
- Usage: `deploy/vm/create-vm.sh`, then forward the ports over SSH (the script prints the command) and point the
  setup scripts at them: the scripts use `127.0.0.1:$UB_CTRL_UI_PORT` and `$UB_CTRL_PORT`, so forward
  `-L $UB_CTRL_UI_PORT:localhost:443 -L $UB_CTRL_PORT:localhost:8080`, then run `NETWORK=11.1.61
  mise run controller:setup` (skip `controller:up`; use `E2E_REUSE=1 mise run e2e`).
- Remove it: `deploy/vm/create-vm.sh destroy`.
