// Independent T12 tester probes (NOT the implementer's tests). Spec: plan Task
// T12 + Review Focus 5. Pins sortEntries ordering/stability/null handling,
// keyed selection surviving a diffEntries patch tick, select-all filtered
// scope, bulk label scope text, the empty-wrapper hide, and the orphan modal's
// typed-confirm gating. The VM harnesses evaluate the REAL app.js source
// verbatim with the REAL lib.js helpers; only the DOM is faked. No production
// behavior is mocked.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const lib = require("../../internal/server/static/lib.js");
const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");
const INV = fs.readFileSync(new URL("../../internal/server/templates/inventory.html", import.meta.url), "utf8");

const mk = (name, extra = {}) => ({ projectId: "p1", name, status: "Running", running: true, ...extra });
const used = (iso) => ({ stats: { lastUsedAt: iso } });

// ---- sortEntries: ordering, direction toggle, null ordering, stability ----

test("sortEntries: name asc/desc are exact reverses", () => {
  const e = [mk("beta"), mk("alpha"), mk("gamma")];
  const asc = lib.sortEntries(e, "name", "asc").map((x) => x.name);
  const desc = lib.sortEntries(e, "name", "desc").map((x) => x.name);
  assert.deepEqual(asc, ["alpha", "beta", "gamma"]);
  assert.deepEqual(desc, ["gamma", "beta", "alpha"]);
  assert.deepEqual(desc, asc.slice().reverse());
});

test("sortEntries: status asc running->stopped->other; desc reverses groups", () => {
  // "other" requires no running boolean (statusKey trusts running first).
  const e = [
    { projectId: "p1", name: "o", status: "Weird" },
    mk("s", { status: "Stopped", running: false }),
    mk("r", { status: "Ready", running: true }),
  ];
  assert.deepEqual(lib.sortEntries(e, "status", "asc").map((x) => x.name), ["r", "s", "o"]);
  assert.deepEqual(lib.sortEntries(e, "status", "desc").map((x) => x.name), ["o", "s", "r"]);
});

test("sortEntries: equal sort keys with equal names preserve input order (stable)", () => {
  // Fully-equal keys: a stable sort must keep the original relative order.
  const e = [
    mk("dup", { status: "Stopped", running: false, stats: { cpuPercent: 1 } }),
    mk("dup", { status: "Stopped", running: false, stats: { cpuPercent: 2 } }),
    mk("dup", { status: "Stopped", running: false, stats: { cpuPercent: 3 } }),
  ];
  const out = lib.sortEntries(e, "status", "asc");
  assert.deepEqual(out.map((x) => x.stats.cpuPercent), [1, 2, 3]);
  const outDesc = lib.sortEntries(e, "status", "desc");
  assert.deepEqual(outDesc.map((x) => x.stats.cpuPercent), [1, 2, 3]);
});

test("sortEntries: equal sort keys with different names tie-break by name asc in BOTH directions", () => {
  // Pins the actual deterministic tie-break (name ascending), independent of dir.
  const e = [mk("zulu", { status: "Stopped", running: false }), mk("alpha", { status: "Stopped", running: false })];
  assert.deepEqual(lib.sortEntries(e, "status", "asc").map((x) => x.name), ["alpha", "zulu"]);
  assert.deepEqual(lib.sortEntries(e, "status", "desc").map((x) => x.name), ["alpha", "zulu"]);
});

test("sortEntries: lastUsed null/missing/zero/invalid sort as oldest (asc first, desc last)", () => {
  const e = [
    mk("new", used("2026-12-17T11:00:00Z")),
    mk("null", { stats: { lastUsedAt: null } }),
    mk("missing"),
    mk("zero", used("0001-01-01T00:00:00Z")),
    mk("bad", used("not-a-date")),
    mk("old", used("2026-12-16T11:00:00Z")),
  ];
  const asc = lib.sortEntries(e, "lastUsed", "asc").map((x) => x.name);
  const desc = lib.sortEntries(e, "lastUsed", "desc").map((x) => x.name);
  // The four no-date entries occupy the front in asc, the tail in desc.
  assert.deepEqual(asc.slice(0, 4).sort(), ["bad", "missing", "null", "zero"]);
  assert.deepEqual(asc.slice(4), ["old", "new"]);
  assert.deepEqual(desc.slice(0, 2), ["new", "old"]);
  assert.deepEqual(desc.slice(2).sort(), ["bad", "missing", "null", "zero"]);
});

