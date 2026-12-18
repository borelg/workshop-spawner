// T12 round-1 re-verification probes (tester, independent of the implementer's
// t12_scope.test.mjs). Spec: bulk scope is captured AT CLICK. Pins:
//  (a) partial prune {A,B} -> B vanishes before confirm: POST targets=[A] only,
//      live button label/count honest, modal keeps the click-time scope;
//  (b) n==0 at click -> {all:true} on all three endpoints;
//  plus the two mutation-killers for the pre-fix live-selection semantics:
//      selection pruned to ZERO must abort (never escalate to all), and
//      editing the selection while the modal is open must not change the
//      confirmed scope. Runs the REAL app.js verbatim in a vm with the real
//      lib.js helpers; only DOM/fetch/timers are faked (auto-vivified elements,
//      selection driven through the page's own change listeners).
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const lib = require("../../internal/server/static/lib.js");
const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");

const entry = (name) => ({
  projectId: "p1", projectPath: "/home/u/" + name, name,
  status: "Running", running: true, launched: true,
  stats: { cpuPercent: 5, memUsage: 1024, memTotal: 4096, lastUsedAt: "2026-12-17T11:00:00Z" },
});
const snapshotOf = (entries) => ({
  entries, orphans: [], daemonVersion: "0.9.4", refreshInterval: 5,
  takenAt: "2026-12-17T12:00:00Z",
});

