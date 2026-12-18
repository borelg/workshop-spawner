# Workshop Spawner

A local dashboard for every [Canonical Workshop](https://snapcraft.io/workshop) on your machine.
See which folder each workshop belongs to and what state it's in, then spawn, start, stop,
update or open a shell in any of them without typing a single `workshop` command.

![Inventory: four workshops, two selected for a bulk update](docs/screenshots/inventory-dark.png)

<sub>Demo data. Spawner binds to 127.0.0.1 only and needs no account.</sub>

## What it does

- Lists every workshop with its project folder, status, SDKs, git branch, CPU and RAM, and
  when you last used it. Click a status in the summary bar to filter by it.
- Opens your terminal inside a workshop, already in its project folder.
- Spawns a workshop from one form. Spawner writes `workshop.yaml`, launches it, mounts your
  central opencode config, upgrades opencode and installs the coding squad.
- Starts, stops, refreshes, restores and removes workshops, with live progress and abort.
- Updates opencode, applies config or installs the squad on the workshops you tick, or on
  all of them.
- Keeps one `opencode.json` for every workshop. Edit it once in the browser; API keys stay
  masked and are stored `0600`.
- Attaches ESP32, Arduino and other ttyUSB/ttyACM devices so the workshop still boots when
  they're unplugged.
- Finds LXD instances left behind without a project folder and deletes them once you type
  the name.

### Spawn

Search the SDK Store as you type, pick SDKs, override a channel if you need to.

![Spawn form with opencode and python selected](docs/screenshots/spawn-dark.png)

### Jobs

Spawns, config applies, upgrades and squad installs run as jobs. The header badge shows them on
every page, so you can leave a long spawn running, come back, and cancel it if you change
your mind.

![Jobs panel: a config apply and an opencode update on two workshops](docs/screenshots/jobs-dark.png)

### One workshop

Lifecycle actions, resource stats, opencode status, SDK mounts and tunnels, devices, and
the definition file. Removing a workshop asks you to type its name.

![Detail page for edge-gateway](docs/screenshots/detail-dark.png)

### Central opencode config

API keys are masked. Leave `********` in place to keep the stored value. Applying the config
to a running workshop stops and restarts it; if anything fails after the stop, Spawner starts
it again.

![Central config editor in the light theme](docs/screenshots/config-light.png)

## Install

You need Ubuntu (or WSL) with [Workshop](https://ubuntu.com/workshop) and LXD:

```sh
sudo snap install lxd --channel=6/stable
sudo snap install workshop --classic
```

Build and install Spawner with [snapcraft](https://snapcraft.io/snapcraft):

```sh
git clone https://github.com/borelg/workshop-spawner.git
cd workshop-spawner
snapcraft pack
sudo snap install --classic --dangerous ./workshop-spawner_*_amd64.snap   # or _arm64
sudo snap set workshop-spawner user=$USER
sudo snap restart workshop-spawner
```

Open **http://127.0.0.1:8484**. Your workshops are already listed.

Set `user`. It tells the daemon whose workshops, files and config to manage; without it
Spawner sees root's workshop list, which is empty.

Installing a newer snap upgrades in place and keeps your settings; `sudo snap revert
workshop-spawner` goes back. The version comes from `git describe`: a tag such as `0.2.0`,
or a commit hash such as `ad42172` between tags.

## First five minutes

1. Check that every workshop shows up with the right folder. If git info is missing, hover
   the `git?` badge for the reason.
2. Click **Terminal** on a row. A terminal opens inside that workshop, in its project folder.
3. Open *opencode config*, paste your `opencode.json` (providers, models, keys), save, then
   click *Apply to all workshops*.
4. Click *Spawn workshop*, pick a folder and SDKs, and submit. The job runs prepare →
   register → launch → config → opencode → squad.
5. Outdated opencode versions are flagged with ↑. Tick those rows and click *Update opencode
   on selected*.

## Coding squad

A small team of opencode agents, installed into the project's `.opencode/` folder. It works
per workshop, needs no stop or remount, and sits alongside the central config.

| Agent | Job |
| --- | --- |
| `squad-lead` (primary) | Plans, sends each task to a fresh subagent, enforces review gates and a capped fix loop. Edits docs only, never code. |
| `implementer` | Writes the test first, keeps diffs small, reports commits and test output. |
| `tester` | Adds edge-case tests and runs the full suite, lint and typecheck. Reports failures; doesn't fix them. |
| `critic` | Read-only adversarial review: one verdict on the spec, one on code quality. Critical and important findings block. |

It also ships a `/squad <task>` command and these skills: `coding-squad` (the workflow), a
subset of [superpowers](https://github.com/obra/superpowers) (MIT, pinned v7.1.0:
brainstorming, writing-plans, test-driven-development, systematic-debugging,
verification-before-completion, requesting-code-review, receiving-code-review), and the
`ui-ux-pro-max` and `web-design-guidelines` UI skills.

Install it from the spawn form, from a workshop's page, or on many workshops at once from the
inventory or config page. Agent files are rendered for the workshop's opencode version (1.x
and 2.x permission formats). A manifest (`.opencode/coding-squad.json`) tracks the files the
squad owns, so updates overwrite only those, uninstall keeps any you edited, and your own
`.opencode` files are never touched. Restart opencode inside the workshop to load the squad.

## Removing workshops

Removing a workshop deletes its environment and keeps the definition file. It stays listed
as *Not launched*, and **Launch** recreates it. Delete `workshop.yaml` (or
`.workshop/<name>.yaml`) to drop it from the list.

## Serial devices

The **Devices** panel on a workshop's page lists its passthrough devices and the serial
devices plugged into the host. **Attach** adds one as an LXD `unix-hotplug` device matched by
USB vendor and product ID: the workshop boots without it, picks it up when you plug it in,
and your user owns it inside. A plain `unix-char` device added elsewhere refuses to boot when
unplugged; **Make boot-safe** converts it. **Detach** removes passthrough devices and refuses
workshop-managed mounts and tunnels.

## Configuration

`sudo snap set workshop-spawner <key>=<value>`, then `sudo snap restart workshop-spawner`.
Invalid values are rejected when you set them (for example `user=root`, a relative path, or
`refresh-interval` under 2s), and the daemon won't start on an invalid environment override.
`workshop-spawner validate key=value` checks a value up front.

| Key | Default | Meaning |
| --- | --- | --- |
| `user` | daemon user | **set this to your username** |
| `port` | `8484` | localhost port |
| `refresh-interval` | `5s` | inventory refresh (server and UI) |
| `opencode-config-dir` | `~/.config/opencode-workshop` | central config directory |
| `spawn-root` | user home | new project folders must be inside it |
| `workshop-socket` | auto-detected | workshopd socket override |
| `lxd-socket` | `/var/snap/lxd/common/lxd/unix.socket` | LXD socket |
| `lxd-project` | `workshop.<user>` | LXD project holding your workshops |
| `git-enabled` | `true` | git enrichment |
| `lxd-enabled` | `true` | resource stats and orphan detection |
| `auth-token` | empty | optional bearer token for UI/API |
| `npm-registry` | `https://registry.npmjs.org` | registry for latest-version checks |

## How it works

One Go binary runs as a snap service. It reads projects, workshops and SDKs from workshopd
through a small proxy that runs as your user, because workshopd answers by the caller's
identity. It gets stats, timestamps and orphans from LXD, and branch and dirty state from
your project folders. The UI is embedded in the binary and polls at the refresh interval.

`GET /healthz` returns `{"status": "ok"|"starting"|"degraded", "workshopd": …, "lxd": …}` (503
when degraded) without a token. Logs are JSON lines in `sudo snap logs workshop-spawner`: one
per mutating or failed request (method, path, status, duration), never tokens or bodies.
`WS_LOG_LEVEL=debug` adds the UI's polling requests.

Details: [architecture](docs/architecture.md) · [HTTP API](docs/api.md).

## Security

Spawner runs as root and can delete workshops, so it is strict about who can reach it:

- It listens on 127.0.0.1 and rejects any `Host` header except localhost, which stops DNS
  rebinding. Set `auth-token` to require a bearer token; it's never accepted in the URL.
- Every change needs a CSRF token and an exact-match `Origin`.
- Cloned repositories can't run code: git runs as your user with hooks, fsmonitor and
  global/system config disabled, and writes into your folders refuse symlinks and hard links.
- The central config is `0600` and API keys never appear in the UI, API or logs.
- New project folders must be inside `spawn-root`. Removing a workshop or an orphan needs its
  name typed out.
- workshopd access, git, the terminal and file ownership all run as your user. Classic
  confinement is required for the workshopd and LXD sockets.

Threat model and the tests behind each defense: [docs/security.md](docs/security.md).

## Development

```sh
make build                       # Go 1.27+; or: go build -o workshop-spawner .
WS_USER=$USER ./workshop-spawner serve   # or: list, probe, validate, version
make race vet js-test            # what CI runs
```

Outside a snap, configure with `WS_PORT`, `WS_USER`, `WS_WORKSHOP_SOCKET`, `WS_LXD_SOCKET`,
`WS_LXD_PROJECT`, `WS_REFRESH_INTERVAL`, `WS_OPENCODE_CONFIG_DIR`, `WS_SPAWN_ROOT`,
`WS_GIT_ENABLED`, `WS_LXD_ENABLED`, `WS_AUTH_TOKEN` and `WS_NPM_REGISTRY`.

`scripts/m0-probe.sh` checks a host: socket paths, workshopd API payloads, LXD projects and
instance naming. Run it first when something looks off.

The workshopd client in `internal/wsd` implements the v0.9.x REST protocol (sync, async and
error envelopes, changes, exec websockets). If Workshop's API changes, that package is the
only one to update; its fake daemon in `internal/wsdfake` covers tests.

`make demo` serves the UI with seeded workshops on http://127.0.0.1:8490 (`touch
/tmp/ws-demo.stop` ends it). The screenshots come from it. Workflow and the rules that must
not regress: [CONTRIBUTING.md](CONTRIBUTING.md).

## License

GPL-3.0