test("sortEntries: does not mutate the input array or its elements", () => {
  const e = [mk("b"), mk("a")];
  const snapshot = JSON.stringify(e);
  lib.sortEntries(e, "name", "desc");
  lib.sortEntries(e, "lastUsed", "asc");
  assert.equal(JSON.stringify(e), snapshot);
});

test("sortEntries: null/undefined input yields an empty array, no throw", () => {
  assert.deepEqual(lib.sortEntries(null, "name", "asc"), []);
  assert.deepEqual(lib.sortEntries(undefined, "status", "desc"), []);
});

// ---- VM harness: keyed selection survives a diffEntries patch tick ----

function unescapeAttr(s) {
  return s.replace(/&(amp|lt|gt|quot|#39);/g, (_, e) => ({ amp: "&", lt: "<", gt: ">", quot: '"', "#39": "'" }[e]));
}
const CELL_NAMES = ["status", "sdks", "oc", "git", "res", "lastUsed"];

function makeSelectionHarness() {
  const registry = new Map(); // selector -> element for document.querySelector
  class FakeEl {
    constructor(tag) {
      this.tagName = tag; this.dataset = {}; this.children = []; this._cells = {};
      this._innerHTML = ""; this.checked = false; this.disabled = false; this.indeterminate = false;
      this._text = ""; this._attrs = {}; this._classes = new Set();
      const self = this;
      this.classList = {
        add: (c) => self._classes.add(c), remove: (c) => self._classes.delete(c),
        toggle: (c, on) => { if (on === undefined) { self._classes.has(c) ? self._classes.delete(c) : self._classes.add(c); } else if (on) self._classes.add(c); else self._classes.delete(c); },
        contains: (c) => self._classes.has(c),
      };
    }
    set innerHTML(v) { this._innerHTML = v; if (this.tagName === "TBODY") this._parseRows(v); }
    get innerHTML() { return this._innerHTML; }
    set textContent(v) { this._text = v; }
    get textContent() { return this._text; }
    setAttribute(k, v) { this._attrs[k] = v; }
    getAttribute(k) { return this._attrs[k]; }
    contains() { return false; }
    focus() {}
    querySelector(sel) {
      const m = /^\[data-cell="([^"]+)"\]$/.exec(sel);
      if (m) return this._cells[m[1]] || null;
      if (sel === ".sort-ind") return this._sortInd || null;
      return null;
    }
    querySelectorAll(sel) {
      if (sel === "tr[data-key]") return this.children;
      if (sel === "input[data-select]") return this.children.map((tr) => tr._select).filter(Boolean);
      return [];
    }
    _parseRows(html) {
      this.children = [];
      const re = /<tr data-key="([^"]*)">([\s\S]*?)<\/tr>/g;
      let m;
      while ((m = re.exec(html))) {
        const tr = new FakeEl("TR");
        tr.dataset.key = unescapeAttr(m[1]);
        const sel = /data-select="([^"]*)"/.exec(m[2]);
        if (sel) { const cb = new FakeEl("INPUT"); cb.dataset.select = unescapeAttr(sel[1]); tr._select = cb; }
        for (const c of CELL_NAMES) {
          if (m[2].includes(`<td data-cell="${c}"`)) { const td = new FakeEl("TD"); td.dataset.cell = c; tr._cells[c] = td; }
        }
        this.children.push(tr);
      }
    }
  }
  const ths = ["name", "status", "lastUsed"].map((k) => {
    const th = new FakeEl("TH"); th.dataset.sort = k; th._sortInd = new FakeEl("SPAN"); return th;
  });
  const document = {
    activeElement: null,
    querySelector: (sel) => registry.get(sel) || null,
    querySelectorAll: (sel) => (sel === "#workshops th[data-sort]" ? ths : []),
    addEventListener() {}, removeEventListener() {},
    body: { classList: { add() {}, remove() {} } },
  };
  const sandbox = { document, $: (sel) => document.querySelector(sel), statusKey: lib.statusKey, statusLabel: lib.statusLabel, entryKey: lib.entryKey, console };
  const ctx = vm.createContext(sandbox);
  const start = APP.indexOf("const esc =");
  const end = APP.indexOf("function setConn");
  assert.ok(start > 0 && end > start, "app.js markers not found");
  vm.runInContext(APP.slice(start, end), ctx, { filename: "app.js[sel-slice]" });
  const api = vm.runInContext("({ rowHTML, applySelection, updateSelectAll, updateBulkLabels, updateSortHeaders, patchRow, rebuildRows, cellHTML, fieldCells })", ctx);
  const tbody = new FakeEl("TBODY");
  return { api, tbody, ths, registry, FakeEl };
}