function harness(initialEntries) {
  const calls = [];
  const state = { snapshot: snapshotOf(initialEntries) };

  class El {
    constructor(tag = "DIV") {
      this.tagName = tag; this.dataset = {}; this.children = []; this.parent = null;
      this.disabled = false; this.checked = false; this.indeterminate = false;
      this.value = ""; this.title = ""; this.className = ""; this.content = "";
      this.style = {}; this.offsetParent = {}; this.isConnected = true;
      this._text = ""; this._html = ""; this._attrs = {}; this._classes = new Set();
      this.listeners = {}; this.onclick = null; this.oninput = null; this.onchange = null;
      const self = this;
      this.classList = {
        add: (c) => self._classes.add(c),
        remove: (c) => self._classes.delete(c),
        contains: (c) => self._classes.has(c),
        toggle(c, on) {
          const want = on === undefined ? !self._classes.has(c) : !!on;
          if (want) self._classes.add(c); else self._classes.delete(c);
          return want;
        },
      };
    }
    set textContent(v) { this._text = String(v); }
    get textContent() { return this._text; }
    set innerHTML(v) { this._html = String(v); }
    get innerHTML() { return this._html; }
    setAttribute(k, v) { this._attrs[k] = String(v); }
    getAttribute(k) { return k in this._attrs ? this._attrs[k] : null; }
    hasAttribute(k) { return k in this._attrs; }
    removeAttribute(k) { delete this._attrs[k]; }
    appendChild(c) { c.parent = this; this.children.push(c); return c; }
    prepend(c) { c.parent = this; this.children.unshift(c); }
    remove() {
      if (this.parent) {
        const i = this.parent.children.indexOf(this);
        if (i >= 0) this.parent.children.splice(i, 1);
        this.parent = null;
      }
    }
    get firstElementChild() { return this.children[0] || null; }
    contains() { return false; }
    focus() { doc.activeElement = this; }
    addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); }
    removeEventListener(t, fn) {
      const a = this.listeners[t] || [];
      const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1);
    }
    querySelector() { return null; }
    querySelectorAll() { return []; }
    closest() { return null; }
  }

  const reg = new Map();
  const docListeners = {};
  const doc = {
    activeElement: null, hidden: false, title: "",
    body: Object.assign(new El("BODY"), { dataset: { page: "inventory" } }),
    documentElement: { dataset: { theme: "light" } },
    querySelector(sel) {
      if (!reg.has(sel)) {
        const el = new El(sel.startsWith("meta") ? "META" : "DIV");
        if (sel === "#status-filter") {
          el.options = [{ value: "" }, { value: "Ready" }, { value: "Stopped" }, { value: "Not launched" }];
        }
        if (sel === 'meta[name="csrf-token"]') el.content = "tok";
        reg.set(sel, el);
      }
      return reg.get(sel);
    },
    querySelectorAll() { return []; },
    createElement: (tag) => new El(tag.toUpperCase()),
    addEventListener: (t, fn) => { (docListeners[t] ||= []).push(fn); },
    removeEventListener: (t, fn) => {
      const a = docListeners[t] || [];
      const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1);
    },
  };

  const route = (path, method) => {
    if (path === "/api/snapshot" || path === "/api/refresh") return state.snapshot;
    if (path === "/api/jobs") return { ok: true, jobs: [] };
    if (path === "/api/jobs/job-1") {
      return { ok: true, job: { id: "job-1", kind: "apply-config", status: "done", steps: [], createdAt: "2026-12-17T12:00:00Z" } };
    }
    if (method === "POST") return { ok: true, jobId: "job-1" };
    return { ok: true };
  };
  const fetch = async (path, opts = {}) => {
    const method = opts.method || "GET";
    calls.push({ path, method, body: opts.body });
    return { status: 200, ok: true, statusText: "OK", json: async () => route(path, method) };
  };
  const store = () => {
    const m = new Map();
    return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k) };
  };

  const sandbox = {
    document: doc, console, Intl, URLSearchParams, fetch,
    navigator: { clipboard: { writeText: async () => {} } },
    CSS: { escape: (s) => String(s).replace(/["\\]/g, "\\$&") },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    localStorage: store(), sessionStorage: store(),
    location: { search: "", pathname: "/" },
    history: { replaceState() {} },
    setTimeout: () => 0, clearTimeout: () => {}, setInterval: () => 0, clearInterval: () => {},
    requestAnimationFrame: () => 0,
    statusKey: lib.statusKey, statusLabel: lib.statusLabel, backoffDelay: lib.backoffDelay,
    entryKey: lib.entryKey, diffEntries: lib.diffEntries, sortEntries: lib.sortEntries,
  };
  vm.runInContext(APP, vm.createContext(sandbox), { filename: "app.js" });

  const flush = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); };
  const tick = (entries) => {
    state.snapshot = snapshotOf(entries);
    for (const fn of docListeners.visibilitychange || []) fn();
  };
  // Drive selection through the page's OWN tbody change listener.
  const select = (key, on = true) => {
    const cb = { dataset: { select: key }, checked: on, closest(sel) { return sel === "input[data-select]" ? this : null; } };
    for (const fn of doc.querySelector("#workshops tbody").listeners.change || []) fn({ target: cb });
  };
  const posts = (path) => calls.filter((c) => c.path === path && c.method === "POST");
  const errorToasts = () => doc.querySelector("#toasts").children
    .filter((c) => c.className === "toast error")
    .map((c) => (c.children[0] ? c.children[0].textContent : ""));
  const el = (sel) => doc.querySelector(sel);
  return { flush, tick, select, posts, errorToasts, el };
}

test("(a) partial prune: {alpha,beta} -> beta vanishes before confirm -> apply POST targets=[alpha] only, labels honest", async () => {
  const h = harness([entry("alpha"), entry("beta")]);
  await h.flush();
  h.select("p1/alpha");
  h.select("p1/beta");
  assert.equal(h.el("#btn-apply-all").textContent, "Apply config to selected (2)");
  const p = h.el("#btn-apply-all").onclick(); // scope captured here
  assert.equal(h.el("#modal-title").textContent, "Apply config to 2 selected workshops");
  assert.equal(h.el("#modal-confirm").textContent, "Apply to selected (2)");
  h.tick([entry("alpha")]); // beta disappears; render prunes the live selection
  await h.flush();
  assert.equal(h.el("#btn-apply-all").textContent, "Apply config to selected (1)", "live label must reflect the pruned count, not the stale 2 or 'all'");
  assert.equal(h.el("#modal-title").textContent, "Apply config to 2 selected workshops", "modal keeps the scope captured at click");
  h.el("#modal-confirm").onclick();
  await p;
  await h.flush();
  const posts = h.posts("/api/opencode/apply");
  assert.equal(posts.length, 1);
  assert.deepEqual(JSON.parse(posts[0].body), { targets: [{ projectId: "p1", name: "alpha" }] });
  assert.deepEqual(h.errorToasts(), [], "partial prune is not an error: the surviving subset is acted on");
});

