// Independent T11 round-1 re-verification probes (tester, NEW file).
// Scope: focus survival for the OTHER focusable elements of the jobs panel
// across relTime-driven list rewrites, and Tab-trap wrap with Cancel focused.
// Source facts pinned here (read from app.js / layout.html, not assumed):
//   - the close button is id-addressed: <button id="jobs-close">; there is NO
//     data-jobs-close attribute anywhere, so its focusKey path is "#jobs-close".
//   - Cancel buttons carry only data-cancel-job (no id), so they rely on the
//     attribute list in focusKey — the exact line d1532d7 changed.
//   - setHTML is shared app-wide; the focusKey edit must not regress restore
//     for id / other data-* / anchor-href elements, nor the null fallback.
// All behavior runs REAL app.js slices verbatim in a vm context (fake DOM only
// models real-DOM semantics: innerHTML replacement destroys focused children).
// Mutation expectation vs base 5f3f560: the two data-cancel-job focus pins go
// RED (focusKey lacks the attribute); the rest are regression pins (GREEN).
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const lib = require("../../internal/server/static/lib.js");
const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");
const LAYOUT = fs.readFileSync(new URL("../../internal/server/templates/layout.html", import.meta.url), "utf8");

const FROZEN_NOW = Date.parse("2026-12-17T12:00:00Z");

function slice(from, to) {
  const a = APP.indexOf(from);
  const b = APP.indexOf(to, a + from.length);
  assert.ok(a >= 0 && b > a, `markers not found: ${from} .. ${to}`);
  return APP.slice(a, b);
}

const runningJob = (over = {}) => ({
  id: "20261217-1", kind: "spawn", status: "running",
  createdAt: "2026-12-17T11:59:30Z", // 30s before FROZEN_NOW -> "30 seconds ago"
  steps: [{ name: "Register", status: "running", detail: "contacting workshopd" }],
  ...over,
});

