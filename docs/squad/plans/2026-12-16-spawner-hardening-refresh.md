# Workshop Spawner Hardening + Refresh — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use the coding-squad skill to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Execute the accepted proposal (WS1–WS4) plus a professional visual refresh (WS5): fix verified security holes, reliability races, UX bugs; add CI/docs/tests; redesign the dashboard's look.

**Architecture:** Single stdlib-only Go binary, embedded vanilla JS/CSS/templates. Fixes stay in existing packages; one new helper package `internal/fsafe` for symlink-safe root writes; pure JS logic extracted to `static/lib.js` (UMD tail) so node can unit-test it.

**Tech Stack:** Go 1.27 (stdlib only), vanilla ES2020 JS, CSS custom properties, node 18 `node --test` for JS logic only.

**Spec:** `docs/improvement-proposal.md` (findings IDs S1–S6, R1–R7, U1–U7, E1–E7 referenced below).

## Global Constraints

- Zero new Go module dependencies; zero JS build steps/frameworks; all assets stay embedded.
- Localhost-only bind, CSRF + Origin checks, key masking, typed-name removal: never regress.
- Every API-derived string interpolated in JS passes `esc()`; toasts/modals use textContent.
- Both themes first-class; WCAG AA contrast; `prefers-reduced-motion` respected; no FOUC.
- Verification per task: `go build ./... && go vet ./... && go test ./...` plus `go test -race ./...` where concurrency touched; JS logic: `node --test tests/js/`.
- Commits: short imperative subject, repo style; one commit per task minimum.
- Daemon runs as root in production; dev/tests run as unprivileged user — privilege-drop code must no-op when uid == geteuid.

## Review Focus

1. Hostile repo content (symlinks, `core.fsmonitor` hooks, crafted folder names) must never execute code or write/delete outside intended paths → T2, T3, T4 tests.
2. A remote web page (DNS rebinding, cross-origin) must neither read nor mutate daemon state → T1 tests.
3. Transient workshopd/LXD/network failure must not leave workshops stopped, pollers dead, or the daemon crash-looping → T4, T5, T6, T9 tests.
4. Long jobs stay observable and cancellable across page navigation → T7, T11 tests.
5. Odd UI inputs (status "Ready", invalid stored JSON, stale search responses) render correctly and never leak API keys → T6, T9, T10 tests.

## Lead rulings (recorded, user delegated)

- **E7:** delete `new_workshop.sh` (one-off personal bootstrap, superseded by spawn wizard; recoverable in git history). KEEP root `workshop.yaml` + `.workshop.lock` — they define this project's own dev workshop. Add `overlay/` to .gitignore.
- **Screenshots:** no browser in this container (checked: no chromium/firefox). WS5 cannot regenerate PNGs here. T16 removes stale inline README images, documents the regen command (`WS_DEMO=1 go test ./internal/server -run TestDemoScreenshots -v`); PNG files stay in docs/screenshots until regenerated on a host with a browser. Reported to user at completion.
- **WS5 direction:** "calm mission control for workshops". Canonical orange `#E95420` reserved for brand mark + primary action only; semantic colors for state only. Sentence-case labels (kill ALL-CAPS), tabular numerals, mono only for paths/versions/branches. One memorable element: the fleet strip (total + segmented status distribution bar doubling as filters). Quiet chrome: 1px row rules, no card-grid sameness, radius 6px controls / 10px panels, shadow only on overlays. Motion answers actions only (150ms ease-out).
- **U7 folded into T13.** F1–F4 features excluded.
- **JS tests:** pure logic only, via `static/lib.js` UMD tail + `tests/js/*.test.mjs`; DOM behavior verified by code review + demo-server smoke, not automated browser tests (no browser available).

---

### Task T0: Foundation — commit squad feature, LICENSE, CI, Makefile, hygiene (E1, E2, E7)

