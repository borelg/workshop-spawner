// T11 static pins (implementer). Spec: plan Task T11 + Review Focus 4 —
// long jobs stay observable and cancellable across page navigation.
// Per the lead ruling, DOM behavior is verified by code review + smoke, not
// browser automation; these pins turn the reviewed invariants into failing
// tests if a future edit regresses them (badge missing/always visible,
// per-page pollers, literal interval, unescaped job fields, cancel button
// re-enabled mid-flight, panel listeners attached per render).
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");
const CSS = fs.readFileSync(new URL("../../internal/server/static/app.css", import.meta.url), "utf8");
const LAYOUT = fs.readFileSync(new URL("../../internal/server/templates/layout.html", import.meta.url), "utf8");

const slice = (from, to) => {
  const a = APP.indexOf(from);
  const b = APP.indexOf(to, a + from.length);
  assert.ok(a >= 0 && b > a, `markers not found: ${from} .. ${to}`);
  return APP.slice(a, b);
};

test("layout: header badge button sits next to daemon status, hidden by default", () => {
  const conn = LAYOUT.indexOf('id="conn"');
  const badge = LAYOUT.indexOf('id="jobs-badge"');
  const theme = LAYOUT.indexOf('id="theme-toggle"');
  assert.ok(conn >= 0 && badge > conn && theme > badge, "jobs badge must sit between #conn and #theme-toggle");
  assert.match(LAYOUT, /<button id="jobs-badge" class="jobs-badge hidden" type="button"/);
});

test("layout: aria-live polite is on the count span only, not the whole badge", () => {
  assert.match(LAYOUT, /<span id="jobs-count" aria-live="polite">/);
  const badgeTag = LAYOUT.slice(LAYOUT.indexOf('<button id="jobs-badge"'), LAYOUT.indexOf("</button>", LAYOUT.indexOf('<button id="jobs-badge"')));
  assert.ok(!badgeTag.split("\n")[0].includes("aria-live"), "badge button itself must not be a live region");
});

test("layout: jobs panel reuses the modal infra (backdrop, dialog role, labelled title, close)", () => {
  assert.match(LAYOUT, /<div id="jobs-backdrop" class="modal-backdrop hidden">/);
  const panel = LAYOUT.slice(LAYOUT.indexOf('id="jobs-backdrop"'), LAYOUT.indexOf('id="toasts"'));
  assert.match(panel, /role="dialog" aria-modal="true" aria-labelledby="jobs-title"/);
  assert.ok(panel.includes('id="jobs-title"'), "panel needs a labelled title");
  assert.ok(panel.includes('id="jobs-list"'), "panel needs the job list container");
  assert.match(panel, /<button id="jobs-close"[^>]*aria-label="Close jobs panel"/);
});

test("badge: hidden when running count is 0; count text written only on change", () => {
  const badge = slice("function renderJobsBadge()", "function jobCardHTML(");
  assert.match(badge, /\(jobsData \|\| \[\]\)\.filter\(\(j\) => j\.status === "running"\)\.length/);
  assert.match(badge, /classList\.toggle\("hidden", running === 0\)/);
  assert.match(badge, /if \(count\.textContent !== text\) count\.textContent = text;/);
});

test("shared poller: one guard, polls /api/jobs, interval from snapshot.refreshInterval with 2s floor", () => {
  const start = slice("function startJobsPoller()", "const pages = {};");
  assert.match(start, /if \(jobsPollStarted\) return;/);
  assert.match(start, /api\("\/api\/snapshot"\)\.then\(\(snap\) => setJobsInterval\(snap\.refreshInterval\)\)/);
  const interval = slice("function setJobsInterval(", "function renderJobsBadge()");
  assert.match(interval, /Math\.max\(2, Number\(secs\) \|\| 5\)/);
  const poll = slice("async function pollJobs()", "function startJobsPoller()");
  assert.match(poll, /await refreshJobs\(\)/);
  assert.match(poll, /setTimeout\(pollJobs, jobsIntervalSecs \* 1000\)/);
  const refresh = slice("async function refreshJobs()", "function openJobsPanel()");
  assert.match(refresh, /api\("\/api\/jobs"\)/);
  assert.match(refresh, /jobsData = data\.jobs \|\| \[\];/);
  assert.match(refresh, /renderJobsBadge\(\);/);
});

test("shared poller: pauses with authPaused, backs off on transient error like T9", () => {
  const poll = slice("async function pollJobs()", "function startJobsPoller()");
  assert.match(poll, /if \(authPaused\) \{ jobsPoll\.timer = setTimeout\(pollJobs, 1000\); return; \}/);
  assert.match(poll, /if \(err\.status === 401 \|\| authPaused\) \{ jobsPoll\.timer = setTimeout\(pollJobs, 1000\); return; \}/);
  assert.match(poll, /jobsPoll\.attempt\+\+;/);
  assert.match(poll, /setTimeout\(pollJobs, backoffDelay\(jobsPoll\.attempt, pollJitterSeed\)\)/);
  assert.match(poll, /jobsPoll\.attempt = 0;/);
});