function makeHarness() {
  const writes = [];   // {el, kind, value}
  const qsCalls = [];  // every querySelector call {el, sel}

  class FakeEl {
    constructor(id, tag = "DIV") {
      this.id = id; this.tagName = tag; this.dataset = {};
      this.disabled = false; this.isConnected = true; this.offsetParent = {};
      this._classes = new Set(); this._text = ""; this._html = "";
      this._attrs = {}; this.focusCalls = []; this.listeners = {}; this._buttons = [];
      const self = this;
      this.classList = {
        add(c) { self._classes.add(c); },
        remove(c) { self._classes.delete(c); },
        toggle(c, on) {
          const want = on === undefined ? !self._classes.has(c) : !!on;
          if (want) self._classes.add(c); else self._classes.delete(c);
          return want;
        },
        contains(c) { return self._classes.has(c); },
      };
    }
    set textContent(v) { writes.push({ el: this, kind: "text", value: String(v) }); this._text = String(v); }
    get textContent() { return this._text; }
    set innerHTML(v) { writes.push({ el: this, kind: "html", value: v }); this._html = v; }
    get innerHTML() { return this._html; }
    hasAttribute(a) { return a in this._attrs; }
    getAttribute(a) { return a in this._attrs ? this._attrs[a] : null; }
    setAttribute(a, v) { this._attrs[a] = String(v); }
    contains() { return false; }
    querySelector(sel) { qsCalls.push({ el: this, sel }); return null; }
    querySelectorAll() { return this._buttons; }
    focus(o) { this.focusCalls.push(o || {}); doc.activeElement = this; }
    addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
    removeEventListener() {}
  }

  const badge = new FakeEl("jobs-badge", "BUTTON");
  badge._classes.add("hidden");
  const count = new FakeEl("jobs-count", "SPAN");
  count._text = "0";
  const list = new FakeEl("jobs-list");
  const backdrop = new FakeEl("jobs-backdrop");
  backdrop._classes.add("hidden");
  const closeBtn = new FakeEl("jobs-close", "BUTTON");
  const els = {
    "#jobs-badge": badge, "#jobs-count": count, "#jobs-list": list,
    "#jobs-backdrop": backdrop, "#jobs-close": closeBtn,
  };
  const doc = {
    activeElement: null,
    body: new FakeEl("body", "BODY"),
    querySelector: (sel) => (sel in els ? els[sel] : null),
    addEventListener() {}, removeEventListener() {},
  };

  const sandbox = {
    document: doc, console, Intl,
    backoffDelay: lib.backoffDelay, // real helper; poller not exercised here
    api: async () => ({ ok: true }),
    toast: () => {},
    setTimeout: () => 1, clearTimeout: () => {},
  };
  const ctx = vm.createContext(sandbox);
  vm.runInContext(`Date.now = () => ${FROZEN_NOW};`, ctx);
  vm.runInContext(`
    let authPaused = false;
    let modalOpen = false;
    const pollJitterSeed = 12345;
    const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
  `, ctx);
  // Minimal CSS.escape shim (quotes/backslashes), same convention as t11_edge.
  vm.runInContext('var CSS = { escape: (s) => String(s).replace(/["\\\\]/g, "\\\\$&") };', ctx);
  // Real production source, verbatim slices:
  vm.runInContext(slice("const $ =", "const esc ="), ctx, { filename: "app.js[$]" });
  vm.runInContext(slice("const esc =", "function focusKey(el) {"), ctx, { filename: "app.js[esc]" });
  vm.runInContext(slice("function focusKey(el) {", "function setHTML(el, html) {"), ctx, { filename: "app.js[focusKey]" });
  vm.runInContext(slice("function setHTML(el, html) {", "function csrf() {"), ctx, { filename: "app.js[setHTML]" });
  vm.runInContext(slice("function relTime(iso) {", "function fmtBytes(n) {"), ctx, { filename: "app.js[time]" });
  vm.runInContext(slice("const jobLabels = {", "const panelPollers"), ctx, { filename: "app.js[jobLabels]" });
  vm.runInContext(slice("function setBackgroundInert(on) {", "function openModal(opts) {"), ctx, { filename: "app.js[inert]" });
  vm.runInContext(slice("let jobsData = null;", "const pages = {};"), ctx, { filename: "app.js[jobs]" });

  const api = vm.runInContext(`({
    esc, focusKey, setHTML, relTime, jobCardHTML, renderJobsPanel,
    openJobsPanel, closeJobsPanel, jobsPanelKey, cancellingJobs,
    get jobsData() { return jobsData; }, set jobsData(v) { jobsData = v; },
    get jobsPanelOpen() { return jobsPanelOpen; },
  })`, ctx);

  const listWrites = () => writes.filter((w) => w.el === list && w.kind === "html");
  const tick = (ms) => vm.runInContext(`Date.now = () => ${FROZEN_NOW + ms};`, ctx);
  return { api, sandbox, writes, qsCalls, list, backdrop, closeBtn, doc, FakeEl, listWrites, tick };
}

// Real-DOM semantics: rewriting innerHTML destroys the focused child node and
// drops focus to body; querySelector resolves against the NEW markup only.
function wireDestructiveRewrite(h, el, focusedBtn) {
  Object.defineProperty(el, "innerHTML", {
    configurable: true,
    get() { return this._html; },
    set(v) {
      h.writes.push({ el: this, kind: "html", value: v });
      this._html = v;
      if (h.doc.activeElement === focusedBtn) { focusedBtn.isConnected = false; h.doc.activeElement = h.doc.body; }
    },
  });
}

const tab = (shiftKey = false) => {
  let pd = false;
  return { key: "Tab", shiftKey, preventDefault() { pd = true; }, get pd() { return pd; } };
};

// ---------------------------------------------------------------------------
// focusKey: every focusable element type in the jobs panel resolves
// ---------------------------------------------------------------------------

test("focusKey VM: close button resolves via id, Cancel via data-cancel-job (the d1532d7 line)", () => {
  // Contract read from source: layout.html addresses the close button by id;
  // no data-jobs-close attribute exists in app.js or layout.html.
  assert.match(LAYOUT, /<button id="jobs-close"[^>]*>/, "close button is id-addressed");
  assert.ok(!APP.includes("data-jobs-close") && !LAYOUT.includes("data-jobs-close"),
    "no data-jobs-close attr exists; id path is the close-button contract");
  assert.match(slice("function openJobsPanel()", "function closeJobsPanel()"), /\$\("#jobs-close"\)\.focus\(\);/);

  const h = makeHarness();
  assert.equal(h.api.focusKey(h.closeBtn), "#jobs-close", "id path covers the close button");
  const cancel = new h.FakeEl("", "BUTTON");
  cancel.setAttribute("data-cancel-job", "20261217-1");
  assert.equal(h.api.focusKey(cancel), '[data-cancel-job="20261217-1"]',
    "Cancel has no id; only the data-cancel-job attribute can key it");
});