test("(a) partial prune: survivor is the SECOND selected entry -> squad POST targets=[beta] only", async () => {
  const h = harness([entry("alpha"), entry("beta")]);
  await h.flush();
  h.select("p1/alpha");
  h.select("p1/beta");
  const p = h.el("#btn-squad-all").onclick();
  assert.equal(h.el("#modal-title").textContent, "Install coding squad on 2 selected workshops");
  h.tick([entry("beta")]); // alpha disappears this time
  await h.flush();
  assert.equal(h.el("#btn-squad-all").textContent, "Install squad on selected (1)");
  h.el("#modal-confirm").onclick();
  await p;
  await h.flush();
  const posts = h.posts("/api/squad/install");
  assert.equal(posts.length, 1);
  assert.deepEqual(JSON.parse(posts[0].body), { targets: [{ projectId: "p1", name: "beta" }] });
});

test("(b) n==0 at click -> {all:true} on apply, upgrade and squad", async () => {
  const cases = [
    ["#btn-apply-all", "/api/opencode/apply", "Apply config to all workshops", "Apply to all"],
    ["#btn-upgrade-all", "/api/opencode/upgrade", "Update all opencode", "Update all"],
    ["#btn-squad-all", "/api/squad/install", "Install coding squad on all workshops", "Install on all"],
  ];
  for (const [btn, ep, title, label] of cases) {
    const h = harness([entry("alpha"), entry("beta")]); // entries exist, none selected
    await h.flush();
    const p = h.el(btn).onclick();
    assert.equal(h.el("#modal-title").textContent, title);
    assert.equal(h.el("#modal-confirm").textContent, label);
    h.el("#modal-confirm").onclick();
    await p;
    await h.flush();
    const posts = h.posts(ep);
    assert.equal(posts.length, 1, ep);
    assert.deepEqual(JSON.parse(posts[0].body), { all: true }, ep);
  }
});

test("(a/kill) selection pruned to ZERO before confirm -> abort with toast, never {all:true}", async () => {
  const h = harness([entry("alpha"), entry("beta")]);
  await h.flush();
  h.select("p1/alpha");
  h.select("p1/beta");
  const p = h.el("#btn-upgrade-all").onclick();
  assert.equal(h.el("#modal-title").textContent, "Update opencode on 2 selected workshops");
  h.tick([]); // everything vanishes
  await h.flush();
  assert.equal(h.el("#btn-upgrade-all").textContent, "Update all opencode");
  h.el("#modal-confirm").onclick();
  await p;
  await h.flush();
  assert.equal(h.posts("/api/opencode/upgrade").length, 0, "a vanished selection must NOT escalate to all");
  assert.ok(h.errorToasts().includes("selection no longer exists"), `error toast expected, got ${JSON.stringify(h.errorToasts())}`);
});

test("(a/kill) selection edited while modal open -> confirmed scope stays the one captured at click", async () => {
  const h = harness([entry("alpha"), entry("beta")]);
  await h.flush();
  h.select("p1/alpha");
  const p = h.el("#btn-apply-all").onclick();
  assert.equal(h.el("#modal-title").textContent, "Apply config to 1 selected workshops");
  // User changes their mind WHILE the modal is open: deselect alpha, select beta.
  h.select("p1/alpha", false);
  h.select("p1/beta");
  assert.equal(h.el("#btn-apply-all").textContent, "Apply config to selected (1)");
  h.el("#modal-confirm").onclick();
  await p;
  await h.flush();
  const posts = h.posts("/api/opencode/apply");
  assert.equal(posts.length, 1);
  assert.deepEqual(JSON.parse(posts[0].body), { targets: [{ projectId: "p1", name: "alpha" }] },
    "the confirmed action must match the scope shown when the modal opened, not the live selection");
});
