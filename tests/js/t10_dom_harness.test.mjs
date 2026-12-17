// Independent T10 DOM-less harness (tester). Spec: plan Task T10 — per-cell
// inventory patch, no full tbody rewrite on unchanged/meter-only ticks, row
// identity preserved (selection/focus surrogate), hostile names escaped.
//
// Built independently of the implementer's throwaway harness: slices the real
// app.js source (esc .. rebuildRows), evaluates it in a vm context with the
// REAL lib.js helpers and a minimal fake DOM that records every innerHTML /
// textContent / title write. Clock is frozen so relTime() output is stable and
// "unchanged tick" is measurable. No implementation behavior is mocked: the
// functions under test are the production source, verbatim.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import vm from "node:vm";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const lib = require("../../internal/server/static/lib.js");
const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");

const CELL_NAMES = ["status", "sdks", "oc", "git", "res", "lastUsed"];
const FROZEN_NOW = Date.parse("2026-12-17T12:00:00Z");
const LAST_USED = "2026-12-17T11:59:30Z"; // 30s before frozen now -> stable relTime

function unescapeAttr(s) {
  return s.replace(/&(amp|lt|gt|quot|#39);/g, (_, e) =>
    ({ amp: "&", lt: "<", gt: ">", quot: '"', "#39": "'" }[e]));
}

function makeHarness() {
  const htmlWrites = [];   // {el, value} for every innerHTML/textContent assignment
  const attrWrites = [];   // {el, value} for title assignments

  class FakeEl {
    constructor(tag) {
      this.tagName = tag;
      this.dataset = {};
      this.children = [];
      this._cells = {};
      this._innerHTML = "";
      this._title = "";
    }
    set innerHTML(v) {
      htmlWrites.push({ el: this, value: v });
      this._innerHTML = v;
      if (this.tagName === "TBODY") this._parseRows(v);
    }
    get innerHTML() { return this._innerHTML; }
    set textContent(v) { htmlWrites.push({ el: this, value: v }); this._text = v; }
    get textContent() { return this._text ?? ""; }
    set title(v) { attrWrites.push({ el: this, value: v }); this._title = v; }
    get title() { return this._title; }
    contains() { return false; }
    querySelector(sel) {
      const m = /^\[data-cell="([^"]+)"\]$/.exec(sel);
      if (m) return this._cells[m[1]] || null;
      return null;
    }
    querySelectorAll(sel) {
      if (sel === "tr[data-key]") return this.children;
      return [];
    }
    _parseRows(html) {
      this.children = [];
      const re = /<tr data-key="([^"]*)">([\s\S]*?)<\/tr>/g;
      let m;
      while ((m = re.exec(html))) {
        const tr = new FakeEl("TR");
        tr.dataset.key = unescapeAttr(m[1]);
        for (const c of CELL_NAMES) {
          if (m[2].includes(`<td data-cell="${c}"`)) {
            const td = new FakeEl("TD");
            td.dataset.cell = c;
            tr._cells[c] = td;
          }
        }
        this.children.push(tr);
      }
    }
  }

  const sandbox = {
    document: { activeElement: null, querySelector: () => null, addEventListener() {} },
    statusKey: lib.statusKey,
    statusLabel: lib.statusLabel,
    entryKey: lib.entryKey,
    console,
  };
  const ctx = vm.createContext(sandbox);
  // freeze the context's own clock so relTime/absTime outputs are stable
  vm.runInContext(`Date.now = () => ${FROZEN_NOW};`, ctx);

  const start = APP.indexOf("const esc =");
  const end = APP.indexOf("function setConn");
  assert.ok(start > 0 && end > start, "app.js structure markers not found");
  vm.runInContext(APP.slice(start, end), ctx, { filename: "app.js[slice]" });
  const api = vm.runInContext(
    "({ esc, setHTML, rowHTML, cellHTML, fieldCells, patchRow, rebuildRows })", ctx);

  const tbody = new FakeEl("TBODY");
  const rows = () => tbody.querySelectorAll("tr[data-key]");
  const rowFor = (e) => rows().find((tr) => tr.dataset.key === lib.entryKey(e));
  const cell = (tr, c) => tr.querySelector(`[data-cell="${c}"]`);
  // Mirrors pages.inventory render()'s tick decision using the REAL diffEntries:
  // patch each surviving row with its changed top-level fields.
  const patchTick = (entries) => {
    const byKey = new Map(entries.map((e) => [lib.entryKey(e), e]));
    for (const tr of rows()) patchRowSafe(tr, byKey.get(tr.dataset.key));
  };
  const patchRowSafe = (tr, e) => api.patchRow(tr, e, lastDiff.changed.get(tr.dataset.key) || []);
  let lastDiff = { changed: new Map() };
  const diffTick = (prev, next) => { lastDiff = lib.diffEntries(prev, next); return lastDiff; };

  return { api, tbody, rows, rowFor, cell, htmlWrites, attrWrites, patchTick, diffTick, FakeEl };
}