test("focusKey VM: shared attribute coverage, id precedence, anchor fallback, null fallback intact", () => {
  const h = makeHarness();
  for (const attr of ["data-action", "data-terminal", "data-copy", "data-add", "data-rm",
    "data-chan", "data-attach", "data-detach", "data-safe"]) {
    const el = new h.FakeEl("", "BUTTON");
    el.setAttribute(attr, "v1");
    assert.equal(h.api.focusKey(el), `[${attr}="v1"]`, `${attr} must still resolve after the list edit`);
  }
  const both = new h.FakeEl("", "BUTTON");
  both.setAttribute("data-action", "a");
  both.setAttribute("data-cancel-job", "j");
  assert.equal(h.api.focusKey(both), '[data-action="a"]', "attribute list order is stable");
  const withId = new h.FakeEl("some-id", "BUTTON");
  withId.setAttribute("data-action", "a");
  assert.equal(h.api.focusKey(withId), "#some-id", "id wins over attributes");
  const a = new h.FakeEl("", "A");
  a.setAttribute("href", "/spawn");
  assert.equal(h.api.focusKey(a), 'a[href="/spawn"]', "anchor href fallback");
  assert.equal(h.api.focusKey(new h.FakeEl("", "BUTTON")), null, "unkeyable element -> null");
});

// ---------------------------------------------------------------------------
// Focus survival across a relTime tick: close button (outside the list)
// ---------------------------------------------------------------------------

test("focus VM: close-button focus is untouched by a list-rewriting tick (no steal, no restore query)", () => {
  const h = makeHarness();
  h.api.jobsData = [runningJob()];
  h.api.openJobsPanel(); // real code focuses #jobs-close
  assert.equal(h.doc.activeElement, h.closeBtn);
  assert.equal(h.closeBtn.focusCalls.length, 1);
  assert.equal(h.listWrites().length, 1);
  // Real DOM: #jobs-close is a SIBLING of #jobs-list (jobs-head vs jobs-list),
  // so list.contains(closeBtn) is false — the harness default is faithful here.
  assert.equal(h.list.contains(h.closeBtn), false);

  h.tick(61000); // "30 seconds ago" -> "2 minutes ago": forces a rewrite
  h.api.renderJobsPanel();
  assert.equal(h.listWrites().length, 2, "tick must actually rewrite the list");
  assert.equal(h.doc.activeElement, h.closeBtn, "focus stays on the close button");
  assert.equal(h.closeBtn.focusCalls.length, 1, "setHTML must not re-focus or steal focus");
  assert.equal(h.qsCalls.length, 0, "no restore query for a focused node outside the rewritten subtree");
});

// ---------------------------------------------------------------------------
// Focus survival across a relTime tick: Cancel among MULTIPLE jobs
// ---------------------------------------------------------------------------

test("focus VM: with two running jobs, focused Cancel restores onto the SAME job's rebuilt button", () => {
  const h = makeHarness();
  h.api.jobsData = [runningJob({ id: "job-a" }), runningJob({ id: "job-b" })];
  h.api.openJobsPanel();
  assert.equal(h.listWrites().length, 1);
  assert.ok(h.list.innerHTML.includes('data-cancel-job="job-a"') && h.list.innerHTML.includes('data-cancel-job="job-b"'));

  const btnB = new h.FakeEl("", "BUTTON");
  btnB.setAttribute("data-cancel-job", "job-b");
  btnB.focus();
  h.list.contains = (el) => el === btnB; // focused node IS inside the list
  wireDestructiveRewrite(h, h.list, btnB);
  let rebuilt = null;
  h.list.querySelector = (sel) => {
    h.qsCalls.push({ el: h.list, sel });
    const m = /^\[data-cancel-job="(.*)"\]$/.exec(sel);
    if (!m) return null;
    for (const mm of h.list.innerHTML.matchAll(/data-cancel-job="([^"]*)"/g)) {
      if (mm[1] === m[1]) {
        rebuilt = new h.FakeEl("", "BUTTON");
        rebuilt.setAttribute("data-cancel-job", mm[1]);
        rebuilt.dataset.cancelJob = mm[1];
        return rebuilt;
      }
    }
    return null;
  };

  h.tick(61000);
  h.api.renderJobsPanel();
  assert.equal(h.listWrites().length, 2, "relTime change must rewrite the list");
  assert.deepEqual(h.qsCalls.map((c) => c.sel), ['[data-cancel-job="job-b"]'],
    "restore must query the value-specific selector, not the first cancel button");
  assert.notEqual(h.doc.activeElement, h.doc.body, "focus must not drop to body");
  assert.notEqual(h.doc.activeElement, btnB, "old node is destroyed");
  assert.equal(h.doc.activeElement, rebuilt, "focus lands on the rebuilt node");
  assert.equal(h.doc.activeElement.dataset.cancelJob, "job-b", "same job, not job-a");
  assert.equal(h.doc.activeElement.focusCalls.at(-1).preventScroll, true, "restore uses preventScroll");
});

