# Architecture

Workshop Spawner is one Go binary (standard library only, no module dependencies) that
runs as a classic-confinement snap daemon. It serves an embedded web UI and JSON API on
localhost and talks to three things: workshopd, LXD, and your project folders.

```
 browser ──HTTP──▶ server ──▶ inventory.Aggregator ──▶ wsd.Client ──▶ wsdproxy ──▶ workshopd
 (static UI)       │  jobs        │  (refresh loop)        │          (runs as you)
                   │              ├──▶ enrich.LXD ──────────┼──────────────────────▶ LXD socket
                   │              ├──▶ enrich.Git (as you, isolated config) ─▶ project folders
                   │              └──▶ oc.Manager (npm latest, exec in workshop)
                   ├──▶ spawn / squad / oc writes ──▶ fsafe (symlink-safe, chowned to you)
                   └──▶ terminal.Launch (your desktop session)
```

## Process model

- `main.go` subcommands: `serve` (the daemon), `list` and `probe` (CLI diagnostics),
  `validate key=value…` (used by the snap configure hook), `wsd-proxy` (internal child) and
  `version`.
- The daemon runs as **root** (the snap needs the LXD socket). workshopd scopes everything it
  returns by the peer credentials of the socket connection, so root would see root's (empty)
  workshop list. `wsdproxy` starts a child process with the configured user's uid/gid that
  relays a private unix socket to workshopd. The parent restarts it with backoff
  (1s → 30s), removes a stale socket and dial-checks readiness. When the daemon already runs
  as that user (development), no proxy is used.
- Shutdown: SIGINT/SIGTERM cancel the root context and the HTTP server drains for up to 5s.

## Packages (`internal/`)

| Package | Role |
| --- | --- |
| `config` | Settings from `snapctl get` (in a snap) or `WS_*` environment variables; `ValidateValue` / `ValidateSettings` are the single source of validation rules; `SetAll` writes all keys in one `snapctl set` transaction. |
| `wsd` | workshopd REST client (v0.9.x protocol): sync/async/error envelopes, changes (`WaitChange` long-poll with optional timeout), exec over websockets (output capped at 1 MiB per stream), every URL segment path-escaped. The only package to change if workshopd's API evolves. |
| `wsx` | Minimal websocket client/server used by `wsd` exec and the fake daemon. |
| `wsdproxy` | The user-context relay to workshopd described above. |
| `wsdfake` | In-process fake workshopd for tests, with failure knobs: `FailNext`/`FailNextChange`, `FailWaitNext`, `HoldChanges`, `Delay`, exec behaviors. |
| `inventory` | `Aggregator` builds the snapshot: projects and workshops from workshopd, definition-only folders, LXD stats and orphans, git info, opencode/squad annotations. Refresh is single-flight (concurrent callers share a run), bounded to 60s, survives panics, and runs on the configured interval. |
| `enrich` | `Git` (branch/dirty/remote, cached, run as the workshop user with hooks and global/system config disabled, wall-time bounded) and `LXD` (instance state, timestamps, devices, deletion over the LXD socket, parallel state fetches). |
| `oc` | Central opencode config store (`0600`, masked/unmasked API keys), npm latest-version lookup, version detection and upgrade inside a workshop, and `ApplyConfig` (stop → remount → start, restarting the workshop on any failure after the stop). |
| `squad` | Embedded coding-squad bundle (agents, `/squad` command, skills) rendered per opencode major version; manifest-tracked install/update/uninstall confined to the project's `.opencode/`. |
| `spawn` | Validates a spawn request (name, path under `spawn-root`, no symlinked components) and writes `workshop.yaml`. |
| `devices` | Host serial device scan (udev, cached 10s) and boot-safe hotplug conversion rules. |
| `terminal` | Finds your desktop session, picks an installed terminal emulator, and starts it as you in the workshop's project folder (paths shell-quoted). |
| `fsafe` | Writes and mkdirs that refuse symlinks in any path component (fd-relative walks) and chown to the target user. Used for every root-owned write into user directories. |
| `server` | HTTP layer: host/origin/CSRF/token checks, request logging, pages, API handlers, `JobManager`. |

## Data flow

1. `Aggregator.Run` refreshes every `refresh-interval` (default 5s); `POST /api/refresh`
   triggers one on demand. The result is an immutable `Snapshot` read by every handler.
2. The UI polls `/api/snapshot` at the same interval and patches table rows in place
   (pure helpers in `static/lib.js`: status normalization, diffing, sorting, backoff).
3. Lifecycle actions go straight to workshopd and return a change ID; the UI polls the
   change and can abort it.
4. Multi-step work (spawn, apply config, upgrade, squad) runs as a **job** in a goroutine
   under a cancellable context. Steps are recorded in `JobManager`; the header badge and
   jobs panel poll `/api/jobs` on every page, so work stays visible and cancellable after
   navigating away.

## UI

Vanilla ES2020 and CSS embedded with `go:embed` (no build step, no frameworks, no external
assets). `static/app.js` renders pages; `static/lib.js` holds the pure logic that
`node --test` exercises. Design rules: [design-refresh.md](design-refresh.md).

## Logging

`serve` logs JSON lines to stderr (the journal) via `log/slog`; the standard `log`
package is routed through the same handler. Each HTTP request logs method, path (no query
string), status and duration: mutations and errors at INFO, successful reads (UI polling)
at DEBUG. Set `WS_LOG_LEVEL=debug` to see the polling lines too.

## Packaging

`snap/snapcraft.yaml`: core24, classic confinement, `amd64` and `arm64`. The version comes
from `git describe --tags --always --dirty` at build time (`adopt-info`) and is linked into
`main.version`. The configure hook runs `workshop-spawner validate` on every key before
accepting `snap set`.
