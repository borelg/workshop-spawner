# Workshop Spawner

**Every workshop on your machine. One dashboard.**

Workshop Spawner is a local web dashboard for [Canonical Workshop](https://snapcraft.io/workshop)
environments. It shows every workshop you have ever created, which project folder it belongs to,
and what state it is in — and lets you act on it without touching a terminal: spawn new workshops,
start/stop/remove them, open a shell inside any of them with one click, and keep opencode
configured and up to date everywhere.

No more hunting through folders to remember which workshop lives where.

## What you get

- **Inventory** — every workshop with its project folder, status, base, SDKs, git branch,
  CPU/RAM/disk usage and last-used time. Orphaned instances (workshops whose project folder
  is gone) are flagged instead of silently wasting disk.
- **One-click terminal** — opens your terminal emulator already inside the workshop,
  in the right project folder. No `cd`, no `workshop shell` typing.
- **Device passthrough** — attach host serial devices (ESP32, Arduino, any ttyUSB/ttyACM)
  from the workshop's detail page as boot-safe hotplug devices: the workshop starts even
  when the device is unplugged, and it appears inside automatically when connected.
  Existing required char devices that block boot can be fixed with one click.
- **Full lifecycle control** — start, stop, launch, refresh, restore, remove, with live
  task progress and abort.
- **Spawn wizard** — pick a folder, a name, a base and SDKs from the SDK Store;
  Workshop Spawner writes `workshop.yaml`, launches it, mounts your central opencode
  config and upgrades opencode to the latest release. One form, done.
- **Centralized opencode config** — one `opencode.json` on the host, edited in the browser
  (API keys masked), mounted into every workshop's `~/.config/opencode`. Edit once,
  applies everywhere instantly. Mounting into a workshop briefly stops and restarts it.
- **opencode freshness** — installed version vs. the latest on npm, per workshop or in bulk,
  upgraded in place.

## Requirements

- Ubuntu (or WSL) host with [Workshop](https://ubuntu.com/workshop) and LXD installed:
  ```sh
  sudo snap install lxd --channel=6/stable
  sudo snap install workshop --classic
  ```
- [snapcraft](https://snapcraft.io/snapcraft) to build the package:
  ```sh
  sudo snap install snapcraft --classic
  ```

## Quick start

```sh
git clone https://github.com/borelg/workshop-spawner.git
cd workshop-spawner
snapcraft pack
sudo snap install --classic --dangerous ./workshop-spawner_0.1.0_amd64.snap
sudo snap set workshop-spawner user=$USER
sudo snap restart workshop-spawner
```

Open **http://127.0.0.1:8484** — your workshops are already there.

> `user` matters: it tells the daemon which account owns your workshops, spawned files
> and central config. Without it the dashboard sees root's (empty) workshop list.

## Your first five minutes

1. **Inventory** — check that all your workshops appear with the right folders.
   Missing git info? Hover the `git?` badge for the exact reason.
2. **Open terminal** — click it on any workshop row. A terminal opens inside the
   workshop, in the project folder.
3. **Centralize your opencode config** — open *opencode Config*, paste your
   `opencode.json` (providers, models, keys), save, then *Apply to all workshops*.
   Keys are stored `0600` and never shown back in full.
4. **Spawn** — click *Spawn workshop*, choose a folder and SDKs, submit.
   Watch the job steps: prepare → register → launch → config → opencode.
5. **Update opencode** — the inventory flags outdated versions; use *Update all opencode*
   or per-workshop *Update opencode* on the detail page.

Removing a workshop deletes its environment but keeps the definition file, so it stays
listed as *Not launched* and can be recreated with **Launch**. Delete the definition file
(`workshop.yaml` or `.workshop/<name>.yaml`) to remove it from the list entirely.

### Serial devices (ESP32 & friends)

On a workshop's detail page, the **Devices** panel lists passthrough devices and the
serial devices currently plugged into the host. **Attach** adds a device as an LXD
`unix-hotplug` device matched by USB vendor/product ID — boot-safe and hot-pluggable,
owned by your user inside the workshop. If a device was added elsewhere as a plain
`unix-char` device (which refuses to boot when unplugged), **Make boot-safe** converts
it: to hotplug when the device is present, or to major/minor form when it is absent.
**Detach** removes passthrough devices; workshop-managed mounts and tunnels are protected.

## Configuration

`sudo snap set workshop-spawner <key>=<value>`, then `sudo snap restart workshop-spawner`:

| Key | Default | Meaning |
| --- | --- | --- |
| `user` | daemon user | **set this to your username** |
| `port` | `8484` | localhost port |
| `refresh-interval` | `5s` | inventory refresh (server and UI) |
| `opencode-config-dir` | `~/.config/opencode-workshop` | central config directory |
| `spawn-root` | user home | allowlist root for new project folders |
| `workshop-socket` | auto-detected | workshopd socket override |
| `lxd-socket` | `/var/snap/lxd/common/lxd/unix.socket` | LXD socket |
| `lxd-project` | `workshop.<user>` | LXD project holding your workshops |
| `git-enabled` | `true` | git enrichment |
| `lxd-enabled` | `true` | resource stats and orphan detection |
| `auth-token` | empty | optional bearer token for UI/API |
| `npm-registry` | `https://registry.npmjs.org` | registry for latest-version checks |

## How it works

A single Go binary runs as a snapd service and talks to:

- **workshopd** (unix socket) — the authoritative source for projects, workshops, SDKs and
  actions. Since workshopd scopes data by socket peer credentials, the daemon reaches it
  through a small proxy running as your user.
- **LXD** (unix socket) — instance statistics, timestamps and orphan detection.
- **your project folders** — git state and definition files.

The UI is embedded (no external assets), binds to `127.0.0.1` only, and polls at the
configured interval.

## Security

- Localhost-only binding; optional bearer token (`auth-token`).
- CSRF protection and origin checks on every mutating endpoint.
- Central config stored `0600`; API keys masked in the UI/API and never logged.
- Spawn paths restricted to `spawn-root`; removal requires typing the workshop name.
- Classic confinement is required for the workshopd/LXD sockets; the daemon runs as root
  and drops to your user for workshopd access, terminal launch and file ownership.

## Development

```sh
go build -o workshop-spawner .   # Go 1.27+
./workshop-spawner serve         # or: list, probe, version
go test ./...
go vet ./...
```

Outside a snap, configure via `WS_PORT`, `WS_USER`, `WS_WORKSHOP_SOCKET`, `WS_LXD_SOCKET`,
`WS_LXD_PROJECT`, `WS_REFRESH_INTERVAL`, `WS_OPENCODE_CONFIG_DIR`, `WS_SPAWN_ROOT`,
`WS_GIT_ENABLED`, `WS_LXD_ENABLED`, `WS_AUTH_TOKEN`, `WS_NPM_REGISTRY`.

`scripts/m0-probe.sh` diagnoses a host: socket paths, workshopd API payloads, LXD projects
and instance naming. Run it first if something looks off.

The workshopd client lives in `internal/wsd` and implements the v0.9.x REST protocol
(sync/async/error envelopes, changes, exec websockets) with a fake daemon for tests —
if workshop's API evolves, that package is the only place to adjust.

## License

GPL-3.0