// ---------------------------------------------------------------------------
// Shared setHTML restore: other element kinds must keep working
// ---------------------------------------------------------------------------

test("focus VM: setHTML still restores id / data-* / anchor elements; unkeyable focus drops to body", () => {
  const cases = [
    {
      name: "data-action button",
      make: (h) => { const b = new h.FakeEl("", "BUTTON"); b.setAttribute("data-action", "retry"); return b; },
      selector: '[data-action="retry"]',
      rebuild: (h) => { const b = new h.FakeEl("", "BUTTON"); b.setAttribute("data-action", "retry"); return b; },
      html: '<button data-action="retry">Retry</button>',
    },
    {
      name: "id element",
      make: (h) => new h.FakeEl("abort-change", "BUTTON"),
      selector: "#abort-change",
      rebuild: (h) => new h.FakeEl("abort-change", "BUTTON"),
      html: '<button id="abort-change">Abort</button>',
    },
    {
      name: "anchor href",
      make: (h) => { const a = new h.FakeEl("", "A"); a.setAttribute("href", "/spawn"); return a; },
      selector: 'a[href="/spawn"]',
      rebuild: (h) => { const a = new h.FakeEl("", "A"); a.setAttribute("href", "/spawn"); return a; },
      html: '<a href="/spawn">Spawn</a>',
    },
  ];
  for (const c of cases) {
    const h = makeHarness();
    const container = new h.FakeEl("container");
    const el = c.make(h);
    el.focus();
    container.contains = (x) => x === el;
    wireDestructiveRewrite(h, container, el);
    let rebuilt = null;
    container.querySelector = (sel) => {
      h.qsCalls.push({ el: container, sel });
      assert.equal(sel, c.selector, `${c.name}: selector mismatch`);
      rebuilt = c.rebuild(h);
      return rebuilt;
    };
    assert.equal(h.api.setHTML(container, c.html), true, `${c.name}: rewrite happened`);
    assert.equal(h.doc.activeElement, rebuilt, `${c.name}: focus restored onto rebuilt node`);
    assert.equal(rebuilt.focusCalls.at(-1).preventScroll, true, `${c.name}: preventScroll`);
  }
  // Negative: a focused element with no key cannot be restored; focus drops to
  // body and setHTML must not even attempt a query.
  const h = makeHarness();
  const container = new h.FakeEl("container");
  const plain = new h.FakeEl("", "BUTTON");
  plain.focus();
  container.contains = (x) => x === plain;
  wireDestructiveRewrite(h, container, plain);
  assert.equal(h.api.setHTML(container, "<button>plain</button>"), true);
  assert.equal(h.doc.activeElement, h.doc.body, "unkeyable focus drops to body");
  assert.equal(h.qsCalls.length, 0, "no restore query without a focus key");
});

// ---------------------------------------------------------------------------
// Tab trap with Cancel focused: first/last wrap still correct
// ---------------------------------------------------------------------------

