// T12 round-1 scope pins (implementer). Spec: lead fix 1 — bulk scope is
// captured AT CLICK; a selection pruned to zero between click and confirm
// must abort with a toast, never escalate to {all:true}. Runs the REAL
// app.js verbatim in a vm (real openModal/api/toast/render pipeline, real
// lib.js helpers); only the DOM, fetch and timers are faked. The prune is
// triggered through the page's own visibilitychange -> load -> render path.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const lib = require("../../internal/server/static/lib.js");
const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");

const mkEntry = (name) => ({
  projectId: "p1", projectPath: "/home/u/" + name, name,
  status: "Running", running: true, launched: true,
  stats: { cpuPercent: 10, memUsage: 2048, memTotal: 8192, lastUsedAt: "2026-12-17T11:59:30Z" },
});
const snap = (entries) => ({
  entries, orphans: [], daemonVersion: "0.9.4", refreshInterval: 5,
  takenAt: "2026-12-17T12:00:00Z",
});

function makeHarness(initialEntries) {
  const calls = []; // every fetch: {path, method, body}
  const state = { snapshot: snap(initialEntries) };

  class FakeEl {
    constructor(tag = "DIV", id = "") {
      this.tagName = tag; this.id = id; this.dataset = {};
      this.children = []; this.disabled = false; this.checked = false; this.indeterminate = false;
      this.value = ""; this._text = ""; this._html = ""; this._attrs = {}; this._classes = new Set();
      this.listeners = {}; this.onclick = null; this.oninput = null; this.onchange = null;
      this.isConnected = true; this.offsetParent = {}; this.style = {}; this.title = "";
      this.className = ""; this.content = "";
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
    set textContent(v) { this._text = String(v); }
    get textContent() { return this._text; }
    set innerHTML(v) { this._html = v; }
    get innerHTML() { return this._html; }
    setAttribute(k, v) { this._attrs[k] = String(v); }
    getAttribute(k) { return k in this._attrs ? this._attrs[k] : null; }
    hasAttribute(k) { return k in this._attrs; }
    appendChild(c) { this.children.push(c); return c; }
    get firstElementChild() { return this.children[0] || null; }
    contains() { return false; }
    focus() { doc.activeElement = this; }
    addEventListener(t, fn) { (this.listeners[t] ||= []).push(fn); }
    removeEventListener() {}
    querySelector(sel) { return sel === ".sort-ind" ? this._sortInd || null : null; }
    querySelectorAll(sel) {
      if (sel === "tr[data-key]") return this.children;
      if (sel === "input[data-select]") return this.children.map((tr) => tr._select).filter(Boolean);
      return [];
    }
    closest() { return null; }
  }

  const reg = new Map();
  const el = (sel, tag, id) => { const e = new FakeEl(tag, id); reg.set(sel, e); return e; };
  const search = el("#search", "INPUT"); search.value = "";
  const filter = el("#status-filter", "SELECT");
  filter.value = "";
  filter.options = [{ value: "" }, { value: "Ready" }, { value: "Stopped" }, { value: "Not launched" }];
  el("#fleet"); el("#daemon-error"); el("#lxd-error"); el("#meta-info"); el("#conn");
  const tbody = el("#workshops tbody", "TBODY");
  el("#workshops thead", "THEAD");
  el("#workshops-wrap"); el("#empty"); el("#orphans-section"); el("#orphans");
  const selectAll = el("#select-all", "INPUT");
  const btnApply = el("#btn-apply-all", "BUTTON");
  const btnUpgrade = el("#btn-upgrade-all", "BUTTON");
  const btnSquad = el("#btn-squad-all", "BUTTON");
  el("#refresh-now", "BUTTON"); el("#job-panel");
  const toasts = el("#toasts");
  const backdrop = el("#modal-backdrop"); backdrop._classes.add("hidden");
  el("#modal-input-wrap"); const modalInput = el("#modal-input", "INPUT");
  const confirmBtn = el("#modal-confirm", "BUTTON");
  const cancelBtn = el("#modal-cancel", "BUTTON");
  const modalTitle = el("#modal-title", "H2");
  el("#modal-body", "P"); el("#modal-input-label", "LABEL");
  el("#theme-toggle", "BUTTON"); el("#jobs-badge", "BUTTON");
  const jobsCount = el("#jobs-count", "SPAN"); jobsCount.textContent = "0";
  el("#jobs-list"); el("#jobs-backdrop"); el("#jobs-close", "BUTTON");
  el('meta[name="csrf-token"]').content = "tok";
  el('meta[name="theme-color"]');
  el("#main");
  const ths = ["name", "status", "lastUsed"].map((k) => {
    const th = new FakeEl("TH"); th.dataset.sort = k; th._sortInd = new FakeEl("SPAN"); return th;
  });

  const docListeners = {};
  const doc = {
    activeElement: null, hidden: false, title: "",
    body: Object.assign(new FakeEl("BODY"), { dataset: { page: "inventory" } }),
    documentElement: { dataset: { theme: "light" } },
    querySelector: (sel) => reg.get(sel) || null,
    querySelectorAll: (sel) => (sel === "#workshops th[data-sort]" ? ths : []),
    createElement: (tag) => new FakeEl(tag.toUpperCase()),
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
  const ctx = vm.createContext(sandbox);
  vm.runInContext(APP, ctx, { filename: "app.js" });

  const flush = async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); };
  const tick = (entries) => {
    state.snapshot = snap(entries);
    for (const fn of docListeners.visibilitychange || []) fn();
  };
  const select = (key, on = true) => {
    const cb = { dataset: { select: key }, checked: on, closest(sel) { return sel === "input[data-select]" ? this : null; } };
    for (const fn of tbody.listeners.change || []) fn({ target: cb });
  };
  const posts = (path) => calls.filter((c) => c.path === path && c.method === "POST");
  const errorToasts = () => toasts.children.filter((c) => c.className === "toast error")
    .map((c) => (c.children[0] ? c.children[0].textContent : ""));
  return { flush, tick, select, posts, errorToasts, btnApply, btnUpgrade, btnSquad, confirmBtn, cancelBtn, modalTitle, selectAll, calls };
}