test("shared poller: started once at top level so EVERY page polls; pages feed live interval", () => {
  const tail = APP.slice(APP.indexOf("const page = document.body.dataset.page;"));
  assert.ok(tail.includes("startJobsPoller();"), "poller must start outside pages.* so all pages get it");
  assert.equal(APP.split("startJobsPoller();").length - 1, 1, "exactly one start call");
  const inv = slice("pages.inventory = () => {", "pages.detail = () => {");
  assert.match(inv, /const schedule = \(\) => \{[\s\S]*?setJobsInterval\(secs\);/);
  const detail = slice("pages.detail = () => {", "pages.spawn = () => {");
  assert.match(detail, /const schedule = \(secs\) => \{[\s\S]*?setJobsInterval\(secs\);/);
});

test("job card: every API-derived interpolation passes esc() (no raw innerHTML strings)", () => {
  const card = slice("function jobCardHTML(job)", "function renderJobsPanel()");
  for (const needle of [
    "esc(jobLabels[job.kind] || job.kind)",
    "esc(job.status)",
    "esc(job.id)",
    "esc(step.status)",
    "esc(step.name)",
    'esc(step.detail || "")',
    "esc(job.error)",
    "esc(relTime(job.createdAt))",
    "esc(absTime(job.createdAt))",
  ]) {
    assert.ok(card.includes(needle), `job card must render ${needle}`);
  }
  const safe = (expr) => /^esc\(/.test(expr) || expr === "cls" || expr === "cancel" || /^cancellingJobs\.has\(/.test(expr);
  for (const m of card.matchAll(/\$\{([^}]*)\}/g)) {
    assert.ok(safe(m[1].trim()), `raw interpolation in job card: \${${m[1]}}`);
  }
});

test("job card: Cancel only for running jobs, disabled while a cancel is in flight", () => {
  const card = slice("function jobCardHTML(job)", "function renderJobsPanel()");
  assert.match(card, /job\.status === "running"/);
  assert.match(card, /data-cancel-job="\$\{esc\(job\.id\)\}"/);
  assert.match(card, /cancellingJobs\.has\(job\.id\) \? " disabled" : ""/);
});

test("panel render: shared jobsData via setHTML, no per-render listeners (reattach on any page)", () => {
  const render = slice("function renderJobsPanel()", "async function refreshJobs()");
  assert.ok(render.includes("jobsData"), "panel must render the shared poller data, not a per-page fetch");
  assert.ok(render.includes('setHTML($("#jobs-list"'), "panel list must go through the setHTML equality guard");
  assert.ok(!render.includes("addEventListener"), "render must not attach listeners");
  assert.ok(!render.includes(".onclick"), "render must not assign onclick");
  const open = slice("function openJobsPanel()", "function closeJobsPanel()");
  assert.ok(open.includes("renderJobsPanel()"), "opening the panel shows the same shared data");
});

test("cancel wiring: delegated once, POST cancel with encoded id, refresh after, in-flight guard", () => {
  const tail = APP.slice(APP.indexOf("const page = document.body.dataset.page;"));
  assert.ok(tail.includes('$("#jobs-list").addEventListener("click"'), "cancel handler delegated once at top level");
  const handler = tail.slice(tail.indexOf('$("#jobs-list").addEventListener("click"'));
  assert.match(handler, /e\.target\.closest\("\[data-cancel-job\]"\)/);
  assert.match(handler, /cancellingJobs\.add\(id\)/);
  assert.match(handler, /api\("\/api\/jobs\/" \+ encodeURIComponent\(id\) \+ "\/cancel", \{ method: "POST", body: "\{\}" \}\)/);
  assert.match(handler, /await refreshJobs\(\)/);
  assert.match(handler, /finally \{[\s\S]*?cancellingJobs\.delete\(id\)/);
  const render = slice("function renderJobsPanel()", "async function refreshJobs()");
  assert.ok(!render.includes("data-cancel-job"), "cancel buttons come from jobCardHTML only");
});

test("panel open/close: badge click opens, Escape/backdrop/close button close, focus restored", () => {
  const tail = APP.slice(APP.indexOf("const page = document.body.dataset.page;"));
  assert.ok(tail.includes('$("#jobs-badge").onclick = openJobsPanel;'));
  assert.ok(tail.includes('$("#jobs-close").onclick = closeJobsPanel;'));
  assert.match(tail, /\$\("#jobs-backdrop"\)\.addEventListener\("click", \(e\) => \{ if \(e\.target === e\.currentTarget\) closeJobsPanel\(\); \}\);/);
  const key = slice("function jobsPanelKey(", "async function pollJobs()");
  assert.match(key, /if \(e\.key === "Escape"\) \{ e\.preventDefault\(\); closeJobsPanel\(\); return; \}/);
  const close = slice("function closeJobsPanel()", "function jobsPanelKey(");
  assert.match(close, /jobsPrevFocus\.focus\(\{ preventScroll: true \}\)/);
});

test("css: badge and panel styles exist and use current tokens", () => {
  for (const sel of [".jobs-badge", ".jobs-badge-dot", ".jobs-modal", ".jobs-list", ".job-card", ".job-head"]) {
    assert.ok(CSS.includes(sel), `missing style for ${sel}`);
  }
  const badge = CSS.slice(CSS.indexOf(".jobs-badge {"), CSS.indexOf(".jobs-modal"));
  assert.ok(badge.includes("var(--volt)"), "badge should use existing semantic tokens");
  assert.ok(CSS.includes("@media (prefers-reduced-motion: reduce)"), "reduced-motion block must stay");
});