const mkEntry = (pid, name, extra = {}) => ({
  projectId: pid, projectPath: "/home/u/" + name, name, status: "Running", running: true, launched: true,
  stats: { cpuPercent: 10, memUsage: 2048, memTotal: 8192, lastUsedAt: "2026-12-17T11:59:30Z" }, ...extra,
});

test("selection: checkbox keyed by entryKey; applySelection checks exactly the selected set", () => {
  const h = makeSelectionHarness();
  const entries = [mkEntry("p1", "dev"), mkEntry("p2", "prod")];
  h.api.rebuildRows(h.tbody, entries);
  const selected = new Set(["p1/dev"]);
  h.api.applySelection(h.tbody, selected);
  const cbs = h.tbody.querySelectorAll("input[data-select]");
  assert.equal(cbs.length, 2);
  assert.equal(cbs.find((c) => c.dataset.select === "p1/dev").checked, true);
  assert.equal(cbs.find((c) => c.dataset.select === "p2/prod").checked, false);
});

test("selection: survives a meter-only diffEntries patch tick (element identity + checked state)", () => {
  const h = makeSelectionHarness();
  const entries = [mkEntry("p1", "dev"), mkEntry("p2", "prod")];
  h.api.rebuildRows(h.tbody, entries);
  const selected = new Set(["p2/prod"]);
  h.api.applySelection(h.tbody, selected);
  const before = h.tbody.querySelectorAll("tr[data-key]").slice();
  const cbBefore = h.tbody.querySelectorAll("input[data-select]").find((c) => c.dataset.select === "p2/prod");
  assert.equal(cbBefore.checked, true);

  let cur = entries;
  for (let tick = 0; tick < 3; tick++) {
    const next = cur.map((e) => JSON.parse(JSON.stringify(e)));
    next[0].stats.cpuPercent = 20 + tick * 7; // meter churn on the UNSELECTED row
    const diff = lib.diffEntries(cur, next);
    // The select cell must never be a patch target.
    for (const fields of diff.changed.values()) {
      for (const f of fields) assert.ok(!(h.api.fieldCells[f] || []).includes("select"), "select cell must not be patchable");
    }
    assert.ok(!Object.keys(h.api.cellHTML).includes("select"), "cellHTML must have no select entry");
    const byKey = new Map(next.map((e) => [lib.entryKey(e), e]));
    for (const tr of h.tbody.querySelectorAll("tr[data-key]")) {
      h.api.patchRow(tr, byKey.get(tr.dataset.key), diff.changed.get(tr.dataset.key) || []);
    }
    const after = h.tbody.querySelectorAll("tr[data-key]");
    for (let i = 0; i < before.length; i++) assert.equal(after[i], before[i], "row element must be reused");
    const cbAfter = h.tbody.querySelectorAll("input[data-select]").find((c) => c.dataset.select === "p2/prod");
    assert.equal(cbAfter, cbBefore, "checkbox element must survive the patch");
    assert.equal(cbAfter.checked, true, "checked state must survive the patch");
    cur = next;
  }
});

test("selection: a reorder rebuild re-applies selection by key, not by row position", () => {
  const h = makeSelectionHarness();
  const a = mkEntry("p1", "aaa"), b = mkEntry("p2", "bbb");
  h.api.rebuildRows(h.tbody, [a, b]);
  const selected = new Set(["p2/bbb"]);
  h.api.applySelection(h.tbody, selected);
  // Reorder (full rebuild) then re-apply selection as render() does.
  h.api.rebuildRows(h.tbody, [b, a]);
  h.api.applySelection(h.tbody, selected);
  const cbs = h.tbody.querySelectorAll("input[data-select]");
  assert.equal(cbs[0].dataset.select, "p2/bbb");
  assert.equal(cbs[0].checked, true, "selection follows the key across reorder");
  assert.equal(cbs[1].checked, false);
});

