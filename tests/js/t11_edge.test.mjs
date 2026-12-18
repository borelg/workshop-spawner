// Independent T11 probes (tester). Spec: plan Task T11 + Review Focus 4 —
// long jobs stay observable and cancellable across page navigation.
// Two layers, both against the REAL production source (no behavior mocks):
//   1. static pins  — structural invariants a future edit could regress
//      (badge hidden/aria-live, single shared poller chain, esc() on every
//      API-derived interpolation, encoded cancel id, modal-infra reuse).
//   2. VM harness   — app.js slices evaluated verbatim in a vm context with a
//      fake DOM + fake clock/timers + a programmable api seam. Asserts actual
//      behavior: badge hidden/count-write semantics, poller single-instance +
//      authPaused/backoff, hostile-field escaping in rendered panel HTML,
//      cancel in-flight disable surviving re-render, focus trap/restore.
// Mutation-checked: every pin goes RED on base 2014a24 (feature absent) and on
// targeted removals (hidden toggle, esc(detail), encodeURIComponent, guard).
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const lib = require("../../internal/server/static/lib.js");
const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");
const CSS = fs.readFileSync(new URL("../../internal/server/static/app.css", import.meta.url), "utf8");
const LAYOUT = fs.readFileSync(new URL("../../internal/server/templates/layout.html", import.meta.url), "utf8");

const FROZEN_NOW = Date.parse("2026-12-17T12:00:00Z");
const SEED = 12345; // fixed pollJitterSeed so backoff delays are deterministic

function slice(from, to) {
  const a = APP.indexOf(from);
  const b = APP.indexOf(to, a + from.length);
  assert.ok(a >= 0 && b > a, `markers not found: ${from} .. ${to}`);
  return APP.slice(a, b);
}

// ---------------------------------------------------------------------------
// VM harness
// ---------------------------------------------------------------------------

const runningJob = (over = {}) => ({
  id: "20261217-1", kind: "spawn", status: "running",
  createdAt: "2026-12-17T11:59:30Z",
  steps: [
    { name: "Prepare", status: "done", detail: "/home/u/proj" },
    { name: "Register", status: "running", detail: "contacting workshopd" },
    { name: "Install SDKs", status: "pending" },
  ],
  ...over,
});
const errorJob = (over = {}) => ({
  id: "20261217-2", kind: "apply-config", status: "error", error: "boom",
  createdAt: "2026-12-17T11:58:00Z",
  steps: [{ name: "Apply", status: "error", detail: "failed" }],
  ...over,
});
const cancelledJob = () => errorJob({ id: "20261217-3", error: "cancelled" });
const doneJob = () => ({
  id: "20261217-4", kind: "upgrade-opencode", status: "done",
  createdAt: "2026-12-17T11:57:00Z",
  steps: [{ name: "Upgrade", status: "done", detail: "1.20.0" }],
});

