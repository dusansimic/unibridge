# Dev controller

A real UniFi controller for end-to-end tests and manual checks. It runs in containers (or in a VM), never on
the host, and never touches your production console. Everything is driven by `mise` tasks.

| Flavour | `NETWORK=` | What runs | Dialect |
| --- | --- | --- | --- |
| UniFi OS Server (default) | `11.1.61` | UniFi OS Server 6.0.24 with UniFi Network 11.1.61 | UniFi OS (`/proxy/network`; container port 443, official server 11443) |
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
| 11.1.61 (UniFi OS) | about 60 s | about 11 s | about 5 min |
| 10.6.109 (classic) | about 30 s | a few seconds | about 3.5 min |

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
ready. The scripts test for the JSON answer, not for the status code. UniFi OS limits the number of logins: a script
can give its `CTL_TMP` directory to the scripts that it runs, so that they use the same session (`ctl_session`).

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
- A unit stays in controller **state 5 (provisioning)** while a config push is held for approval by the safety
  gate. The controller refuses to forget it in this state (`api.err.DeviceBusy`). `controller-adopt.sh` waits for
  state 1; set `ADOPT_OK_STATES="1 5"` to accept a unit with a held push.
- The MAC of a sim unit comes from the target name, so it is the same with a new database. Set the sim option `mac`
  (or `mac` of the unit) to get another device in the controller.

## What the e2e test does

`scripts/e2e.sh` has one function for each step. The list of calls is at the end of the file.

| Step | In the controller | Expected in unibridge |
| --- | --- | --- |
| First push | Adopt the unit | Plan held with `first-push`; after the approval the controller shows state 1 |
| New VLANs | Create VLAN 10 and 20 | Plan held with `wide-change`: each "Allow All" port gets the new VLANs |
| One port, VLAN 1 to 20 | Native VLAN of port 3 | Plan held with `mgmt-path`: the port leaves the management VLAN 1 |
| One port, VLAN 20 to 10 | Native VLAN of port 3 | Plan applied without approval, PVID 10, no new push after two informs |
| Three ports | Native VLAN of ports 4 to 6 | Plan held with `wide-change` and `mgmt-path` |
| Protected port | Native VLAN of port 1 | No plan, a commit error for port 1 in the event, port 1 stays the same |
| Forget | Forget the unit | Event `forgotten` (`setdefault`), pending again, the next first push is held again |
| Missed forget | Forget while unibridge is stopped, then restart the controller | Event `forgotten` (`http-400`), then the same |

The missed forget is skipped with `NETWORK=vm`: there is no container to restart. The API calls are the same for
11.1.61 and 10.6.109. The test logs in to the controller as few times as possible, because UniFi OS limits logins.

With `E2E_AP=1`, the unit is a wireless access point (experimental, see [wireless.md](wireless.md)) and the steps are:

| Step | In the controller | Expected in unibridge |
| --- | --- | --- |
| First push | Adopt the unit, create a WPA2 WLAN | Plan held with `first-push`; after the approval the controller shows the WLAN as up |
| WLAN in a VLAN | Move the WLAN to VLAN 20 | Plan applied without approval |
| WPA3, open | Create a WPA3 WLAN and an open WLAN | Plans applied without approval, the controller shows the WLANs |
| WPA Enterprise | Create a WLAN with a RADIUS profile | A commit error, no WLAN |
| Delete | Delete the open WLAN | Plan applied without approval |
| Restart | - (unibridge stops and starts) | The controller sends the push again, and shows the WLANs |
| Country | Change the country | Plan held with `country` |
| No WLAN | Delete all WLANs | Plan applied without approval, no WLAN on the device |
| Secrets | - | The Wi-Fi key is not in the database, the log, the plans and the events |

The logs go to `.data/e2e-logs/<network>/` (or `E2E_LOGS`): controller log, unibridge log, and the device, plan and
event lists. `scripts/redact-logs.sh` masks keys, tokens and passwords before the files get there.

`E2E_RECORD=DIR` also records the inform round trips of the run for the replay tests, with secrets masked. See
[upgrade-unifi.md](upgrade-unifi.md), "Record a replay set".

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

`.github/workflows/e2e.yml` has the job `e2e-controller`. It runs on `ubuntu-24.04`: nightly, on pull requests
with the label `e2e`, and by hand. It runs `mise run e2e` with `UB_CTRL_ENGINE=docker`. Matrix: `11.1.61`
(required) and `10.6` (10.6.109, allowed to fail), and both again with `E2E_AP=1` (allowed to fail). The same compose files are used locally and in CI. Logs are
uploaded as an artifact when a job fails. This is the main e2e test.

`.github/workflows/e2e-vm.yml` has the job `e2e-vm`. It runs **only by hand** (`workflow_dispatch`). It runs
the official UniFi OS Server in a KVM VM. See below.

## Official UniFi OS Server in a libvirt VM

The VM runs Ubiquiti's own installer, not the container image. It is a **fallback** for the case that the
community 11.1.61 container image breaks or stops getting updates. The container job is the main e2e test.
Files: `deploy/vm/create-vm.sh` and `deploy/vm/user-data.tmpl`. The CI job `e2e-vm` is manual-only and
experimental.

