# Security model

Spawner runs as root, can create and delete workshops, writes into your home directory and
holds your API keys. These are the threats it is built against and the defense for each.
Every defense below has tests; the file names are given so you can check them.

## Assets and trust boundaries

- **Trusted:** the local user at the dashboard, root, workshopd, LXD.
- **Untrusted:** other web pages open in your browser, the contents of project folders
  (repositories you cloned), names coming from workshopd/LXD rendered in the UI, and
  values passed through `snap set`.
- **Protected:** daemon state (workshops, LXD instances), files outside the intended paths,
  API keys in the central opencode config, and root's ability to run code.

## 1. Remote web pages (CSRF, DNS rebinding)

The server binds to `127.0.0.1` only. That does not stop a web page from making the
*browser* send requests to it, so every request is checked in `server.secure`:

- **Host allowlist.** The `Host` header must be exactly `127.0.0.1`, `localhost` or `[::1]`,
  optionally with the configured port. A rebinding domain like `evil.com` resolving to
  127.0.0.1 is rejected (403) before any handler runs, so it can neither read nor change
  state. Suffix tricks such as `127.0.0.1.evil.com` fail too.
- **Origin check.** On `POST`/`PUT`/`DELETE`, a present `Origin` must equal
  `http://<Host>` exactly.
- **CSRF token.** Mutations need `X-CSRF-Token` matching a random per-process token
  (constant-time compare). The token cookie is `HttpOnly` and `SameSite=Strict`.
- **Optional bearer token** (`auth-token`), constant-time compared, never accepted from the
  query string (it would leak into logs and history). `/healthz` is exempt.
- Response headers: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`,
  `Referrer-Policy: no-referrer`, `Cache-Control: no-store` on `/api/`.

Tests: `server_test.go`, `http_edge_test.go`.

## 2. Hostile repository contents

Git enrichment runs `git` in every project folder, and Spawner writes files into project
folders. A cloned repository can contain configuration that executes code.

- **git runs as you, not root**, with `core.fsmonitor=false`, `core.hooksPath=/dev/null`,
  `--no-optional-locks`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null` and
  `GIT_TERMINAL_PROMPT=0`, under a wall-clock timeout. A repo's `.git/config` fsmonitor or
  hooks setting stays inert. No `safe.directory` override is used.
  Tests: `enrich/git_test.go`, `git_edge*_test.go`.
- **Symlink-safe writes.** Every write root makes into a user directory (spawned
  `workshop.yaml`, squad files, the central config) goes through `fsafe`: each path
  component is opened relative to its parent with `O_NOFOLLOW`, symlinks anywhere in the
  path are refused, the target must be a regular file with a single link (a planted
  hardlink or FIFO is refused before anything is truncated), and files are chowned to you.
  This closes swap races between check and write. Tests: `fsafe/*_test.go`.
- **Squad uninstall is confined.** Manifest keys must be relative paths without `..`, and
  directory cleanup never climbs above the project's `.opencode/`. A planted manifest
  entry like `../../etc/x` deletes nothing. Tests: `squad/*_test.go`.
- **Spawn paths** must be absolute, under `spawn-root`, with no symlinked components.

## 3. Injection

- **Terminal:** the project folder is passed to the terminal emulator shell-quoted
  (`'…'` with embedded quotes escaped); a folder named `x$(touch marker)` runs nothing.
- **workshopd/LXD URLs:** every project ID, workshop name, change ID and instance name is
  path-escaped, so a name like `../other` cannot reach another endpoint.
- **UI:** every API-derived string is escaped with `esc()` before it enters HTML; toasts and
  dialogs use `textContent`.
- **Settings:** `user`, `port`, `refresh-interval`, paths, sockets, `lxd-project`, booleans
  and `npm-registry` are validated by one function (`config.ValidateValue`), used by the
  API, by `config.Load` at startup (fails closed) and by the snap configure hook through
  `workshop-spawner validate`. `user=root` is refused. A settings update validates every key
  before applying any of them, in one `snapctl` transaction.

## 4. Secrets

- The central opencode config is stored with mode `0600`, owned by you.
- API keys are masked (`********`) in the UI and API. Saving a masked value keeps the stored
  secret. If the stored file is not valid JSON, the API returns 422 **without** its content,
  rather than risk sending unmasked keys.
- Request logs record method, path (no query string), status and duration only. Headers
  and bodies are never logged. Test: `health_log_test.go`.

## 5. Destructive actions

- Removing a workshop requires its name in the request (`confirm`), and the UI asks you to
  type it.
- Removing an orphaned LXD instance requires its name too and is re-checked against a fresh
  inventory first, so an instance that became a managed workshop in the meantime is not
  deleted.
- Detaching devices is limited to passthrough devices; workshop-managed disks, mounts and
  tunnels are refused.

## 6. Availability

Timeouts on the HTTP server and the workshopd client, single-flight refresh with panic
recovery, bounded exec output, a proxy that restarts with backoff, and lifecycle recovery
(a workshop stopped for a config remount is restarted if anything later fails) keep a
transient failure from leaving workshops stopped or the daemon wedged. Tests:
`timeouts*_test.go`, `refresh*_test.go`, `lifecycle_test.go`, `oc/*_test.go`.

## Known limits

- Classic confinement is required (workshopd and LXD sockets); the daemon runs as root.
- Anyone with a local account who can reach `127.0.0.1:<port>` can use the dashboard unless
  `auth-token` is set. On multi-user machines, set it.
- `/healthz` is unauthenticated and reveals whether workshopd and LXD are reachable.

## Reporting

Please report vulnerabilities privately to the maintainer via GitHub security advisories on
the repository rather than in a public issue.