test("select-all: checked/indeterminate/disabled reflect the FILTERED entries only", () => {
  const h = makeSelectionHarness();
  const box = new h.FakeEl("INPUT");
  h.registry.set("#select-all", box);
  const visible = [mkEntry("p1", "dev"), mkEntry("p2", "prod")]; // filtered subset
  // selected includes a key OUTSIDE the visible subset -> must not count.
  const selected = new Set(["p1/dev", "p9/hidden"]);
  h.api.updateSelectAll(visible, selected);
  assert.equal(box.disabled, false);
  assert.equal(box.checked, false, "out-of-filter selection must not make select-all checked");
  assert.equal(box.indeterminate, true);
  // all visible selected -> checked, not indeterminate
  h.api.updateSelectAll(visible, new Set(["p1/dev", "p2/prod"]));
  assert.equal(box.checked, true);
  assert.equal(box.indeterminate, false);
  // none visible selected -> unchecked
  h.api.updateSelectAll(visible, new Set());
  assert.equal(box.checked, false);
  assert.equal(box.indeterminate, false);
  // empty visible -> disabled
  h.api.updateSelectAll([], new Set(["p1/dev"]));
  assert.equal(box.disabled, true);
  assert.equal(box.checked, false);
});

test("bulk labels: scope text switches between all and selected (n) via textContent", () => {
  const h = makeSelectionHarness();
  const btns = {};
  for (const id of ["#btn-apply-all", "#btn-upgrade-all", "#btn-squad-all"]) {
    btns[id] = new h.FakeEl("BUTTON"); h.registry.set(id, btns[id]);
  }
  h.api.updateBulkLabels(new Set());
  assert.equal(btns["#btn-apply-all"].textContent, "Apply config to all");
  assert.equal(btns["#btn-upgrade-all"].textContent, "Update all opencode");
  assert.equal(btns["#btn-squad-all"].textContent, "Install squad on all");
  h.api.updateBulkLabels(new Set(["p1/dev", "p2/prod"]));
  assert.equal(btns["#btn-apply-all"].textContent, "Apply config to selected (2)");
  assert.equal(btns["#btn-upgrade-all"].textContent, "Update opencode on selected (2)");
  assert.equal(btns["#btn-squad-all"].textContent, "Install squad on selected (2)");
});

test("sort headers: aria-sort + indicator reflect active column and direction", () => {
  const h = makeSelectionHarness();
  h.api.updateSortHeaders("status", "desc");
  const byKey = Object.fromEntries(h.ths.map((th) => [th.dataset.sort, th]));
  assert.equal(byKey.status.getAttribute("aria-sort"), "descending");
  assert.equal(byKey.status._sortInd.textContent, "▼");
  assert.equal(byKey.name.getAttribute("aria-sort"), "none");
  assert.equal(byKey.name._sortInd.textContent, "");
  h.api.updateSortHeaders("name", "asc");
  assert.equal(byKey.name.getAttribute("aria-sort"), "ascending");
  assert.equal(byKey.name._sortInd.textContent, "▲");
  assert.equal(byKey.status.getAttribute("aria-sort"), "none");
});

// ---- VM harness: orphan modal typed-confirm gating (real openModal) ----

