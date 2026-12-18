# HTTP API

The dashboard UI is a client of this API; scripts can use it too. Routes are registered in
`internal/server/server.go` (`Handler`).

## Conventions

- **Base URL:** `http://127.0.0.1:<port>` (default port 8484). The `Host` header must be
  `127.0.0.1`, `localhost` or `[::1]`, optionally with the configured port; anything else
  gets `403` (DNS-rebinding defense).
- **Auth:** when `auth-token` is set, every route except `/healthz` needs
  `Authorization: Bearer <token>` (scheme case-insensitive). There is no query-string token.
- **CSRF:** `POST`/`PUT`/`DELETE` need `X-CSRF-Token: <token>`. The token is in the
  `<meta name="csrf-token">` of any page (also set as an `HttpOnly`, `SameSite=Strict`
  cookie). A present `Origin` must equal `http://<Host>` exactly.
- **Bodies:** JSON, at most 4 MiB.
- **Responses:** JSON. Success: `{"ok": true, ...fields}`. Failure:
  `{"ok": false, "error": "<message>"}` with 400 (bad input), 401 (auth), 403 (host/origin/CSRF),
  404 (unknown workshop/job/device), 422 (stored config is invalid JSON), 500 or
  502 (workshopd or LXD failed). `GET /api/snapshot` and `POST /api/refresh` return the
  snapshot object directly, without the `ok` wrapper.
- **Identity:** a workshop is addressed by `{pid}/{name}`, its workshopd project ID and
  workshop name, as listed in the snapshot.

## Long-running work: changes and jobs

- **Changes** are workshopd's own async operations (lifecycle actions). An action returns a
  `changeId`; poll `GET /api/changes/{id}` until `ready` is true; `err` holds the failure.
- **Jobs** are Spawner's multi-step operations (spawn, apply config, upgrade opencode,
  install/uninstall squad). They return a `jobId`. A job is
  `{id, kind, status: "running"|"done"|"error", steps: [{name, status, detail}], error, result, createdAt}`,
  with step status `pending|running|done|error|skipped`. Cancelling sets `status: "error"`,
  `error: "cancelled"`. Finished jobs are kept for an hour (at most 500 jobs).

## Health

| Method | Path | Result |
| --- | --- | --- |
| GET | `/healthz` | `{status, workshopd, lxd, lxdEnabled}`. `status` is `ok` (200), `starting` (200, no refresh completed yet), or `degraded` (503: workshopd, or LXD when enabled, failed the last refresh). Read from the cached snapshot; never calls the daemons. No auth. |

## Inventory

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/snapshot` | | Snapshot: `{entries, orphans, daemonVersion, daemonError, lxdError, refreshInterval, takenAt}` |
| POST | `/api/refresh` | `{}` | Refreshes now (concurrent callers share one run), returns the snapshot |
| GET | `/api/workshops/{pid}/{name}` | | `{entry, actions?, definition?}`; `actions` are workshop.yaml actions, `definition` the file contents |

An **entry** carries `projectId, projectPath, name, definitionPath, base, runtime, status,
running, launched, hostname, notes, sdks, git, stats, lockId, orphaned, opencode, squad`.
`running` is the normalized state (workshopd reports `Ready` or `Running`). `launched: false`
means only a definition file exists.

## Lifecycle

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| POST | `/api/workshops/{pid}/{name}/actions` | `{"action": "start"\|"stop"\|"launch"\|"refresh"\|"restore"\|"remove", "confirm"?}` | `{changeId}`. `remove` requires `confirm` equal to the workshop name. |
| GET | `/api/changes/{id}` | | `{change}`: `{id, kind, summary, status, ready, err, tasks: [{summary, status, progress: {done, total}, log}]}` |
| POST | `/api/changes/{id}/abort` | `{}` | `{change}` |
| POST | `/api/workshops/{pid}/{name}/terminal` | `{}` | Opens the user's terminal emulator inside the workshop, in the project folder. 500 when no graphical session is found. |

## Spawn

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/sdks/find?q=` | | `{sdks}` from the SDK Store |
| GET | `/api/sdks/{name}` | | `{sdk}` with channels |
| POST | `/api/spawn` | see below | `{jobId}` (job kind `spawn`; steps `prepare, register, launch, config, opencode, squad`) |