test("bulk scope: selection pruned to 0 between click and confirm -> no POST, error toast, never all", async () => {
  const h = makeHarness([mkEntry("dev")]);
  await h.flush();
  h.select("p1/dev");
  assert.equal(h.btnApply.textContent, "Apply config to selected (1)");
  const p = h.btnApply.onclick(); // click captures the scope
  assert.equal(h.modalTitle.textContent, "Apply config to 1 selected workshops");
  assert.equal(h.confirmBtn.disabled, false);
  h.tick([]); // poll/visibility tick: workshop gone, render prunes the selection
  await h.flush();
  assert.equal(h.btnApply.textContent, "Apply config to all", "label follows the pruned selection");
  assert.equal(h.modalTitle.textContent, "Apply config to 1 selected workshops", "modal keeps the scope captured at click");
  h.confirmBtn.onclick();
  await p;
  await h.flush();
  assert.equal(h.posts("/api/opencode/apply").length, 0, "must NOT post when the confirmed selection no longer exists");
  assert.ok(h.errorToasts().includes("selection no longer exists"), `error toast expected, got ${JSON.stringify(h.errorToasts())}`);
});

test("bulk scope: intact selection posts exactly the captured targets", async () => {
  const h = makeHarness([mkEntry("dev"), mkEntry("prod")]);
  await h.flush();
  h.select("p1/dev");
  const p = h.btnApply.onclick();
  h.confirmBtn.onclick();
  await p;
  await h.flush();
  const posts = h.posts("/api/opencode/apply");
  assert.equal(posts.length, 1);
  assert.deepEqual(JSON.parse(posts[0].body), { targets: [{ projectId: "p1", name: "dev" }] });
});

test("bulk scope: no selection at click posts all=true", async () => {
  const h = makeHarness([mkEntry("dev")]);
  await h.flush();
  const p = h.btnApply.onclick();
  assert.equal(h.modalTitle.textContent, "Apply config to all workshops");
  h.confirmBtn.onclick();
  await p;
  await h.flush();
  const posts = h.posts("/api/opencode/apply");
  assert.equal(posts.length, 1);
  assert.deepEqual(JSON.parse(posts[0].body), { all: true });
});

test("bulk scope: partial prune acts on the surviving captured subset, never all", async () => {
  const h = makeHarness([mkEntry("dev"), mkEntry("prod")]);
  await h.flush();
  h.select("p1/dev");
  h.select("p1/prod");
  const p = h.btnUpgrade.onclick();
  assert.equal(h.modalTitle.textContent, "Update opencode on 2 selected workshops");
  h.tick([mkEntry("dev")]); // prod disappears
  await h.flush();
  h.confirmBtn.onclick();
  await p;
  await h.flush();
  const posts = h.posts("/api/opencode/upgrade");
  assert.equal(posts.length, 1);
  assert.deepEqual(JSON.parse(posts[0].body), { targets: [{ projectId: "p1", name: "dev" }] });
});

test("bulk scope: cancel never posts, regardless of selection", async () => {
  const h = makeHarness([mkEntry("dev")]);
  await h.flush();
  h.select("p1/dev");
  const p = h.btnSquad.onclick();
  h.cancelBtn.onclick();
  await p;
  await h.flush();
  assert.equal(h.posts("/api/squad/install").length, 0);
});