function makeModalHarness() {
  class MEl {
    constructor() {
      this._classes = new Set(); this.disabled = false; this.value = ""; this.textContent = "";
      this.type = ""; this.placeholder = ""; this.onclick = null; this.oninput = null;
      this.isConnected = true; this.offsetParent = {};
      const self = this;
      this.classList = {
        add: (c) => self._classes.add(c), remove: (c) => self._classes.delete(c),
        toggle: (c, on) => { if (on) self._classes.add(c); else self._classes.delete(c); },
        contains: (c) => self._classes.has(c),
      };
    }
    focus() { document.activeElement = this; }
    addEventListener(ev, fn) { (this._listeners ||= {})[ev] = fn; }
    removeEventListener(ev) { if (this._listeners) delete this._listeners[ev]; }
    querySelectorAll() { return [confirmBtn, cancelBtn, inputEl]; }
  }
  const backdrop = new MEl(), inputWrap = new MEl(), inputEl = new MEl(),
    confirmBtn = new MEl(), cancelBtn = new MEl(), title = new MEl(), body = new MEl(), label = new MEl();
  const reg = {
    "#modal-backdrop": backdrop, "#modal-input-wrap": inputWrap, "#modal-input": inputEl,
    "#modal-confirm": confirmBtn, "#modal-cancel": cancelBtn, "#modal-title": title,
    "#modal-body": body, "#modal-input-label": label,
  };
  const keyHandlers = [];
  const document = {
    activeElement: null,
    querySelector: (sel) => reg[sel] || null,
    addEventListener: (ev, fn) => { if (ev === "keydown") keyHandlers.push(fn); },
    removeEventListener: (ev, fn) => { const i = keyHandlers.indexOf(fn); if (i >= 0) keyHandlers.splice(i, 1); },
    body: { classList: { add() {}, remove() {} } },
  };
  const sandbox = { document, $: (sel) => document.querySelector(sel), jobsPanelOpen: false, closeJobsPanel: () => {}, console };
  const ctx = vm.createContext(sandbox);
  const start = APP.indexOf("let modalOpen = false;");
  const end = APP.indexOf("let tokenAsk = null;");
  assert.ok(start > 0 && end > start, "openModal markers not found");
  vm.runInContext(APP.slice(start, end), ctx, { filename: "app.js[modal-slice]" });
  const openModal = vm.runInContext("openModal", ctx);
  const pressKey = (key) => { for (const fn of keyHandlers.slice()) fn({ key, preventDefault() {}, shiftKey: false }); };
  return { openModal, backdrop, inputEl, confirmBtn, cancelBtn, pressKey, document };
}

test("orphan modal: confirm disabled until the typed name exactly matches expected", async () => {
  const h = makeModalHarness();
  const p = h.openModal({ title: "Remove", message: "m", confirmLabel: "Remove instance", danger: true,
    input: { label: "Instance name", placeholder: "type…", expected: "workshop-x" } });
  assert.equal(h.confirmBtn.disabled, true, "confirm must start disabled for a typed-confirm modal");
  assert.equal(h.inputEl.value, "");
  // wrong / partial / case-mismatched input keeps it disabled
  for (const v of ["workshop", "workshop-", "WORKSHOP-X", "workshop-x ", " workshop-x"]) {
    h.inputEl.value = v; h.inputEl.oninput();
    assert.equal(h.confirmBtn.disabled, true, `must stay disabled for ${JSON.stringify(v)}`);
  }
  // Enter while disabled must NOT confirm
  h.document.activeElement = h.inputEl;
  h.pressKey("Enter");
  assert.equal(h.backdrop.classList.contains("hidden"), false, "Enter on disabled confirm must not close");
  // exact match enables
  h.inputEl.value = "workshop-x"; h.inputEl.oninput();
  assert.equal(h.confirmBtn.disabled, false);
  h.confirmBtn.onclick();
  assert.equal(await p, "workshop-x", "modal resolves with the typed name");
});

test("orphan modal: Enter confirms only when enabled; Escape cancels to null", async () => {
  const h = makeModalHarness();
  const p = h.openModal({ input: { expected: "abc" } });
  h.document.activeElement = h.inputEl;
  h.inputEl.value = "abc"; h.inputEl.oninput();
  h.pressKey("Enter");
  assert.equal(await p, "abc");

  const h2 = makeModalHarness();
  const p2 = h2.openModal({ input: { expected: "abc" } });
  h2.pressKey("Escape");
  assert.equal(await p2, null, "Escape cancels a typed modal to null");
});

test("plain modal (no input): confirm enabled immediately, resolves true / cancel false", async () => {
  const h = makeModalHarness();
  const p = h.openModal({ title: "t", message: "m" });
  assert.equal(h.confirmBtn.disabled, false);
  h.confirmBtn.onclick();
  assert.equal(await p, true);
  const h2 = makeModalHarness();
  const p2 = h2.openModal({});
  h2.cancelBtn.onclick();
  assert.equal(await p2, false);
});

// ---- empty-wrapper hide: independent static pin ----

test("empty result hides the bordered wrapper (#workshops-wrap), not just the table", () => {
  assert.ok(INV.includes('<div class="table-wrap" id="workshops-wrap">'), "wrapper must carry the id");
  const inv = APP.slice(APP.indexOf("pages.inventory = () => {"), APP.indexOf("pages.detail = () => {"));
  assert.ok(inv.includes('$("#workshops-wrap").classList.toggle("hidden", entries.length === 0);'),
    "hide target must be the wrapper");
  assert.ok(!inv.includes('$("#workshops").classList.toggle("hidden"'), "table-only hide must be gone");
});
