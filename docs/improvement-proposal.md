# Workshop Spawner — Improvement Proposal

Status: **awaiting acceptance** · Date: 2026-12-16 · Baseline: `a1c02cd` + uncommitted squad feature

## Method and baseline

Three parallel read-only analyses (backend, frontend/UX, engineering ops) plus lead
verification of every Critical finding against the code. Baseline health:

```
go build ./...   OK
go vet ./...     OK
go test ./...    ok — 12 packages pass (config, devices, enrich, inventory, oc,
                 server, spawn, squad, terminal, wsd, wsdproxy, wsx)
```

~7.1k lines of stdlib-only Go, ~1.8k lines of vanilla JS/CSS/templates. No external
dependencies, no CI. Findings below cite `file:line`; items marked **verified** were
confirmed by reading the code, others are analyst-reported and must be re-confirmed
before fixing.

## What is already good (do not regress)

- Deliberate privilege separation for workshopd (user-context socket proxy) and terminal launch.
- Real security tests: CSRF/origin, bearer auth, typed-name removal, key masking, spawn-root escape.
- `internal/wsd` isolates the workshopd v0.9 protocol behind a realistic fake daemon.
- Atomic 0600 config saves with mask/restore; solid spawn input validation.
- UI hygiene: universal `esc()`, no XSS sinks found, focus-trapped modals, FOUC-free theming,
  skip-if-unchanged rendering, visibility-aware polling.

## WS1 — Security hardening (P0, all verified)

The daemon runs as root (classic snap); only the wsd proxy and terminal drop credentials.
That makes these four issues privilege-escalation paths, not theoretical nits.

| ID | Sev | Evidence | Issue → proposal | Effort |
|----|-----|----------|------------------|--------|
| S1 | Critical | `server.go:112-135,146` | DNS rebinding bypasses Origin check (suffix match on attacker-controlled `r.Host`); CSRF cookie not HttpOnly; token compared non-constant-time; `?token=` query fallback leaks into history/logs. → Allowlist Host (`127.0.0.1`/`localhost`/`[::1]`), pin Origin to the configured loopback origin, HttpOnly cookie, `subtle.ConstantTimeCompare`, drop query-token fallback. | S |
| S2 | Critical | `squad.go:257-278`, `spawn.go:104,113`, `oc/config.go:69-77` | Root writes/chowns follow symlinks in user-writable project dirs (`os.WriteFile`, `os.Stat`). A symlink planted in a cloned repo (e.g. `.opencode/agent/x.md → /etc/cron.d/evil`) turns Install/Spawn into arbitrary root file write. → Symlink-resistant writes (`Lstat`/`O_NOFOLLOW`), reject symlinked path components, `EvalSymlinks` containment in spawn validation. | M |
| S3 | Critical | `squad.go:352-378` | Uninstall trusts user-writable manifest keys: `../..` paths with a matching hash delete arbitrary files as root; empty-dir cleanup walks above `.opencode`. → Reject absolute/`..` keys, confine removal and dir cleanup to the squad root. | S |
| S4 | Critical | `enrich/git.go:56-63` | git runs **as root** every refresh with `-c safe.directory` overriding ownership protection; a repo-controlled `core.fsmonitor` hook executes during `git status`. Drive-by root code execution from merely listing a malicious repo. → Run git with dropped credentials (as the configured user, like `terminal.go:230`); additionally force `core.fsmonitor=false`, `GIT_CONFIG_NOSYSTEM`, neutral `GIT_CONFIG_GLOBAL`, `--no-optional-locks`. | M |
| S5 | Important | `api.go:459`, `snap/hooks/configure` | Settings API accepts `user=root`, `spawn-root=/` etc. unvalidated and applies multi-key bodies partially; configure hook validates only `port`, so bad values crash-loop the daemon after restart. → Validate all keys in both places (non-root existing user, absolute bounded paths, sane intervals), apply atomically. | S |
| S6 | Important | `terminal.go:36` (reported) | Project dir embedded via Go `%q` inside shell double quotes does not escape `$()`/backticks → command substitution from a crafted folder name (as the user). → Single-quote shell escaping or argv-passed dir. | S |

