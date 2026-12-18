# Workshop Spawner

**Every workshop on your machine. One dashboard.**

Workshop Spawner is a local web dashboard for [Canonical Workshop](https://snapcraft.io/workshop)
environments. It shows every workshop you have created, which project folder it belongs to,
and what state it is in. Then it lets you act on it without touching a terminal: spawn new
workshops, start/stop/remove them, open a shell inside any of them with one click, and keep
opencode configured and up to date everywhere.

![Workshop Spawner inventory](docs/screenshots/inventory-dark.png)

*Demo data. The dashboard runs on your machine, binds to 127.0.0.1 only, and needs no account.*

If you have more than two or three workshops, you have probably lost track of one. Spawner
keeps the list current: status, git branch, SDKs, resource usage, and which folders no longer
exist. Orphaned instances get flagged instead of silently wasting disk.

## What you get

- **Inventory** — every workshop with its project folder, status, base, SDKs, git branch,
  CPU/RAM usage and last-used time. The status tiles at the top double as filters.
- **One-click terminal** — opens your terminal emulator already inside the workshop,
  in the right project folder. No `cd`, no `workshop shell` typing.
- **Spawn wizard** — pick a folder, a name, a base and SDKs from the SDK Store. Spawner writes
  `workshop.yaml`, launches it, mounts your central opencode config and upgrades opencode to
  the latest release. One form, done.
- **Full lifecycle control** — start, stop, launch, refresh, restore, remove, with live task
  progress and abort.
- **Jobs you can't lose** — spawns, config applies, upgrades and squad installs show up in a
  header badge on every page. Navigate away and come back, or cancel them from the jobs panel.
- **Bulk actions on a selection** — sort by name, status or last use, tick the workshops you
  want, and apply config, update opencode or install the squad on just those (or on all).
- **Device passthrough** — attach host serial devices (ESP32, Arduino, any ttyUSB/ttyACM)
  as boot-safe hotplug devices: the workshop starts even when the device is unplugged, and it
  appears inside automatically when connected.
- **Centralized opencode config** — one `opencode.json` on the host, edited in the browser
  with API keys masked, mounted into every workshop. Edit once, applies everywhere.
- **Coding squad** — one-click install of a lean agent team (lead, implementer, tester,
  adversarial critic) plus battle-tested TDD, debugging and code-review skills into any
  workshop's opencode. Optional at spawn, installable on existing workshops from the
  detail page or in bulk.
- **opencode freshness** — installed version vs. the latest on npm, per workshop or in bulk,
  upgraded in place.
- **Orphan cleanup** — LXD instances left behind without a project folder are listed and can
  be removed after typing their name.

## Quick start

You need Ubuntu (or WSL) with [Workshop](https://ubuntu.com/workshop) and LXD:

```sh
sudo snap install lxd --channel=6/stable
sudo snap install workshop --classic
```

Build and install Spawner (requires [snapcraft](https://snapcraft.io/snapcraft)):

```sh
git clone https://github.com/borelg/workshop-spawner.git
cd workshop-spawner
snapcraft pack
sudo snap install --classic --dangerous ./workshop-spawner_*_amd64.snap   # or _arm64
sudo snap set workshop-spawner user=$USER
sudo snap restart workshop-spawner
```

Open **http://127.0.0.1:8484**. Your workshops are already there.

The snap version comes from `git describe` (for example `0.2.0` on a tag, or a commit hash
like `ad42172` between tags).

> `user` matters: it tells the daemon which account owns your workshops, spawned files and
> central config. Without it the dashboard sees root's (empty) workshop list.

## Your first five minutes

1. **Inventory** — check that all your workshops appear with the right folders.
   Missing git info? Hover the `git?` badge for the exact reason.
2. **Open terminal** — click it on any workshop row. A terminal opens inside the workshop,
   in the project folder.
3. **Centralize your opencode config** — open *opencode config*, paste your `opencode.json`
   (providers, models, keys), save, then *Apply to all workshops*. Keys are stored `0600`
   and never shown back in full.
4. **Spawn** — click *Spawn workshop*, choose a folder and SDKs, submit.
   Watch the job steps: prepare → register → launch → config → opencode → squad.
5. **Update opencode** — the inventory flags outdated versions; use *Update all opencode*
   or per-workshop *Update opencode* on the detail page.

## A closer look

The detail page holds everything about one workshop: lifecycle actions, resource stats,
SDK mounts and tunnels, and the devices panel. Removing a workshop asks you to type its
name first.

![Workshop detail page](docs/screenshots/detail-dark.png)

The spawn wizard searches the SDK Store as you type. Selected SDKs accept a channel override.

![Spawn wizard](docs/screenshots/spawn-dark.png)

The central config editor masks API keys. Leave `********` in place to keep a stored value.

![Central opencode config editor](docs/screenshots/config-light.png)

Prefer light mode? The toggle in the header switches themes and remembers your choice;
without a choice it follows your system setting.

![Inventory in light theme](docs/screenshots/inventory-light.png)

### Coding squad

The squad is a lean team of opencode agents for coding, installed into the workshop's
project folder (`.opencode/`) — per workshop, no stop/remount, works alongside the
centralized config:

- **squad-lead** (primary) — orchestrates: plans, dispatches fresh subagents per task,
  enforces review gates and a capped fix loop. Cannot edit code itself (only docs).
- **implementer** — test-first implementation, minimal diffs, structured report with
  commits and test evidence.
- **tester** — independent edge-case tests, runs the full suite/lint/typecheck, reports
  raw output. Finds failures; does not fix implementation.
- **critic** — adversarial read-only review with two verdicts (spec compliance + code
  quality) and severity-ordered findings. Critical/Important issues block.

Plus a `/squad <task>` command and skills: `coding-squad` (workflow), a curated subset of
[superpowers](https://github.com/obra/superpowers) (MIT, pinned v7.1.0: brainstorming,
writing-plans, test-driven-development, systematic-debugging, verification-before-completion,
requesting-code-review, receiving-code-review), and the `ui-ux-pro-max` and
`web-design-guidelines` UI skills.

Install it from the spawn wizard checkbox, the workshop detail page (*Install coding
squad*), or *Install coding squad on all* on the config page. Agent files are rendered for
the workshop's opencode version (1.x and 2.x permission formats). A manifest
(`.opencode/coding-squad.json`) tracks owned files: updates overwrite only squad files,
uninstall keeps anything you modified, and your own `.opencode` files are never touched.
Restart opencode inside the workshop after installing to load the squad.

Removing a workshop deletes its environment but keeps the definition file, so it stays
listed as *Not launched* and can be recreated with **Launch**. Delete the definition file
(`workshop.yaml` or `.workshop/<name>.yaml`) to remove it from the list entirely.

### Serial devices (ESP32 & friends)

On a workshop's detail page, the **Devices** panel lists passthrough devices and the serial
devices currently plugged into the host. **Attach** adds a device as an LXD `unix-hotplug`
device matched by USB vendor/product ID: boot-safe, hot-pluggable, owned by your user inside
the workshop. If a device was added elsewhere as a plain `unix-char` device (which refuses
to boot when unplugged), **Make boot-safe** converts it. **Detach** removes passthrough
devices; workshop-managed mounts and tunnels are protected.

## Configuration

`sudo snap set workshop-spawner <key>=<value>`, then `sudo snap restart workshop-spawner`.
Values are validated before they are accepted: `snap set` fails with a message for an
invalid value (for example `user=root`, a relative path, or `refresh-interval` under 2s),
and the daemon refuses to start on an invalid environment override. Check a value up front
with `workshop-spawner validate key=value`.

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

The UI is embedded in the binary (no external assets) and polls at the configured interval.
Multi-step work runs as jobs (`/api/jobs`) that survive page navigation and can be cancelled.

- **Health:** `GET /healthz` returns `{"status": "ok"|"starting"|"degraded", "workshopd": …, "lxd": …}`
  (503 when degraded), from the last refresh. It needs no token.
- **Logs:** JSON lines in the journal (`sudo snap logs workshop-spawner`), one per mutating or
  failed request (method, path, status, duration; never tokens or bodies).
  `WS_LOG_LEVEL=debug` adds the UI's polling requests.

More: [architecture](docs/architecture.md) · [HTTP API](docs/api.md).

## Security

- Localhost-only binding, plus a strict `Host` allowlist against DNS rebinding; optional
  bearer token (`auth-token`, never accepted in the URL).
- CSRF token and exact-origin checks on every mutating endpoint.
- Central config stored `0600`; API keys masked in the UI/API and never logged.
- Hostile repositories stay inert: git runs as your user with hooks, fsmonitor and
  global/system config disabled; writes into your folders refuse symlinks.
- Spawn paths restricted to `spawn-root`; removing a workshop or an orphan requires typing
  its name.
- Classic confinement is required for the workshopd/LXD sockets; the daemon runs as root
  and drops to your user for workshopd access, git, terminal launch and file ownership.

Full threat model: [docs/security.md](docs/security.md).

## Development

```sh
make build                       # Go 1.27+; or: go build -o workshop-spawner .
WS_USER=$USER ./workshop-spawner serve   # or: list, probe, validate, version
make race vet js-test            # what CI runs
```

Outside a snap, configure via `WS_PORT`, `WS_USER`, `WS_WORKSHOP_SOCKET`, `WS_LXD_SOCKET`,
`WS_LXD_PROJECT`, `WS_REFRESH_INTERVAL`, `WS_OPENCODE_CONFIG_DIR`, `WS_SPAWN_ROOT`,
`WS_GIT_ENABLED`, `WS_LXD_ENABLED`, `WS_AUTH_TOKEN`, `WS_NPM_REGISTRY`.

`scripts/m0-probe.sh` diagnoses a host: socket paths, workshopd API payloads, LXD projects
and instance naming. Run it first if something looks off.

The workshopd client lives in `internal/wsd` and implements the v0.9.x REST protocol
(sync/async/error envelopes, changes, exec websockets) with a fake daemon for tests —
if workshop's API evolves, that package is the only place to adjust.

`make demo` serves the UI with seeded workshops on http://127.0.0.1:8490 (`touch
/tmp/ws-demo.stop` to end it); the screenshots above are rendered from it.
See [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow and the rules that must not regress.

## License

GPL-3.0