test("trap VM: Cancel focused as last -> Tab wraps to close; close as first -> Shift+Tab wraps to Cancel; mid-list not trapped", () => {
  const h = makeHarness();
  h.api.jobsData = [runningJob()];
  h.api.openJobsPanel();
  const cancel = new h.FakeEl("", "BUTTON");
  cancel.setAttribute("data-cancel-job", runningJob().id);
  h.backdrop._buttons = [h.closeBtn, cancel]; // DOM order: close first, Cancel last

  cancel.focus(); // user is on the LAST enabled button
  const e1 = tab(false);
  h.api.jobsPanelKey(e1);
  assert.ok(e1.pd, "Tab on last (Cancel) must be trapped");
  assert.equal(h.doc.activeElement, h.closeBtn, "Tab wraps to first (close)");

  const e2 = tab(true); // close is now focused = first
  h.api.jobsPanelKey(e2);
  assert.ok(e2.pd, "Shift+Tab on first (close) must be trapped");
  assert.equal(h.doc.activeElement, cancel, "Shift+Tab wraps back to last (Cancel)");

  h.closeBtn.focus(); // e2 wrapped focus back to Cancel; reposition on first
  const e3 = tab(false); // forward Tab on first -> browser default into the list
  h.api.jobsPanelKey(e3);
  assert.ok(!e3.pd, "forward Tab on first is not trapped");
  assert.equal(h.doc.activeElement, h.closeBtn);

  cancel.focus();
  const e4 = tab(true); // backward Shift+Tab on last -> browser default
  h.api.jobsPanelKey(e4);
  assert.ok(!e4.pd, "Shift+Tab on last is not trapped");
  assert.equal(h.doc.activeElement, cancel);

  // Middle element: neither direction is trapped.
  const h2 = makeHarness();
  h2.api.jobsData = [runningJob({ id: "a" }), runningJob({ id: "b" })];
  h2.api.openJobsPanel();
  const cA = new h2.FakeEl("", "BUTTON");
  const cB = new h2.FakeEl("", "BUTTON");
  h2.backdrop._buttons = [h2.closeBtn, cA, cB];
  cA.focus();
  const e5 = tab(false); h2.api.jobsPanelKey(e5);
  const e6 = tab(true); h2.api.jobsPanelKey(e6);
  assert.ok(!e5.pd && !e6.pd, "middle button passes both directions to the browser");
  assert.equal(h2.doc.activeElement, cA);
});

test("trap VM: disabled (in-flight) Cancel leaves close as first AND last; hidden buttons skipped; all-disabled is a safe no-op", () => {
  const h = makeHarness();
  h.api.jobsData = [runningJob()];
  h.api.openJobsPanel();
  const cancel = new h.FakeEl("", "BUTTON");
  cancel.setAttribute("data-cancel-job", runningJob().id);
  cancel.disabled = true; // mirrors the rendered disabled attr while cancelling
  h.backdrop._buttons = [h.closeBtn, cancel];

  h.closeBtn.focus();
  const before = h.closeBtn.focusCalls.length;
  const e1 = tab(false);
  h.api.jobsPanelKey(e1);
  assert.ok(e1.pd, "with one enabled button, Tab still traps");
  assert.equal(h.doc.activeElement, h.closeBtn, "wrap target is itself");
  const e2 = tab(true);
  h.api.jobsPanelKey(e2);
  assert.ok(e2.pd, "Shift+Tab still traps");
  assert.equal(h.doc.activeElement, h.closeBtn);
  assert.equal(h.closeBtn.focusCalls.length, before + 2);
  assert.equal(cancel.focusCalls.length, 0, "disabled Cancel never receives focus");

  // Hidden (offsetParent === null) buttons are outside the trap.
  const h2 = makeHarness();
  h2.api.jobsData = [runningJob()];
  h2.api.openJobsPanel();
  const hidden = new h2.FakeEl("", "BUTTON");
  hidden.offsetParent = null;
  const cancel2 = new h2.FakeEl("", "BUTTON");
  h2.backdrop._buttons = [h2.closeBtn, hidden, cancel2];
  cancel2.focus();
  const e3 = tab(false);
  h2.api.jobsPanelKey(e3);
  assert.ok(e3.pd, "last ENABLED button traps even with a hidden button after it");
  assert.equal(h2.doc.activeElement, h2.closeBtn);
  assert.equal(hidden.focusCalls.length, 0, "hidden button never focused");

  // No enabled buttons: no trap, no throw.
  const h3 = makeHarness();
  h3.api.jobsData = [runningJob()];
  h3.api.openJobsPanel();
  const d1 = new h3.FakeEl("", "BUTTON"); d1.disabled = true;
  const d2 = new h3.FakeEl("", "BUTTON"); d2.disabled = true;
  h3.backdrop._buttons = [d1, d2];
  d1.focus();
  const e4 = tab(false);
  h3.api.jobsPanelKey(e4);
  assert.ok(!e4.pd, "empty enabled set must not preventDefault");
  assert.equal(h3.doc.activeElement, d1);
});