Acceptance: regression tests per item (rebinding-style Host/Origin requests rejected;
symlink fixture refused; traversal manifest refused; fsmonitor-hook fixture never executes;
invalid settings rejected atomically). `go test -race ./...` green.

## WS2 — Reliability and correctness (P1)

| ID | Sev | Evidence | Issue → proposal | Effort |
|----|-----|----------|------------------|--------|
| R1 | Important | `jobs.go:48-56` (verified) | `Get` returns a shallow copy sharing the `Steps` backing array that `Step()` mutates under lock → JSON encode races with writers. Jobs map never pruned; no list/cancel API. → Deep-copy under mutex, TTL eviction, `GET /api/jobs` + cancel endpoint (enables U4). | M |
| R2 | Important | `wsd/exec.go:127` (reported) | After flush timeout, output buffers read while reader goroutines may still write (race); buffers unbounded → OOM on chatty exec. → Cap output, stop/synchronize readers before reading. | S |
| R3 | Important | `oc/manage.go:153` (reported) | ApplyConfig stops a running workshop but returns on remount/start failure without restarting → workshops left stopped. → Best-effort restart on any post-stop error, report partial failure. | S |
| R4 | Important | `wsdproxy/proxy.go:73` (reported) | Restart goroutine reassigns captured `cmd` while cleanup reads `cmd.Process` (race, can orphan the new process); gives up permanently after one failed restart. → Mutex-guard process handle, backoff/retry. | S |
| R5 | Important | `wsd/client.go:92`, `api.go:397` (reported) | pid/name joined into URLs with `path.Join` (collapses `..`); single-target upgrade skips inventory validation. → `PathEscape` segments, validate pid/name against inventory on every endpoint. | S |
| R6 | Minor | `api.go:282`, `app.js:937` (reported) | Invalid-JSON stored config returned **raw, unmasked** (masking fails open), contradicting README's "never shown back in full"; UI ignores the `warning` field. → Refuse to serve unparseable content (or best-effort mask), surface warning, client-side JSON lint before save. | S |
| R7 | Minor | `server.go:199`, `inventory.go:133` (reported) | Only ReadHeaderTimeout set; wsd client timeout field unused; no single-flight refresh (ticker + manual POST overlap); serial LXD/udev calls every 5s. → Full server timeouts, per-request deadlines, single-flight + short-TTL caches for udev/LXD state. | M |

## WS3 — Dashboard UX (P2)

| ID | Sev | Evidence | Issue → proposal | Effort |
|----|-----|----------|------------------|--------|
| U1 | Important | `app.js:373-394` (verified) | KPI counts/filter match literal `"Running"` but workshopd reports `"Ready"` → Running tile shows 0 and its filter silently matches nothing. → Normalize via `e.running` / shared status mapping. | S |
| U2 | Important | `app.js:263,316,609,696` (reported) | One transient fetch error permanently stops job/change polling; busy flags reset after POST so a second action starts a second poller writing the same panels; 401 modal reopens every poll. → Backoff retry, one poller per panel, pause polling when unauthenticated. | M |
| U3 | Important | `app.js:400-442,844` (verified 10s hardcode) | Whole tbody re-rendered every poll (CPU meters always change) destroys selection/hover; detail page hardcodes 10s, ignores configured refresh-interval, rebuilds all sections + rebinds handlers each tick. → Keyed row/cell-level updates, honor configured interval, render changed sections only. | M |
| U4 | Important | `api.go:165`, `app.js:913` (reported) | Navigating away from a spawn (up to 30 min) loses all progress visibility; README's "abort" exists only for workshopd changes, not jobs. → Header active-jobs indicator, reattach on any page, cancel button (needs R1). | M |
| U5 | Minor | `app.js:393-459` (reported) | No column sorting, no row selection for scoped bulk actions (only global "all"), orphan list view-only, hidden table leaves empty bordered strip. → Sort, selection-scoped bulk actions, orphan cleanup action. | M |
| U6 | Minor | `app.js:877-892` (reported) | SDK search responses not sequenced/aborted (stale response can overwrite newer); no arrow-key navigation. → AbortController/request tokens, listbox semantics. | S |
| U7 | Minor | `inventory.html:44`, `layout.html:42`, `app.css:252,278,370` (reported) | aria-live wraps whole panels re-rendered every 1.5s (screen readers re-announce everything); background not inert during modals; 900px forced table scroll on mobile, fixed-width toasts, 9.5px labels. → Targeted live regions, inert background, responsive table/card pattern, viewport-relative toasts, larger minimum labels. | M |