```json
{
  "path": "/home/me/projects/app",   // absolute, under spawn-root, no symlinked components
  "name": "dev",                      // [a-z0-9][a-z0-9-]*
  "base": "ubuntu@24.04",
  "sdks": [{"name": "opencode", "channel": "latest/stable"}],
  "overwrite": false,                 // replace an existing definition file
  "centralConfig": true,              // mount the central opencode config
  "latestOpencode": true,             // upgrade opencode after launch
  "codingSquad": true                 // install the coding squad
}
```

## Jobs

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/jobs` | | `{jobs}`, newest first |
| GET | `/api/jobs/{id}` | | `{job}` |
| POST | `/api/jobs/{id}/cancel` | `{}` | `{}`; 404 for unknown ids; idempotent |

## opencode

Bulk endpoints take one of: `{"projectId", "name"}` (one workshop), `{"targets": [{"projectId", "name"}, ...]}`
(a selection; duplicates collapse, unknown targets 404), or `{"all": true}`.

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/opencode/config` | | `{path, exists, latest, config}`; API keys masked as `********`. 422 `{invalid: true}` without content when the stored file is not valid JSON. |
| PUT | `/api/opencode/config` | `{"config": "<json text>"}` | `{path}`. A `********` value keeps the stored secret. |
| POST | `/api/opencode/apply` | target (see above) | `{jobId}` (kind `apply-config`). Mounts the central config; running workshops are stopped and restarted, and restarted again if a later step fails. |
| POST | `/api/opencode/upgrade` | target | `{jobId}` (kind `upgrade-opencode`); running workshops only |
| GET | `/api/squad` | | `{bundle}`: version, agents, skills and source of the embedded coding squad |
| POST | `/api/squad/install` | target | `{jobId}` (kind `install-squad`) |
| POST | `/api/squad/uninstall` | `{"projectId", "name"}` or `{"all": true}` | `{jobId}` (kind `uninstall-squad`); files you modified are kept |

## Devices (LXD)

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/workshops/{pid}/{name}/devices` | | `{instance, devices: [{name, attrs, bootSafe, passthrough, managed}], serials}`; `managed` marks devices Spawner attached, `serials` are host ttyUSB/ttyACM devices |
| POST | `.../devices/attach` | `{"path": "/dev/ttyUSB0"}` | `{device, type}`: a boot-safe `unix-hotplug` device matched by USB vendor/product |
| POST | `.../devices/detach` | `{"device": "<name>"}` | `{}`; only passthrough devices can be detached; workshop-managed ones (root disk, mounts, tunnels) are refused with 400 |
| POST | `.../devices/make-safe` | `{"device": "<name>"}` | `{kind}`: converts a plain `unix-char` device into a boot-safe one |

## Orphans

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| POST | `/api/orphans/{name}/remove` | `{"confirm": "<name>"}` | `{}`. Deletes an LXD instance that looks like a workshop but has no project. Re-checked against a fresh inventory first; 404 if it is no longer an orphan. 400 when LXD is disabled. |

## Settings

| Method | Path | Body | Result |
| --- | --- | --- | --- |
| GET | `/api/settings` | | `{settings: {port, workshopSocket, lxdSocket, refreshInterval, user, opencodeConfigDir, spawnRoot, gitEnabled, lxdEnabled, authTokenSet, inSnap}}` |
| PUT | `/api/settings` | `{"<key>": "<value>", ...}` | `{restartRequired: true}`. Editable keys: `refresh-interval, git-enabled, lxd-enabled, auth-token, opencode-config-dir, spawn-root, user`. All keys are validated before any is applied; on failure nothing changes and the 400 body has `errors: {key: message}`. |

## Pages

`GET /` (inventory), `/w/{pid}/{name}` (detail), `/spawn`, `/config`, `/settings`, and
`/static/*` (embedded assets).