const mkEntry = (pid, name, extra = {}) => ({
  projectId: pid, projectPath: "/home/u/" + name, name,
  status: "Running", running: true, launched: true,
  stats: { cpuPercent: 10, memUsage: 2048, memTotal: 8192, lastUsedAt: LAST_USED },
  ...extra,
});

test("harness: unchanged tick -> zero innerHTML writes, zero title writes", () => {
  const h = makeHarness();
  const entries = [mkEntry("p1", "dev"), mkEntry("p2", "prod")];
  h.api.rebuildRows(h.tbody, entries);
  h.htmlWrites.length = 0; h.attrWrites.length = 0;
  const next = entries.map((e) => JSON.parse(JSON.stringify(e)));
  const d = h.diffTick(entries, next);
  assert.equal(d.added.length + d.removed.length + d.changed.size, 0);
  h.patchTick(next);
  assert.equal(h.htmlWrites.length, 0, `expected 0 writes, got ${JSON.stringify(h.htmlWrites.map((w) => w.el.tagName + ":" + (w.el.dataset.cell || "tbody")))}`);
  assert.equal(h.attrWrites.length, 0);
});

test("harness: cpu-only tick writes ONLY the res cell (lastUsed untouched at frozen clock)", () => {
  const h = makeHarness();
  const entries = [mkEntry("p1", "dev"), mkEntry("p2", "prod")];
  h.api.rebuildRows(h.tbody, entries);
  const next = entries.map((e) => JSON.parse(JSON.stringify(e)));
  next[0].stats.cpuPercent = 42;
  const d = h.diffTick(entries, next);
  assert.deepEqual(d.changed.get("p1/dev"), ["stats"]);
  h.htmlWrites.length = 0; h.attrWrites.length = 0;
  h.patchTick(next);
  const tr = h.rowFor(next[0]);
  assert.equal(h.htmlWrites.length, 1, "exactly one cell write expected");
  assert.equal(h.htmlWrites[0].el, h.cell(tr, "res"));
  assert.ok(h.htmlWrites[0].value.includes("42%"), "res cell must show the new cpu value");
  for (const c of ["status", "sdks", "oc", "git", "lastUsed"]) {
    assert.ok(!h.htmlWrites.some((w) => w.el === h.cell(tr, c)), `${c} cell must not be written`);
  }
  assert.ok(!h.htmlWrites.some((w) => w.el === h.tbody), "no full tbody rewrite");
  // stats field also refreshes the lastUsed title attribute (same value here)
  assert.ok(h.attrWrites.every((w) => w.el === h.cell(tr, "lastUsed")));
});