function makeHarness(opts = {}) {
  const writes = [];     // every textContent/innerHTML write {el, kind, value}
  const classOps = [];   // every classList mutation {el, op, c, on}
  const apiCalls = [];   // every api() call {path, opts}
  const toastCalls = []; // every toast() call {msg, kind}
  const timers = [];     // pending fake setTimeout entries {id, fn, ms}
  const keyListeners = []; // document-level {type, fn, capture}
  let nextTimerId = 1;

  class FakeEl {
    constructor(id, tag = "DIV") {
      this.id = id; this.tagName = tag; this.dataset = {};
      this.disabled = false; this.isConnected = true; this.offsetParent = {};
      this._classes = new Set(); this._text = ""; this._html = "";
      this.focusCalls = []; this.listeners = {}; this._buttons = [];
      const self = this;
      this.classList = {
        toggle(c, on) {
          const want = on === undefined ? !self._classes.has(c) : !!on;
          if (want) self._classes.add(c); else self._classes.delete(c);
          classOps.push({ el: self, op: "toggle", c, on: want });
          return want;
        },
        add(c) { self._classes.add(c); classOps.push({ el: self, op: "add", c }); },
        remove(c) { self._classes.delete(c); classOps.push({ el: self, op: "remove", c }); },
        contains(c) { return self._classes.has(c); },
      };
    }
    set textContent(v) { writes.push({ el: this, kind: "text", value: String(v) }); this._text = String(v); }
    get textContent() { return this._text; }
    set innerHTML(v) { writes.push({ el: this, kind: "html", value: v }); this._html = v; }
    get innerHTML() { return this._html; }
    contains() { return false; }
    querySelector() { return null; }
    querySelectorAll() { return this._buttons; }
    focus(o) { this.focusCalls.push(o || {}); doc.activeElement = this; }
    addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
    removeEventListener() {}
  }

  const badge = new FakeEl("jobs-badge", "BUTTON");
  badge._classes.add("hidden"); // server-rendered default state
  const count = new FakeEl("jobs-count", "SPAN");
  count._text = "0"; // layout default, not a recorded write
  const list = new FakeEl("jobs-list");
  const backdrop = new FakeEl("jobs-backdrop");
  backdrop._classes.add("hidden");
  const closeBtn = new FakeEl("jobs-close", "BUTTON");
  const els = {
    "#jobs-badge": opts.noBadge ? null : badge,
    "#jobs-count": count, "#jobs-list": list,
    "#jobs-backdrop": backdrop, "#jobs-close": closeBtn,
  };
  const doc = {
    activeElement: null,
    body: new FakeEl("body", "BODY"),
    querySelector: (sel) => (sel in els ? els[sel] : null),
    addEventListener(type, fn, capture) { keyListeners.push({ type, fn, capture }); },
    removeEventListener(type, fn, capture) {
      const i = keyListeners.findIndex((k) => k.type === type && k.fn === fn && k.capture === capture);
      if (i >= 0) keyListeners.splice(i, 1);
    },
  };

  const state = { respond: null };
  const defaultRespond = (path) => {
    if (path === "/api/snapshot") return { refreshInterval: 5 };
    if (path === "/api/jobs") return { jobs: [runningJob(), errorJob(), cancelledJob(), doneJob()] };
    return { ok: true };
  };

  const sandbox = {
    document: doc,
    console,
    Intl,
    backoffDelay: lib.backoffDelay, // REAL lib helper, not a stub
    api: async (path, o = {}) => {
      apiCalls.push({ path, opts: o });
      return (state.respond || defaultRespond)(path, o);
    },
    toast: (msg, kind) => { toastCalls.push({ msg, kind }); },
    setTimeout: (fn, ms) => { const id = nextTimerId++; timers.push({ id, fn, ms }); return id; },
    clearTimeout: (id) => { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
    // setInterval deliberately NOT provided: a per-page interval poller would throw.
  };
  const ctx = vm.createContext(sandbox);
  vm.runInContext(`Date.now = () => ${FROZEN_NOW};`, ctx);
  vm.runInContext(`
    let authPaused = false;
    let modalOpen = false;
    const pollJitterSeed = ${SEED};
    const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
  `, ctx);
  // Real production source, verbatim slices:
  vm.runInContext(slice("const $ =", "const esc ="), ctx, { filename: "app.js[$]" });
  vm.runInContext(slice("const esc =", "function focusKey(el) {"), ctx, { filename: "app.js[esc]" });
  vm.runInContext(slice("function setHTML(el, html) {", "function csrf() {"), ctx, { filename: "app.js[setHTML]" });
  vm.runInContext(slice("function relTime(iso) {", "function fmtBytes(n) {"), ctx, { filename: "app.js[time]" });
  vm.runInContext(slice("const jobLabels = {", "const panelPollers"), ctx, { filename: "app.js[jobLabels]" });
  vm.runInContext(slice("function setBackgroundInert(on) {", "function openModal(opts) {"), ctx, { filename: "app.js[inert]" });
  vm.runInContext(slice("let jobsData = null;", "const pages = {};"), ctx, { filename: "app.js[jobs]" });
  if (opts.wiring) {
    vm.runInContext(slice('$("#jobs-badge").onclick = openJobsPanel;', "startJobsPoller();"), ctx, { filename: "app.js[wiring]" });
  }
  const api = vm.runInContext(`({
    esc, setHTML, relTime, absTime, jobCardHTML, renderJobsBadge, renderJobsPanel,
    refreshJobs, openJobsPanel, closeJobsPanel, jobsPanelKey, pollJobs, startJobsPoller, setJobsInterval,
    cancellingJobs,
    get jobsData() { return jobsData; }, set jobsData(v) { jobsData = v; },
    get jobsPanelOpen() { return jobsPanelOpen; },
    get jobsIntervalSecs() { return jobsIntervalSecs; },
    get jobsPoll() { return jobsPoll; },
    get authPaused() { return authPaused; }, set authPaused(v) { authPaused = v; },
    get modalOpen() { return modalOpen; }, set modalOpen(v) { modalOpen = v; },
  })`, ctx);

  const flush = async () => { await new Promise((r) => setImmediate(r)); await new Promise((r) => setImmediate(r)); };
  const pump = async () => {
    assert.equal(timers.length, 1, `expected exactly one pending poll timer, got ${timers.length}`);
    const t = timers.shift();
    await t.fn();
    await flush();
    return t;
  };
  const countWrites = () => writes.filter((w) => w.el === count && w.kind === "text");
  const listWrites = () => writes.filter((w) => w.el === list && w.kind === "html");
  const jobsCalls = () => apiCalls.filter((c) => c.path === "/api/jobs");

  return {
    api, sandbox, state, badge, count, list, backdrop, closeBtn, doc, els,
    writes, classOps, apiCalls, toastCalls, timers, keyListeners,
    flush, pump, countWrites, listWrites, jobsCalls, FakeEl,
  };
}

// ---------------------------------------------------------------------------
// Badge: hidden logic + write-only-on-change (aria-live spam guard)
// ---------------------------------------------------------------------------

test("badge VM: hidden when 0 running (null/empty/non-running), visible otherwise; formula is status==='running' exactly", () => {
  const h = makeHarness();
  h.api.jobsData = null;
  h.api.renderJobsBadge();
  assert.ok(h.badge.classList.contains("hidden"), "null data must hide the badge");
  assert.equal(h.count.textContent, "0");

  h.api.jobsData = [errorJob(), doneJob(), cancelledJob(), { status: "Running" }, { status: "RUNNING" }];
  h.api.renderJobsBadge();
  assert.ok(h.badge.classList.contains("hidden"), "only lowercase status==='running' counts");
  assert.equal(h.count.textContent, "0");

  h.api.jobsData = [runningJob(), runningJob({ id: "x" }), errorJob(), doneJob()];
  h.api.renderJobsBadge();
  assert.ok(!h.badge.classList.contains("hidden"), "2 running must show the badge");
  assert.equal(h.count.textContent, "2");

  h.api.jobsData = [];
  h.api.renderJobsBadge();
  assert.ok(h.badge.classList.contains("hidden"), "back to 0 must hide again");
  assert.equal(h.count.textContent, "0");
});

test("badge VM: count textContent written only on change (no aria-live spam on steady polls)", () => {
  const h = makeHarness();
  h.api.jobsData = [runningJob(), runningJob({ id: "x" })];
  h.api.renderJobsBadge();
  assert.equal(h.countWrites().length, 1, "first render writes the count once");
  for (let i = 0; i < 5; i++) h.api.renderJobsBadge(); // steady-state poll ticks
  assert.equal(h.countWrites().length, 1, "unchanged count must not be rewritten");
  h.api.jobsData = [runningJob()];
  h.api.renderJobsBadge();
  assert.equal(h.countWrites().length, 2);
  assert.equal(h.countWrites()[1].value, "1");
  // 0-running steady state must not rewrite the layout default "0" either
  const h2 = makeHarness();
  h2.api.jobsData = [];
  for (let i = 0; i < 3; i++) h2.api.renderJobsBadge();
  assert.equal(h2.countWrites().length, 0, "default '0' needs no write");
});

test("badge VM: missing badge element is a safe no-op", () => {
  const h = makeHarness({ noBadge: true });
  h.api.jobsData = [runningJob()];
  h.api.renderJobsBadge(); // must not throw
  assert.equal(h.countWrites().length, 0);
});

// ---------------------------------------------------------------------------
// Shared poller: single instance, interval floor, authPaused + backoff
// ---------------------------------------------------------------------------

test("poller VM: startJobsPoller twice -> one snapshot fetch, ONE timer chain (no duplicate pollers)", async () => {
  const h = makeHarness();
  h.state.respond = (path) => {
    if (path === "/api/snapshot") return { refreshInterval: 7 };
    if (path === "/api/jobs") return { jobs: [runningJob()] };
    return { ok: true };
  };
  h.api.startJobsPoller();
  h.api.startJobsPoller(); // second call must be swallowed by the guard
  await h.flush();
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/snapshot").length, 1, "snapshot fetched once");
  assert.equal(h.jobsCalls().length, 1, "only one /api/jobs poll in flight");
  assert.equal(h.timers.length, 1, "exactly one pending timer (single chain)");
  assert.equal(h.timers[0].ms, 7000, "interval comes from snapshot.refreshInterval");
  await h.pump();
  assert.equal(h.jobsCalls().length, 2);
  assert.equal(h.timers.length, 1, "chain reschedules itself exactly once");
  await h.pump();
  assert.equal(h.jobsCalls().length, 3);
  assert.equal(h.timers.length, 1);
});

test("poller VM: refreshInterval floor 2s; 0/undefined/NaN fall back to 5s; numeric strings accepted", async () => {
  const h = makeHarness();
  const nextDelay = async () => { await h.pump(); return h.timers[0].ms; };
  h.api.pollJobs(); await h.flush();
  assert.equal(h.timers[0].ms, 5000, "default interval 5s");
  h.api.setJobsInterval(1);
  assert.equal(await nextDelay(), 2000, "1s must clamp to the 2s floor");
  h.api.setJobsInterval(0);
  assert.equal(await nextDelay(), 5000, "0 falls back to 5");
  h.api.setJobsInterval(undefined);
  assert.equal(await nextDelay(), 5000);
  h.api.setJobsInterval(NaN);
  assert.equal(await nextDelay(), 5000);
  h.api.setJobsInterval("4");
  assert.equal(await nextDelay(), 4000, "numeric string honored");
  // snapshot-driven floor: a hostile 1s snapshot interval still polls at 2s
  const h2 = makeHarness();
  h2.state.respond = (path) => path === "/api/snapshot" ? { refreshInterval: 1 } : { jobs: [] };
  h2.api.startJobsPoller();
  await h2.flush();
  assert.equal(h2.timers[0].ms, 2000, "snapshot interval must pass the 2s floor");
});

test("poller VM: authPaused retries at 1s without fetching; 401 pauses; transient errors back off and reset on success", async () => {
  const h = makeHarness();
  h.api.authPaused = true;
  h.api.pollJobs(); await h.flush();
  assert.equal(h.jobsCalls().length, 0, "paused poller must not hit /api/jobs");
  assert.equal(h.timers.length, 1);
  assert.equal(h.timers[0].ms, 1000, "paused retry is 1s");

  h.api.authPaused = false;
  h.state.respond = () => { const e = new Error("authentication required"); e.status = 401; throw e; };
  await h.pump();
  assert.equal(h.timers[0].ms, 1000, "401 retries at 1s, not backoff");
  assert.equal(h.api.jobsPoll.attempt, 0, "401 must not burn backoff attempts");

  h.state.respond = () => { const e = new Error("boom"); e.status = 500; throw e; };
  await h.pump();
  assert.equal(h.api.jobsPoll.attempt, 1);
  assert.equal(h.timers[0].ms, lib.backoffDelay(1, SEED), "attempt 1 uses real backoffDelay");
  await h.pump();
  assert.equal(h.api.jobsPoll.attempt, 2);
  assert.equal(h.timers[0].ms, lib.backoffDelay(2, SEED), "attempt 2 grows the backoff");

  h.state.respond = () => ({ jobs: [runningJob()] });
  await h.pump();
  assert.equal(h.api.jobsPoll.attempt, 0, "success resets the attempt counter");
  assert.equal(h.timers[0].ms, h.api.jobsIntervalSecs * 1000, "success returns to the normal interval");
  assert.equal(h.badge.classList.contains("hidden"), false, "recovered poll refreshes the badge");
});

test("poller static: one top-level start, guard, setTimeout-only chain targeting pollJobs, no setInterval", () => {
  assert.equal(APP.split("startJobsPoller();").length - 1, 1, "exactly one start call site");
  const tail = APP.slice(APP.indexOf("const page = document.body.dataset.page;"));
  const startIdx = tail.indexOf("startJobsPoller();");
  const pageIdx = tail.indexOf("if (pages[page]) pages[page]();");
  assert.ok(startIdx >= 0 && pageIdx > startIdx, "poller starts outside pages.* so EVERY page gets it");
  const jobs = slice("let jobsData = null;", "const pages = {};");
  assert.ok(!jobs.includes("setInterval("), "jobs poller must be a setTimeout chain, not an interval");
  const targets = [...jobs.matchAll(/setTimeout\((\w+),/g)].map((m) => m[1]);
  assert.ok(targets.length >= 4 && targets.every((t) => t === "pollJobs"),
    `every jobs timer must reschedule pollJobs, got ${targets}`);
  assert.match(slice("function startJobsPoller()", "const pages = {};"), /if \(jobsPollStarted\) return;/);
  // no per-render listeners: card/panel render must stay pure markup
  const render = slice("function renderJobsPanel()", "async function refreshJobs()");
  const card = slice("function jobCardHTML(job)", "function renderJobsPanel()");
  for (const [name, src] of [["renderJobsPanel", render], ["jobCardHTML", card]]) {
    assert.ok(!src.includes("addEventListener"), `${name} must not attach listeners`);
    assert.ok(!src.includes(".onclick"), `${name} must not assign onclick`);
  }
  // the keydown trap is registered on open and removed on close (once, not per render)
  assert.match(slice("function openJobsPanel()", "function closeJobsPanel()"), /document\.addEventListener\("keydown", jobsPanelKey, true\);/);
  assert.match(slice("function closeJobsPanel()", "function jobsPanelKey("), /document\.removeEventListener\("keydown", jobsPanelKey, true\);/);
  // pages feed the live interval so navigation keeps the shared poller in sync
  assert.match(slice("pages.inventory = () => {", "pages.detail = () => {"), /setJobsInterval\(secs\);/);
  assert.match(slice("pages.detail = () => {", "pages.spawn = () => {"), /setJobsInterval\(secs\);/);
});

// ---------------------------------------------------------------------------
// Panel render: escaping, step statuses, cancel button state (probe 3)
// ---------------------------------------------------------------------------

test("panel VM: fixture jobs render step statuses; Cancel only on running; hostile kind/status/detail/error/id all escaped", () => {
  const h = makeHarness();
  const hostile = runningJob({
    id: `j"1'<x>&/é`,
    kind: `<img src=x onerror=alert(1)>`,
    steps: [
      { name: `"><script>alert(2)</script>`, status: `run"ning`, detail: `<img src=x onerror=alert(3)>` },
      { name: "Register", status: "running", detail: null },
    ],
  });
  const hostileErr = errorJob({
    kind: `<script>alert(4)</script>`,
    status: `err"or`,
    error: `</div><script>alert(5)</script>`,
  });
  h.api.jobsData = [hostile, hostileErr, cancelledJob(), doneJob()];
  h.api.openJobsPanel();
  const html = h.list.innerHTML;
  // no raw injection anywhere
  assert.ok(!html.includes("<img"), "raw <img> must not appear");
  assert.ok(!html.includes("<script>"), "raw <script> must not appear");
  assert.ok(!html.includes(`"run"ning"`), "raw hostile step status must not appear");
  // escaped forms present
  assert.ok(html.includes("&lt;img src=x onerror=alert(3)&gt;"), "hostile step.detail escaped");
  assert.ok(html.includes("&lt;script&gt;alert(4)&lt;/script&gt;"), "hostile kind escaped");
  assert.ok(html.includes("&lt;/div&gt;&lt;script&gt;alert(5)&lt;/script&gt;"), "hostile error escaped");
  assert.ok(html.includes("&quot;1&#39;&lt;x&gt;&amp;/é"), "hostile id escaped incl. single quote");
  assert.ok(html.includes(`data-cancel-job="j&quot;1&#39;&lt;x&gt;&amp;/é"`), "cancel attr carries the escaped id");
  // step statuses rendered as classes (escaped)
  assert.ok(html.includes(`class="step run&quot;ning"`), "step status class escaped");
  assert.ok(html.includes(`class="step running"`), "running step rendered");
  assert.ok(html.includes(`class="step done"`) || html.includes(`class="step pending"`), "other step statuses rendered");
  // cancel buttons: exactly one, on the running job only
  assert.equal(html.split("data-cancel-job=").length - 1, 1, "Cancel only for running jobs");
  assert.ok(html.includes("cancelled"), "cancelled job shows its error text");
  assert.ok(html.includes(`class="badge err"`), "error status badge class");
  // direct card render agrees with panel render
  assert.equal(h.api.jobCardHTML(hostile), html.slice(0, html.indexOf(`<div class="job-card">`, 1)));
});

test("panel VM: esc() covers null/undefined and all five special chars", () => {
  const h = makeHarness();
  assert.equal(h.api.esc(null), "");
  assert.equal(h.api.esc(undefined), "");
  assert.equal(h.api.esc(`<>&"'`), "&lt;&gt;&amp;&quot;&#39;");
});

test("panel VM: setHTML equality guard — unchanged re-render writes innerHTML once", () => {
  const h = makeHarness();
  h.api.jobsData = [runningJob(), errorJob()];
  h.api.openJobsPanel();
  assert.equal(h.listWrites().length, 1);
  h.api.renderJobsPanel();
  h.api.renderJobsPanel();
  assert.equal(h.listWrites().length, 1, "steady re-render must not rewrite the list");
  h.api.jobsData = [runningJob({ steps: [{ name: "Register", status: "done", detail: "ok" }] }), errorJob()];
  h.api.renderJobsPanel();
  assert.equal(h.listWrites().length, 2, "changed data must re-render");
});

test("panel VM: empty and loading states render without cancel buttons", () => {
  const h = makeHarness();
  h.api.jobsData = null;
  h.api.openJobsPanel();
  assert.match(h.list.innerHTML, /Loading jobs/);
  h.api.jobsData = [];
  h.api.renderJobsPanel();
  assert.match(h.list.innerHTML, /No active or recent jobs/);
  assert.ok(!h.list.innerHTML.includes("data-cancel-job"));
});

test("cancel VM: cancellingJobs membership disables the button across re-renders mid-flight", () => {
  const h = makeHarness();
  const job = runningJob();
  h.api.jobsData = [job, errorJob()];
  h.api.openJobsPanel();
  assert.ok(!h.list.innerHTML.includes(" disabled"), "idle cancel button enabled");
  h.api.cancellingJobs.add(job.id);
  h.api.renderJobsPanel(); // poll tick re-render while cancel in flight
  const m = /data-cancel-job="20261217-1" disabled/.exec(h.list.innerHTML);
  assert.ok(m, "re-rendered cancel button must stay disabled while in cancellingJobs");
  assert.ok(!/data-cancel-job="20261217-2"[^>]*disabled/.test(h.list.innerHTML), "error job has no cancel button at all");
  h.api.cancellingJobs.delete(job.id);
  h.api.renderJobsPanel();
  assert.ok(!h.list.innerHTML.includes(" disabled"), "after settle the button is enabled again");
});

// ---------------------------------------------------------------------------
// Cancel flow: encoded POST, in-flight guard, cleanup on success AND failure
// ---------------------------------------------------------------------------

test("cancel VM: delegated handler POSTs encodeURIComponent(id), disables in flight, ignores second click, cleans up", async () => {
  const h = makeHarness({ wiring: true });
  const id = `20261217-1/a"b<c> é&f=1`;
  h.api.jobsData = [runningJob({ id }), errorJob()];
  h.api.openJobsPanel();
  const handler = h.list.listeners.click[0];
  assert.ok(handler, "cancel handler delegated on #jobs-list");
  assert.equal(h.list.listeners.click.length, 1, "delegated exactly once");

  let resolvePost;
  const postDone = new Promise((r) => { resolvePost = r; });
  const posts = [];
  h.state.respond = (path, o) => {
    if (o.method === "POST") { posts.push({ path, o }); return postDone; }
    if (path === "/api/jobs") return { jobs: [runningJob({ id }), errorJob()] };
    return { ok: true };
  };
  const btn = { dataset: { cancelJob: id }, disabled: false };
  const evt = { target: { closest: (sel) => (sel === "[data-cancel-job]" ? btn : null) } };
  const flow = handler(evt); // not awaited: cancel is in flight
  await h.flush();
  assert.equal(posts.length, 1);
  assert.equal(posts[0].path, "/api/jobs/" + encodeURIComponent(id) + "/cancel", "id must be URI-encoded");
  assert.equal(posts[0].o.method, "POST");
  assert.equal(posts[0].o.body, "{}");
  assert.ok(!posts[0].path.includes(" "), "raw space must not leak into the path");
  assert.ok(!posts[0].path.includes('"'), "raw quote must not leak into the path");
  assert.equal(btn.disabled, true, "clicked button disabled immediately");
  assert.ok(h.api.cancellingJobs.has(id));
  // a poll-driven re-render mid-flight keeps the button disabled
  h.api.renderJobsPanel();
  assert.ok(h.list.innerHTML.includes(" disabled"), "in-flight disable survives re-render");
  // second click mid-flight is ignored (no duplicate POST)
  await handler({ target: { closest: () => ({ dataset: { cancelJob: id }, disabled: false }) } });
  await h.flush();
  assert.equal(posts.length, 1, "second click while in flight must not POST again");

  resolvePost({ ok: true });
  await flow; await h.flush();
  assert.ok(h.jobsCalls().length >= 1, "refresh after cancel");
  assert.ok(!h.api.cancellingJobs.has(id), "in-flight set cleaned up");
  assert.ok(!h.list.innerHTML.includes(" disabled"), "final re-render re-enables (job still running in fixture)");
});

test("cancel VM: failed cancel toasts the error and still cleans up the in-flight guard", async () => {
  const h = makeHarness({ wiring: true });
  const id = "20261217-9";
  h.api.jobsData = [runningJob({ id })];
  h.api.openJobsPanel();
  h.state.respond = (path, o) => {
    if (o.method === "POST") { const e = new Error("daemon unreachable"); e.status = 502; throw e; }
    return { jobs: [runningJob({ id })] };
  };
  const btn = { dataset: { cancelJob: id }, disabled: false };
  await h.list.listeners.click[0]({ target: { closest: () => btn } });
  await h.flush();
  assert.deepEqual(h.toastCalls, [{ msg: "daemon unreachable", kind: "error" }]);
  assert.ok(!h.api.cancellingJobs.has(id), "guard released on failure");
  assert.ok(!h.list.innerHTML.includes(" disabled"), "button usable again after failure");
  // a retry after failure must POST again
  let posts = 0;
  h.state.respond = (path, o) => { if (o.method === "POST") { posts++; return { ok: true }; } return { jobs: [] }; };
  await h.list.listeners.click[0]({ target: { closest: () => btn } });
  await h.flush();
  assert.equal(posts, 1, "retry after failure is allowed");
});

test("cancel static: encoded id + POST + delegated once + finally cleanup", () => {
  const tail = APP.slice(APP.indexOf("const page = document.body.dataset.page;"));
  assert.equal(tail.split('$("#jobs-list").addEventListener("click"').length - 1, 1, "one delegated cancel listener");
  const handler = tail.slice(tail.indexOf('$("#jobs-list").addEventListener("click"'));
  assert.ok(handler.includes('"/api/jobs/" + encodeURIComponent(id) + "/cancel"'), "cancel path must encode the id");
  assert.ok(handler.includes('method: "POST"'), "cancel must POST");
  assert.match(handler, /finally \{[\s\S]*?cancellingJobs\.delete\(id\);[\s\S]*?renderJobsPanel\(\);/, "cleanup + re-render in finally");
  const card = slice("function jobCardHTML(job)", "function renderJobsPanel()");
  assert.ok(card.includes('cancellingJobs.has(job.id) ? " disabled" : ""'), "card honors the in-flight set");
});

// ---------------------------------------------------------------------------
// Modal infra: focus trap, Escape, backdrop, focus restore, mutual exclusion
// ---------------------------------------------------------------------------

test("panel VM: open focuses close, Escape closes and restores focus, backdrop click closes only on backdrop itself", () => {
  const h = makeHarness({ wiring: true });
  const prev = new h.FakeEl("prev-focus", "BUTTON");
  h.doc.activeElement = prev;
  h.api.jobsData = [runningJob()];
  h.api.openJobsPanel();
  assert.ok(h.api.jobsPanelOpen);
  assert.ok(!h.backdrop.classList.contains("hidden"), "backdrop shown");
  assert.ok(h.doc.body.classList.contains("modal-open"), "body scroll locked");
  assert.equal(h.closeBtn.focusCalls.length, 1, "focus moves into the dialog");
  assert.equal(h.keyListeners.filter((k) => k.type === "keydown" && k.capture === true).length, 1, "capture-phase keydown registered");

  // backdrop click on the dialog content must NOT close
  const backdropClick = h.backdrop.listeners.click[0];
  backdropClick({ target: h.list, currentTarget: h.backdrop });
  assert.ok(h.api.jobsPanelOpen, "click inside dialog must not close");
  // Escape closes + restores focus
  let prevented = false;
  h.api.jobsPanelKey({ key: "Escape", preventDefault() { prevented = true; } });
  assert.ok(prevented, "Escape default prevented");
  assert.ok(!h.api.jobsPanelOpen);
  assert.ok(h.backdrop.classList.contains("hidden"));
  assert.ok(!h.doc.body.classList.contains("modal-open"));
  assert.equal(h.keyListeners.filter((k) => k.type === "keydown").length, 0, "keydown listener removed on close");
  assert.equal(prev.focusCalls.length, 1, "focus restored to opener");
  assert.equal(prev.focusCalls[0].preventScroll, true, "restore uses preventScroll");

  // reopen, then backdrop-itself click closes
  h.doc.activeElement = prev;
  h.api.openJobsPanel();
  backdropClick({ target: h.backdrop, currentTarget: h.backdrop });
  assert.ok(!h.api.jobsPanelOpen, "backdrop click closes");
  // disconnected opener must not be focused (guard)
  prev.focusCalls.length = 0;
  prev.isConnected = false;
  h.doc.activeElement = prev;
  h.api.openJobsPanel();
  h.api.closeJobsPanel();
  assert.equal(prev.focusCalls.length, 0, "disconnected prevFocus skipped");
});

test("panel VM: Tab focus trap wraps last->first and Shift+Tab first->last, skipping disabled buttons", () => {
  const h = makeHarness();
  h.api.jobsData = [runningJob(), runningJob({ id: "r2" })];
  h.api.openJobsPanel();
  const cancelA = new h.FakeEl("cancel-a", "BUTTON");
  const cancelB = new h.FakeEl("cancel-b", "BUTTON");
  cancelB.disabled = true; // disabled buttons are outside the trap
  h.backdrop._buttons = [h.closeBtn, cancelA, cancelB];
  const mk = (shiftKey) => { let pd = false; return { key: "Tab", shiftKey, preventDefault() { pd = true; }, get pd() { return pd; } }; };

  h.doc.activeElement = cancelA; // last enabled
  const e1 = mk(false);
  h.api.jobsPanelKey(e1);
  assert.ok(e1.pd, "Tab on last must be trapped");
  assert.equal(h.doc.activeElement, h.closeBtn, "Tab wraps to first enabled");

  const e2 = mk(true);
  h.api.jobsPanelKey(e2);
  assert.ok(e2.pd, "Shift+Tab on first must be trapped");
  assert.equal(h.doc.activeElement, cancelA, "Shift+Tab wraps to last enabled (disabled skipped)");

  h.doc.activeElement = h.closeBtn; // first, forward Tab -> browser default, no trap
  const e3 = mk(false);
  h.api.jobsPanelKey(e3);
  assert.ok(!e3.pd, "forward Tab on first is not trapped");
  // non-Tab keys pass through
  const e4 = { key: "a", preventDefault() { assert.fail("must not preventDefault on 'a'"); } };
  h.api.jobsPanelKey(e4);
});

test("modal infra: panel reuses modal-backdrop/dialog pattern; openModal closes jobs panel; openJobsPanel defers to modal", () => {
  assert.match(LAYOUT, /<div id="jobs-backdrop" class="modal-backdrop hidden">/, "panel must reuse the shared modal-backdrop infra");
  const panel = LAYOUT.slice(LAYOUT.indexOf('id="jobs-backdrop"'), LAYOUT.indexOf('id="toasts"'));
  assert.match(panel, /role="dialog" aria-modal="true" aria-labelledby="jobs-title"/);
  assert.ok(CSS.includes(".modal-backdrop {"), "shared backdrop style exists");
  assert.ok(CSS.includes(".hidden { display: none !important; }"), "hidden class actually hides");
  assert.ok(CSS.includes(".jobs-modal"), "jobs modal styled on top of .modal");
  const openModalSrc = slice("function openModal(opts) {", "let tokenAsk = null;");
  assert.ok(openModalSrc.includes("if (jobsPanelOpen) closeJobsPanel();"), "opening a modal must close the jobs panel first");
  const h = makeHarness();
  h.api.modalOpen = true;
  h.api.openJobsPanel();
  assert.ok(!h.api.jobsPanelOpen, "jobs panel must not open over a modal");
  assert.ok(h.backdrop.classList.contains("hidden"));
});

// ---------------------------------------------------------------------------
// Static layout pins: badge hidden default + aria-live on count only
// ---------------------------------------------------------------------------

test("layout static: badge hidden by default; aria-live polite on the count span ONLY", () => {
  assert.match(LAYOUT, /<button id="jobs-badge" class="jobs-badge hidden"/, "badge must start hidden (0 running)");
  const start = LAYOUT.indexOf('<button id="jobs-badge"');
  const block = LAYOUT.slice(start, LAYOUT.indexOf("</button>", start));
  assert.equal(block.split("aria-live").length - 1, 1, "exactly one live region inside the badge");
  assert.match(block, /<span id="jobs-count" aria-live="polite">/, "live region is the count span");
  assert.match(block, /<span class="jobs-badge-dot" aria-hidden="true">/, "decorative dot hidden from AT");
  assert.ok(!/<button[^>]*aria-live/.test(block), "the button itself is not a live region");
});

test("esc static: every API-derived interpolation in jobCardHTML passes esc(); renderJobsPanel has none", () => {
  const card = slice("function jobCardHTML(job)", "function renderJobsPanel()");
  const safe = (expr) =>
    /^esc\(/.test(expr) || expr === "cls" || expr === "cancel" ||
    /^cancellingJobs\.has\(job\.id\) \? " disabled" : ""$/.test(expr);
  const interpolations = [...card.matchAll(/\$\{([^}]*)\}/g)].map((m) => m[1].trim());
  assert.ok(interpolations.length >= 9, "card should interpolate kind/status/id/steps/error/time");
  for (const expr of interpolations) {
    assert.ok(safe(expr), `raw interpolation in job card: \${${expr}}`);
  }
  for (const needle of [
    "esc(jobLabels[job.kind] || job.kind)", "esc(job.status)", "esc(job.id)",
    "esc(step.status)", "esc(step.name)", 'esc(step.detail || "")', "esc(job.error)",
  ]) {
    assert.ok(card.includes(needle), `missing ${needle}`);
  }
  const render = slice("function renderJobsPanel()", "async function refreshJobs()");
  assert.ok(!render.includes("${"), "panel wrapper interpolates no job data");
  assert.ok(!render.includes(".innerHTML"), "panel writes go through setHTML only");
});

// ---------------------------------------------------------------------------
// Round 1: Cancel-button focus survives relTime-driven list rewrites
// ---------------------------------------------------------------------------

test("focus VM: focused Cancel button keeps focus across a relTime tick (focusKey covers data-cancel-job)", () => {
  const h = makeHarness();
  // The base harness never exercises focus restore (contains() is false), so
  // load the REAL focusKey slice plus a minimal CSS.escape shim here.
  vm.runInContext('var CSS = { escape: (s) => String(s).replace(/["\\\\]/g, "\\\\$&") };', h.sandbox);
  vm.runInContext(slice("function focusKey(el) {", "function setHTML(el, html) {"), h.sandbox, { filename: "app.js[focusKey]" });

  const id = runningJob().id;
  h.api.jobsData = [runningJob()];
  h.api.openJobsPanel();
  assert.equal(h.listWrites().length, 1);
  assert.ok(h.list.innerHTML.includes(`data-cancel-job="${id}"`), "fixture renders a Cancel button");

  // The Cancel button as it exists in the rendered DOM: no id, only the
  // data-cancel-job attribute (exactly what jobCardHTML emits).
  const btn = new h.FakeEl("", "BUTTON");
  btn.dataset.cancelJob = id;
  btn.hasAttribute = (a) => a === "data-cancel-job";
  btn.getAttribute = (a) => (a === "data-cancel-job" ? id : null);
  btn.focus();
  assert.equal(h.doc.activeElement, btn);
  h.list.contains = (el) => el === btn;

  // Real-DOM semantics: replacing innerHTML destroys the focused node, so
  // focus drops to body unless setHTML restores it onto the rebuilt button.
  Object.defineProperty(h.list, "innerHTML", {
    configurable: true,
    get() { return this._html; },
    set(v) {
      h.writes.push({ el: this, kind: "html", value: v });
      this._html = v;
      if (h.doc.activeElement === btn) { btn.isConnected = false; h.doc.activeElement = h.doc.body; }
    },
  });
  // Resolve selectors against the NEW markup and return the rebuilt button.
  h.list.querySelector = (sel) => {
    const m = /^\[data-cancel-job="(.*)"\]$/.exec(sel);
    if (!m) return null;
    for (const mm of h.list.innerHTML.matchAll(/data-cancel-job="([^"]*)"/g)) {
      if (mm[1] === m[1]) {
        const nb = new h.FakeEl("", "BUTTON");
        nb.dataset.cancelJob = mm[1];
        return nb;
      }
    }
    return null;
  };

  // A poll tick: identical job data, but time advanced so relTime() output
  // changes ("30 seconds ago" -> "2 minutes ago") and the list is rewritten.
  vm.runInContext(`Date.now = () => ${FROZEN_NOW + 61000};`, h.sandbox);
  h.api.renderJobsPanel();
  assert.equal(h.listWrites().length, 2, "relTime change must actually rewrite the list");
  assert.notEqual(h.doc.activeElement, h.doc.body, "focus must not drop to body");
  assert.notEqual(h.doc.activeElement, btn, "old node is destroyed; focus must move to the rebuilt button");
  assert.equal(h.doc.activeElement.dataset.cancelJob, id, "rebuilt button carries the same data-cancel-job value");
  assert.equal(h.doc.activeElement.focusCalls.at(-1).preventScroll, true, "restore uses preventScroll");
});