**Files:**
- Create: `LICENSE` (GPL-3.0 full text, fetch https://www.gnu.org/licenses/gpl-3.0.txt), `.github/workflows/ci.yml`, `Makefile`
- Modify: `.gitignore` (add `overlay/`), delete `new_workshop.sh`
- Commit as-is: all currently modified tracked files + untracked `internal/squad/`, `internal/server/squad.go`, `.opencode/` (the squad feature and its local install)

**Interfaces:** none new. CI job: ubuntu-latest, Go 1.27, steps `go build ./...`, `go vet ./...`, `go test -race ./...`, `node --test tests/js/` guarded by directory existence. Makefile targets: `build test race vet js-test snap demo clean`.

- [ ] Step 1: commit the existing squad work unmodified: `git add -A internal/squad internal/server/squad.go .opencode README.md internal/inventory/inventory.go internal/server/api.go internal/server/server.go internal/server/server_test.go internal/server/static/app.js internal/server/templates/config.html internal/server/templates/spawn.html internal/spawn/spawn.go` → commit "Add coding squad installer and bundle".
- [ ] Step 2: add LICENSE, CI workflow, Makefile, .gitignore entry; `git rm new_workshop.sh`; commit "Add CI, Makefile, GPL-3.0 license; clean dev leftovers".
- [ ] Step 3: verify `go build ./... && go vet ./... && go test ./...` green and `git status --short` shows only expected leftovers (none).

### Task T1: HTTP request hardening (S1)

**Files:** Modify `internal/server/server.go` (secure, page); Test `internal/server/server_test.go`.

**Interfaces:** `func hostAllowed(host string) bool` — hostname (port stripped) must be exactly `127.0.0.1`, `localhost`, or `[::1]`; if a port is present it must equal `s.Cfg.Port`. Origin, when present on mutating requests, must equal `http://` + allowed host[:port] exactly (no suffix matching). Bearer and CSRF comparisons use `crypto/subtle.ConstantTimeCompare`. CSRF cookie gains `HttpOnly: true`. `?token=` fallback removed.

- [ ] Step 1: failing tests: request with `Host: evil.com` → 403; `Host: 127.0.0.1.evil.com` → 403; mutating request `Origin: http://evil.com` with valid CSRF → 403; `Origin: http://127.0.0.1:9999` (wrong port) → 403; `GET /api/snapshot?token=<valid>` → 401; page response cookie has HttpOnly+SameSite=Strict; legitimate loopback flow still 200.
- [ ] Step 2: run, confirm failures.
- [ ] Step 3: implement per interfaces.
- [ ] Step 4: `go test ./internal/server/ -run 'Host|Origin|CSRF|Token' -v` pass; full suite green.
- [ ] Step 5: commit "Harden HTTP layer against DNS rebinding and token leakage".

### Task T2: Symlink-safe writes + manifest containment (S2, S3)

**Files:** Create `internal/fsafe/fsafe.go`, `internal/fsafe/fsafe_test.go`; Modify `internal/squad/squad.go` (ensureDir/writeFileChown → fsafe; Uninstall containment), `internal/spawn/spawn.go` (Validate + writes), `internal/oc/config.go` (save path).

**Interfaces:**
- `fsafe.WriteFile(path string, data []byte, mode os.FileMode, uid, gid int) error` — Lstat every existing path component, refuse any symlink; open final with `O_NOFOLLOW|O_CREATE|O_TRUNC`; fchmod+fchown.
- `fsafe.MkdirAll(dir string, uid, gid int) error` — per-component Lstat, refuse symlinks, mkdir 0755 + chown.
- `fsafe.RelContained(root, rel string) (string, error)` — error on absolute rel or any `..` element after Clean; returns filepath.Join(root, rel).
- Uninstall: every manifest key passes RelContained; dir-cleanup walk bounded by root (verify with traversal fixture).

- [ ] Step 1: failing tests: symlinked target file refused (marker outside root untouched); symlinked intermediate dir refused; manifest key `../../etc/x` refused and nothing deleted; cleanup never removes dirs above root; normal install/uninstall round-trip still works.
- [ ] Step 2: confirm RED. Step 3: implement. Step 4: `go test ./internal/fsafe/ ./internal/squad/ ./internal/spawn/ ./internal/oc/ -v` + full suite green. Step 5: commit "Make root-owned writes symlink-safe and confine squad uninstall".

### Task T3: git enrichment privilege drop + config isolation (S4)

**Files:** Modify `internal/enrich/git.go`, `main.go:75`; Create `internal/enrich/git_test.go`.

**Interfaces:** `enrich.NewGit(ttl time.Duration, uid, gid int) *Git`. `run()`: when `uid != os.Geteuid()`, set `SysProcAttr.Credential{Uid, Gid, Groups}`; env adds `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_TERMINAL_PROMPT=0`; args prepend `-c core.fsmonitor=false -c core.hooksPath=/dev/null --no-optional-locks`; REMOVE the `safe.directory` override.

- [ ] Step 1: failing tests: fixture repo whose `.git/config` sets `core.fsmonitor` to a script writing a marker → after Info(), marker absent and branch still reported; fixture with malicious `core.hooksPath` similarly inert; normal repo branch/dirty/remote correct; credential drop asserted via exported-for-test hook or by running fixture as subordinate uid when euid==0 (skip otherwise).
- [ ] Step 2: RED. Step 3: implement. Step 4: `go test ./internal/enrich/ -v` + full suite. Step 5: commit "Run git enrichment as the workshop user with isolated config".

### Task T4: Settings validation + terminal arg escaping (S5, S6)

**Files:** Modify `internal/config/config.go`, `internal/server/api.go` (apiPutSettings), `internal/terminal/terminal.go`, `main.go` (usage + `validate` subcommand), `snap/hooks/configure`; Test `internal/config/config_test.go`, `internal/terminal/terminal_test.go`, `internal/server/server_test.go`.

**Interfaces:**
- `config.ValidateValue(key, value string) error` and `config.ValidateSettings(vals map[string]string) error` — user: existing non-root account; port 1–65535; refresh-interval parseable ≥2s; spawn-root/opencode-config-dir: absolute, not `/`; sockets absolute; lxd-project non-empty; bools parseable; npm-registry http(s) URL; auth-token free.
- apiPutSettings: validate ALL keys before applying ANY (atomic), 400 with per-key errors.
- CLI: `workshop-spawner validate key=value ...` → exit 1 + message on invalid; configure hook validates every key through it.
- `terminal.shellQuote(s string) string` = `'` + ReplaceAll(s, `'`, `'\''`) + `'`; used for the project dir in emulator args.

- [ ] Step 1: failing tests: `user=root` rejected; multi-key body with one bad key applies nothing; hook rejects bad refresh-interval (invoke binary validate); folder name `x$(touch marker)` produces no marker and terminal command contains quoted literal.
- [ ] Step 2: RED. Step 3: implement. Step 4: targeted tests + full suite. Step 5: commit "Validate settings everywhere and shell-quote terminal paths".

### Task T5: wsd exec bounds, proxy restart, URL escaping (R2, R4, R5)

**Routed minors (lead rulings):** config.Load must validate ALL provided keys via ValidateValue (env WS_USER=root parity gap); fsafe.go add `//go:build linux`; squad manifest Remove tolerate ENOENT (idempotency); spawn Validate error wording ("must not traverse symlinks" → EvalSymlinks resolves; say "symlinked components are refused"); bearer scheme compare case-insensitive (RFC 7235) in server.go secure().

**Files:** Modify `internal/wsd/exec.go`, `internal/wsd/client.go`, `internal/wsdproxy/proxy.go`, `internal/server/api.go` (single-target upgrade validation); Tests in respective `_test.go`.

**Interfaces:** exec output capped at 1 MiB per stream (truncate + note); reader goroutines joined (WaitGroup/channel) before buffers are read after flush timeout. Proxy: `cmd` guarded by mutex; restart retries with backoff 1s→30s cap, indefinitely. Client: `url.PathEscape` on every pid/name URL segment. apiUpgradeOpencode single-target: pid/name must exist in current inventory else 404.

- [ ] Step 1: failing tests: chatty exec (fake daemon writes >1MiB) returns capped output, no race under `-race`; proxy restart loop survives repeated failures (fake exit) and never orphans; name `../other` escaped in request path; upgrade of unknown workshop 404.
- [ ] Step 2: RED. Step 3: implement. Step 4: `go test -race ./internal/wsd/ ./internal/wsdproxy/ ./internal/server/` green. Step 5: commit "Bound exec output, fix proxy restart race, escape workshopd URLs".

### Task T6: ApplyConfig restart + masking fail-closed (R3, R6)

**Files:** Modify `internal/oc/manage.go`, `internal/server/api.go` (config GET), `internal/server/static/app.js` (config page); Tests `internal/oc/oc_test.go`, `internal/server/server_test.go`.

**Interfaces:** ApplyConfig: after a stop, ANY subsequent error path attempts start again (best-effort, logged) and reports partial failure in result. Config GET: stored content that fails `json.Valid` → 422 `{"ok":false,"error":"stored config is not valid JSON","invalid":true}` with NO raw content; UI shows blocking warning banner + client-side `JSON.parse` lint before save.

- [ ] Step 1: failing tests: remount failure after stop → fake daemon shows workshop running again; invalid stored config → response body contains no key material and status 422.
- [ ] Step 2: RED. Step 3: implement. Step 4: targeted + full suite. Step 5: commit "Restart workshops after failed apply; fail closed on invalid config".

### Task T7: JobManager correctness + jobs API (R1)

**Files:** Modify `internal/server/jobs.go`, `internal/server/api.go`, job-starting handlers (spawn/apply/upgrade/squad); Test `internal/server/jobs_test.go` (new), `server_test.go`.

**Interfaces:**
- `Get(id)` deep-copies Steps and Result under mutex. `List() []Job` (CreatedAt desc). `RegisterCancel(id string, cancel context.CancelFunc)`. `Cancel(id string) bool`. Prune on New: finished jobs older than 1h evicted, hard cap 500.
- `GET /api/jobs` → `{"jobs":[...]}`; `POST /api/jobs/{id}/cancel` → `{"ok":true}` (404 unknown).
- Job handlers run under `context.WithCancel(context.Background())`, register cancel, honor ctx in step loop and wsd waits.

- [ ] Step 1: failing tests: `-race` concurrent Step/Get/List; cancel marks job error "cancelled" and stops further steps; List ordering; prune evicts old finished jobs.
- [ ] Step 2: RED. Step 3: implement. Step 4: `go test -race ./internal/server/` green. Step 5: commit "Fix job snapshot race; add jobs list and cancel API".

### Task T8: Timeouts, single-flight refresh, caches (R7)

**Files:** Modify `internal/server/server.go`, `internal/wsd/client.go`, `internal/inventory/inventory.go`, `internal/devices/devices.go`; Tests `inventory_test.go`, `server_test.go`.

**Interfaces:** http.Server ReadTimeout 15s / WriteTimeout 120s / IdleTimeout 120s. wsd client honors its timeout field per request (default 30s). Inventory Refresh single-flight (concurrent callers share one run); udev scan cached 10s; LXD instance-state fetches parallelized per cycle.

- [ ] Step 1: failing tests: two concurrent Refresh calls produce one workshopd project fetch (fake counts); server timeouts asserted non-zero; slow workshopd (fake delays) bounded by client timeout.
- [ ] Step 2: RED. Step 3: implement. Step 4: full suite + `-race`. Step 5: commit "Add server/client timeouts and coalesce inventory refresh".

### Task T9: JS status normalization + polling resilience + search race (U1, U2, U6)

**Files:** Create `internal/server/static/lib.js`, `tests/js/lib.test.mjs`; Modify `internal/server/static/app.js`, `internal/server/templates/layout.html` (script tag).

**Interfaces (lib.js, UMD tail `module.exports` when present):**
- `statusKey(entry)` → `"running"|"stopped"|"other"` using `entry.running` boolean first, status string fallback (`Running`/`Ready` → running).
- `statusLabel(key)` → `"Running"|"Stopped"|"Not launched"`.
- `backoffDelay(attempt)` → min(30000, 1000 * 2^attempt) with ±20% jitter deterministic seed param.
- app.js: KPI counts/filters use statusKey; job/change pollers retry with backoff and resume; ONE poller per panel (starting cancels previous); on 401 pause all polling and show token modal once until resolved; SDK search uses AbortController + request sequence token; result list arrow-key navigation.
- [ ] Step 1: failing node tests for lib.js (Ready entry counts running; backoff caps at 30s); failing behavior verified by reading + demo smoke after.
- [ ] Step 2: RED (node). Step 3: implement. Step 4: `node --test tests/js/` + full go suite (embed compiles). Step 5: commit "Normalize workshop status; make polling resilient; sequence SDK search".

### Task T10: Keyed rendering + detail interval (U3)

**Files:** Modify `internal/server/static/app.js` (inventory render, detail page); `tests/js/lib.test.mjs` if pure helpers added.

**Interfaces:** inventory rows keyed by `pid/name`; per-cell patch for status/cpu/ram/lastUsed/oc/git; full row rebuild only on add/remove/reorder; detail poll uses `snapshot.refreshInterval` (min 2s) and re-renders only sections whose data changed (string-equality per section).

- [ ] Step 1: add lib helper `diffEntries(prev, next)` → {added, removed, changedKeys} with node tests (stable keys, change detection).
- [ ] Step 2: RED. Step 3: wire into app.js render paths. Step 4: node tests + go suite; demo-server smoke: selection survives a poll tick. Step 5: commit "Patch inventory rows in place; honor refresh interval on detail".

### Task T11: Jobs visibility UI (U4, consumes T7)

**Files:** Modify `internal/server/static/app.js`, `templates/layout.html`, `static/app.css`.

**Interfaces:** header badge with running-job count (polls `GET /api/jobs` at refresh interval); clicking opens jobs panel listing active+recent jobs with steps, error, and Cancel button (`POST /api/jobs/{id}/cancel`); panel available on every page; spawn navigates away safely — progress reattachable.

- [ ] Step 1: server test: jobs endpoint shape consumed by UI (fields id/kind/status/steps). Step 2: implement UI. Step 3: go suite + node tests + demo smoke (start spawn, navigate, reattach, cancel). Step 4: commit "Show active jobs everywhere with reattach and cancel".

### Task T12: Inventory power features (U5)

**Files:** Modify `internal/server/static/app.js`, `templates/inventory.html`, `static/app.css`, `internal/server/api.go`, `internal/enrich/lxd.go` (DeleteInstance if missing), `internal/server/devices.go` or new orphan handler; Tests `server_test.go`.

**Interfaces:** sortable columns (name/status/lastUsed; `aria-sort`); row checkbox selection; bulk buttons act on selection when non-empty else all (label reflects scope); orphan remove: `POST /api/orphans/{name}/remove` body `{"confirm":"<name>"}` → LXD delete, typed-name modal reused; empty table hides wrapper border.

- [ ] Step 1: failing server tests: orphan remove requires exact confirm else 400; unknown instance 404; success deletes via fake LXD.
- [ ] Step 2: RED. Step 3: implement backend + UI. Step 4: suite + demo smoke. Step 5: commit "Add sorting, scoped bulk actions and orphan cleanup".

### Task T13: WS5 visual refresh + U7 (design pass required)

**Files:** Rewrite `internal/server/static/app.css`; Modify all `templates/*.html`, `static/app.js` render markup only (no logic changes beyond markup/classes); `tests/js` untouched.

**Interfaces/design contract (lead direction, implementer runs frontend-design skill pass and may refine within it):**
- Tokens: dark base `#101418` graphite / light `#F7F8F9` cool paper; ink `#1B1F24`; brand orange `#E95420` ONLY brand mark + primary CTA; semantic run `#2E9E5B`, warn `#C77D0A`, danger `#D64545`, idle gray. AA contrast both themes.
- Type: system-ui stack; scale 12/13/14/16/20/28; sentence-case labels; `font-variant-numeric: tabular-nums` for stats; mono only paths/versions/branches.
- Fleet strip: ONE panel — total count + segmented status distribution bar; legend segments are the filter buttons (keep aria-pressed + counts). Replaces four identical cards.
- Table: sentence-case 12px headers, 1px row rules, no vertical borders, sticky thead, hover row tint; status as dot+word not heavy pills; meters thin with tabular value.
- Chrome: radius 6 controls / 10 panels; shadows only modal/toast; spacing 8px scale; max-width 1280.
- Motion: 150ms ease-out interactive states + job step transitions only; reduced-motion disables.
- U7: live regions limited to job-step updates and toasts (errors assertive); `inert` on background while modal open; <760px inventory becomes card list; toast width `min(440px, 100vw - 32px)`; no text below 12px.
- [ ] Step 1: implementer writes short design note (tokens + wireframe) in commit message or docs/design-refresh.md, self-critiques against frontend-design defaults list.
- [ ] Step 2: implement CSS/templates/markup. Step 3: go suite + node tests green; demo smoke both themes; contrast spot-checks documented. Step 4: commit "Refresh dashboard visual identity: fleet strip, quiet chrome, responsive a11y".

### Task T14: Fake-daemon failure injection + git tests (E3)

**Files:** Modify `internal/wsdfake/fake.go`; Create/extend `internal/server/server_test.go` lifecycle tests, `internal/enrich/git_test.go` gaps (timeout, badge reasons).

**Interfaces:** fake gains `FailNextChange(action string, err error)`, `HoldChanges(d time.Duration)`; tests cover change-error envelope, wait timeout, abort path for launch/stop/remove.

- [ ] Step 1: failing tests using new fake knobs. Step 2: RED. Step 3: implement knobs + tests. Step 4: full suite `-race`. Step 5: commit "Inject failures in fake daemon; cover lifecycle error paths".

### Task T15: Snap versioning/arch + real healthz + logging (E4, E5)

**Files:** Modify `snap/snapcraft.yaml`, `main.go`, `internal/server/server.go` (healthz + request log), logging via `log/slog`.

**Interfaces:** snapcraft `adopt-info` + `craftctl set version=$(git describe --tags --always)`; `architectures: [amd64, arm64]`; grade stays devel until release. `/healthz` → JSON {status: ok|degraded, workshopd: bool, lxd: bool} (200 ok, 503 degraded). slog JSON handler default; request log middleware (method, path, status, ms; no tokens/keys).

- [ ] Step 1: failing tests: healthz degraded when fake workshopd down; request log line contains no auth token. Step 2: RED. Step 3: implement. Step 4: suite green; `snapcraft pack` NOT run here (no snapcraft in container — record gap). Step 5: commit "Derive snap version from git; real healthz; structured logging".

### Task T16: Docs + README truth-up (E6)

**Files:** Create `docs/architecture.md`, `docs/api.md`, `docs/security.md`, `CONTRIBUTING.md`; Modify `README.md` (remove stale inline screenshots per ruling, keep regen command; document jobs API, validate subcommand, new settings validation, healthz).

- [ ] Step 1: write docs from actual code (endpoints table from api.go routes; security model incl. new Host/Origin/symlink/git defenses). Step 2: verify every documented endpoint exists (grep cross-check). Step 3: commit "Document architecture, API, security model; refresh README".

### Final: whole-branch critic review + verification

- [ ] Critic on full range T0-base..HEAD (most capable model), both verdicts.
- [ ] One fix wave if needed; `verification-before-completion`: fresh `go build/vet/test -race`, `node --test`, git log, gap list (snapcraft pack, PNG screenshots) reported to user.