## WS4 — Engineering and packaging (P3)

| ID | Sev | Evidence | Gap → proposal | Effort |
|----|-----|----------|----------------|--------|
| E1 | Important | repo root | No CI, Makefile, lint config or release automation. → GitHub Actions: build + vet + `test -race` on push/PR, snapcraft pack on tags; Makefile targets. | S |
| E2 | Important | `git status` | Entire squad feature (`internal/squad/`, `server/squad.go`, tests) **untracked** while README documents it as shipped; no LICENSE file despite GPL-3.0 declared. → Commit the feature (with your go-ahead), add GPL-3.0 LICENSE. | S |
| E3 | Important | `wsdfake/fake.go` | Fake daemon changes always instantly Done/Ready — change-error, timeout and abort paths untested; `enrich/git.go` has no direct tests. → Failure/in-progress injection in the fake, lifecycle error-path tests, `git_test.go`. | M |
| E4 | Minor | `snap/snapcraft.yaml` | Version hardcoded 0.1.0 (duplicated in main.go), grade devel, host-arch only despite CGO_ENABLED=0. → Version from git/adopt-info, amd64+arm64, stable-grade checklist. | S |
| E5 | Minor | `server.go` /healthz | Static "ok" regardless of workshopd/LXD state; std log only. → Healthz reflects daemon connectivity; structured logging with levels + request log. | S |
| E6 | Minor | `docs/` | Screenshots only; security claims live only in README. → Architecture doc (incl. wsd v0.9 protocol contract), API reference, security model, CONTRIBUTING. | M |
| E7 | Minor | repo root | Dev leftovers (`new_workshop.sh` with personal comments, root `workshop.yaml`), `overlay/` not gitignored. → Confirm intent, clean root, extend .gitignore. | S |

## Optional feature candidates (NOT in scope — separate design if accepted)

- **F1** SSE/WebSocket push instead of polling (lower latency, less load; supersedes parts of U2/U3).
- **F2** Spawn presets: save favorite folder/base/SDK combinations.
- **F3** Settings hot-reload to remove the restart-required friction.
- **F4** Bulk lifecycle actions (start/stop selected workshops; builds on U5).

## Recommended execution order

1. **E1 + E2** — CI gate and commit the untracked squad feature first, so everything after is reviewed and protected. (E2 commit needs your explicit go-ahead.)
2. **WS1** — security hardening, one implementer task per item, tester + critic gates.
3. **WS2 quick wins** — R2–R6, then R1/R7.
4. **WS3 bug fixes** — U1, U2, then U3/U4 (U4 depends on R1), then U5–U7.
5. **WS4 remainder** — E3–E7 interleaved as appropriate.

Each task ships test-first with regression tests named in the acceptance criteria;
every task passes tester evidence + critic review before the next starts.

## Decisions needed from you

1. Accept scope: WS1–WS4 as proposed? (F1–F4 excluded unless you say otherwise.)
2. E2: may I commit the currently untracked squad feature and add the LICENSE file?
3. E7: are `new_workshop.sh` and root `workshop.yaml` intentional keepers or leftovers to remove?
4. Priority override: anything you want moved up/down (e.g. UX before hardening)?