**Status: the `e2e-vm` job has not passed yet.** Results of the CI runs so far:

- Verified: `/dev/kvm` works on the GitHub-hosted `ubuntu-24.04` x64 runner after the udev rule. libvirt and
  its `default` network start (they need `dnsmasq-base`). `virt-install` creates the VM with the cloud-init
  seed.
- Not working yet: the guest crashes right after GRUB, before the kernel prints anything. libvirt then stops
  it. The runner is a Hyper-V guest on an AMD EPYC 9V45. The CPU models `host-passthrough` (the default) and
  `host-model` crash. The suspect is 5-level paging (`la57`). The job now tries `host-passthrough` and
  `host-model` without `la57`, then `EPYC`, then `qemu64`, and keeps the first model whose kernel prints on
  the serial console. That probe has not completed a run yet.
- Not verified: the installer prompt, the install itself, the version output, and the e2e run against this
  controller.
- The official installer 6.0.24 probably bundles Network 10.6.109, not 11.1.61. Thus the VM job does not test
  the Network version of the UCG Ultra. The e2e log prints the Network version it tested.

- VM: Debian 13 cloud image, `virt-install`, cloud-init seed. Defaults: 2 vCPU, 4 GB RAM, 32 GB disk (CI: 3 vCPU,
  8 GB, 40 GB). Change with `VM_CPUS`, `VM_MEMORY_MB`, `VM_DISK_GB`. `VM_CPU` sets the `virt-install --cpu`
  value (empty: the virt-install default). The serial console goes to `$VM_DIR/$VM_NAME-console.log`. The installer needs 15 GB free in `/home`.
- Installer: found through Ubiquiti's firmware API:
  `https://fw-update.ubnt.com/api/firmware-latest?filter=eq~~product~~unifi-os-server&filter=eq~~channel~~release`.
  The entry with `platform: linux-x64` has the download link (`_links.data.href`) and `sha256_checksum`. The
  script resolves both at run time and cloud-init checks the checksum. The installer asks one y/N question
  (install this version?). It has no unattended flag, so cloud-init sends one `y`. The installer needs podman
  (4.9.3 or newer), `uidmap`, `slirp4netns`, `passt`, `jq` and some swap; cloud-init installs them.
- Ports of the official UniFi OS Server: inform `8080/tcp`, UI and `/proxy/network` API `11443/tcp` (443 inside
  the container). The container flavours publish container port 443 on a worktree port instead. `NETWORK=vm`
  uses the real ports on `UB_CTRL_HOST`.
- The VM needs an address that the host can reach. The default `VM_NETWORK=user` has none. Use
  `VM_NETWORK=network=default` with `LIBVIRT_URI=qemu:///system`: the VM gets `192.168.122.x`.

Subcommands of `deploy/vm/create-vm.sh`:

| Command | Action |
| --- | --- |
| `create` | Make the disk and the VM, start it. Returns at once. |
| `wait [seconds]` | Wait for the address and the end of the installer (default 2400 s). Last stdout line: the IP. Every 60 s it prints the domain state, DHCP leases and console tail. It stops at once when the VM shuts off and prints the QEMU log. |
| `ip` | Print the IPv4 address. |
| `logs [dir]` | Copy the domain state, DHCP leases, serial console log, QEMU log and, over SSH, the install log, cloud-init logs, systemd journal and podman logs. Never fails. |
| `destroy` | Stop the VM and delete its disk. |

Local use:

```sh
export VM_NETWORK=network=default LIBVIRT_URI=qemu:///system
deploy/vm/create-vm.sh create
ip="$(deploy/vm/create-vm.sh wait)"
NETWORK=vm UB_CTRL_HOST="$ip" E2E_REUSE=1 mise run e2e
deploy/vm/create-vm.sh destroy
```

`NETWORK=vm` always needs `E2E_REUSE=1` for `e2e`: the scripts do not start the VM through compose.
`mise run controller:up|down|logs` with `NETWORK=vm` call `create-vm.sh create|destroy|logs`.

How the `e2e-vm` job works:

1. Enable KVM with a udev rule (`/dev/kvm` mode 0666), print CPU and `kvm-ok` information, free disk space.
2. Install libvirt, `virtinst`, `qemu-system-x86`, `xorriso`, `genisoimage`, `dnsmasq-base`. Start the
   `default` network. Print `virt-host-validate` and CPU facts.
3. Libvirt access: `usermod -aG libvirt` does not apply to the running shell, so the job runs
   `chmod 0666 /var/run/libvirt/libvirt-sock` and uses `qemu:///system` without sudo. The runner is single-use.
   The image directory is `/mnt/unibridge-vm`, owned by the runner user and world-readable, so the `libvirt-qemu`
   user can read it.
4. Generate an SSH key and cache the Debian image. `create` with each CPU model in turn (see the status above)
   until the kernel prints `Linux version` on the serial console. Then `wait 2400`.
5. Run `NETWORK=vm UB_CTRL_HOST=<ip> E2E_REUSE=1 mise run e2e`. unibridge runs on the runner and informs
   `http://<ip>:8080/inform`.
6. Always collect the VM logs and destroy the VM. On failure upload `e2e-logs/` (VM logs are in `e2e-logs/vm/`).