test("harness: row element identity preserved across meter ticks (selection surrogate)", () => {
  const h = makeHarness();
  const entries = [mkEntry("p1", "dev"), mkEntry("p2", "prod")];
  h.api.rebuildRows(h.tbody, entries);
  h.htmlWrites.length = 0; h.attrWrites.length = 0; // initial rebuild write is legitimate
  const before = h.rows().slice();
  assert.equal(before.length, 2);
  let cur = entries;
  for (let tick = 0; tick < 3; tick++) {
    const next = cur.map((e) => JSON.parse(JSON.stringify(e)));
    next[0].stats.cpuPercent = 20 + tick * 7; // meter-only churn
    h.diffTick(cur, next);
    h.patchTick(next);
    const after = h.rows();
    assert.equal(after.length, before.length);
    for (let i = 0; i < before.length; i++) {
      assert.equal(after[i], before[i], `row ${i} object must be reused, not replaced`);
    }
    assert.ok(!h.htmlWrites.some((w) => w.el === h.tbody), "tbody.innerHTML must never be rewritten on a meter tick");
    cur = next;
  }
});

test("harness: status flip patches exactly status+res cells (fieldCells mapping)", () => {
  const h = makeHarness();
  const entries = [mkEntry("p1", "dev")];
  h.api.rebuildRows(h.tbody, entries);
  const next = [JSON.parse(JSON.stringify(entries[0]))];
  next[0].running = false; next[0].status = "Stopped";
  const d = h.diffTick(entries, next);
  assert.deepEqual(d.changed.get("p1/dev").sort(), ["running", "status"]);
  h.htmlWrites.length = 0;
  h.patchTick(next);
  const tr = h.rowFor(next[0]);
  const written = new Set(h.htmlWrites.map((w) => w.el));
  assert.equal(written.size, 2);
  assert.ok(written.has(h.cell(tr, "status")));
  assert.ok(written.has(h.cell(tr, "res"))); // running=false -> meters collapse to "—"
  assert.ok(h.cell(tr, "status").innerHTML.includes("Stopped"));
});

test("harness: hostile name/projectId escaped in rebuilt row, key lookup still patches", () => {
  const h = makeHarness();
  const hostile = mkEntry('p"><script>', '<img src=x onerror=alert(1)>');
  h.api.rebuildRows(h.tbody, [hostile]);
  const html = h.tbody.innerHTML;
  assert.ok(!html.includes("<img"), "raw <img> must not appear");
  assert.ok(!html.includes("<script>"), "raw <script> must not appear");
  assert.ok(html.includes("&lt;img src=x onerror=alert(1)&gt;"));
  assert.ok(html.includes("p&quot;&gt;&lt;script&gt;"));
  // dataset.key is the UNESCAPED key, so the patch path still finds the row
  const tr = h.rowFor(hostile);
  assert.ok(tr, "rebuilt row must be findable by its real key");
  assert.equal(tr.dataset.key, lib.entryKey(hostile));
  const next = [JSON.parse(JSON.stringify(hostile))];
  next[0].stats.cpuPercent = 99;
  h.diffTick([hostile], next);
  h.htmlWrites.length = 0;
  h.patchTick(next);
  assert.equal(h.htmlWrites.length, 1);
  assert.equal(h.htmlWrites[0].el, h.cell(tr, "res"));
  assert.ok(h.htmlWrites[0].value.includes("99%"));
});

test("harness: rebuildRows seeds per-cell caches so the first unchanged tick is write-free", () => {
  const h = makeHarness();
  const entries = [mkEntry("p1", "dev", {
    opencode: { installed: "1.0.0", latest: "1.0.0", upToDate: true },
    git: { ok: true, branch: "main", dirty: false },
    sdks: [{ name: "opencode", channel: "latest/stable" }],
  })];
  h.api.rebuildRows(h.tbody, entries);
  const tr = h.rowFor(entries[0]);
  for (const c of CELL_NAMES) {
    assert.equal(h.cell(tr, c)._html, h.api.cellHTML[c](entries[0]), `${c} cache must be seeded`);
  }
  h.htmlWrites.length = 0;
  h.diffTick(entries, entries.map((e) => JSON.parse(JSON.stringify(e))));
  h.patchTick(entries);
  assert.equal(h.htmlWrites.length, 0);
});
