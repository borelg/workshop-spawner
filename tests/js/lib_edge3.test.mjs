// Independent T10 probes (tester). Spec: plan Task T10 + Review Focus 5.
// Pins diffEntries/entryKey contract as read from internal/server/static/lib.js:
// keys are projectId + "/" + name (the wire field for the spec's "pid" is
// "projectId", see internal/inventory/inventory.go Entry.ProjectID), and
// `changed` is a Map key -> array of TOP-LEVEL field names (cpu lives inside
// `stats`, so a cpu-only tick reports ["stats"], not ["cpu"]).
import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { diffEntries, entryKey } = require("../../internal/server/static/lib.js");

const entry = (pid, name, extra = {}) => ({
  projectId: pid, name, status: "Stopped", running: false, ...extra,
});
const clone = (list) => list.map((e) => JSON.parse(JSON.stringify(e)));

test("diffEntries: identical arrays (deep copies and same refs) report nothing", () => {
  const list = [
    entry("p1", "dev", { stats: { cpuPercent: 12.5, memUsage: 1024, lastUsedAt: "2026-12-17T12:00:00Z" } }),
    entry("p2", "prod", { opencode: { installed: "1.2.3", upToDate: true } }),
  ];
  for (const next of [clone(list), list]) {
    const d = diffEntries(list, next);
    assert.deepEqual(d.added, []);
    assert.deepEqual(d.removed, []);
    assert.ok(d.changed instanceof Map);
    assert.equal(d.changed.size, 0);
  }
});

test("diffEntries: cpu-only change reports the actual top-level field [\"stats\"]", () => {
  // lib.js diffs top-level fields via JSON.stringify; cpuPercent is nested in
  // stats. app.js fieldCells maps stats -> ["res","lastUsed"] cells.
  const prev = [entry("p1", "dev", { stats: { cpuPercent: 10, memUsage: 5, lastUsedAt: "2026-12-17T12:00:00Z" } })];
  const next = clone(prev);
  next[0].stats.cpuPercent = 42;
  const d = diffEntries(prev, next);
  assert.deepEqual(d.added, []);
  assert.deepEqual(d.removed, []);
  assert.deepEqual([...d.changed.keys()], ["p1/dev"]);
  assert.deepEqual(d.changed.get("p1/dev"), ["stats"]);
});

test("diffEntries: stats disappearing (workshop stopped) reports [\"stats\"]", () => {
  const prev = [entry("p1", "dev", { running: true, status: "Running", stats: { cpuPercent: 10, memUsage: 5 } })];
  const next = [entry("p1", "dev")]; // Go omits nil stats (omitempty)
  const d = diffEntries(prev, next);
  assert.deepEqual(d.changed.get("p1/dev").sort(), ["running", "stats", "status"]);
});

test("diffEntries: add + remove + reorder combo; reorder alone is not a field change", () => {
  const a = entry("p1", "a", { stats: { cpuPercent: 1 } });
  const b = entry("p1", "b");
  const c = entry("p2", "c");
  const dNew = entry("p3", "d");
  // b removed, d added, survivors reordered c,a with untouched data
  const d = diffEntries([a, b, c], [c, a, dNew]);
  assert.deepEqual(d.added, ["p3/d"]);
  assert.deepEqual(d.removed, ["p1/b"]);
  assert.equal(d.changed.size, 0);
  // same combo but a survivor also mutates: only that key is changed
  const a2 = { ...a, status: "Running", running: true };
  const d2 = diffEntries([a, b, c], [c, a2, dNew]);
  assert.deepEqual(d2.added, ["p3/d"]);
  assert.deepEqual(d2.removed, ["p1/b"]);
  assert.deepEqual([...d2.changed.keys()], ["p1/a"]);
  assert.deepEqual(d2.changed.get("p1/a").sort(), ["running", "status"]);
});

test("diffEntries: same projectId with different names are distinct keys", () => {
  const prev = [entry("p1", "dev"), entry("p1", "prod")];
  const next = clone(prev);
  const d = diffEntries(prev, next);
  assert.equal(entryKey(prev[0]), "p1/dev");
  assert.equal(entryKey(prev[1]), "p1/prod");
  assert.notEqual(entryKey(prev[0]), entryKey(prev[1]));
  assert.deepEqual(d.added, []);
  assert.deepEqual(d.removed, []);
  assert.equal(d.changed.size, 0);
  // mutating one must not mark the other changed
  next[1].status = "Running";
  next[1].running = true;
  const d2 = diffEntries(prev, next);
  assert.deepEqual([...d2.changed.keys()], ["p1/prod"]);
});

test("entryKey: missing projectId has NO name fallback — keys as \"undefined/<name>\" (documented)", () => {
  // Actual lib.js behavior: entryKey = entry.projectId + "/" + entry.name.
  // The Go API always serializes projectId (Entry.ProjectID, no omitempty),
  // so this shape is unreachable from /api/snapshot; pinned so a future
  // fallback (or crash) is a deliberate, noticed change.
  assert.equal(entryKey({ name: "x" }), "undefined/x");
  const d = diffEntries([{ name: "x" }], [{ name: "x", status: "Running" }]);
  assert.deepEqual([...d.changed.keys()], ["undefined/x"]);
  assert.deepEqual(d.changed.get("undefined/x"), ["status"]);
  // two pid-less entries with the same name collide on one key (last wins)
  const d2 = diffEntries([], [{ name: "x" }, { name: "x", status: "Running" }]);
  assert.deepEqual(d2.added, ["undefined/x"]);
});

test("diffEntries: null/undefined lists are tolerated as empty", () => {
  for (const [p, n] of [[null, null], [undefined, undefined], [null, []], [[], undefined]]) {
    const d = diffEntries(p, n);
    assert.deepEqual(d.added, []);
    assert.deepEqual(d.removed, []);
    assert.equal(d.changed.size, 0);
  }
  assert.deepEqual(diffEntries(null, [entry("p1", "dev")]).added, ["p1/dev"]);
  assert.deepEqual(diffEntries([entry("p1", "dev")], null).removed, ["p1/dev"]);
});

test("diffEntries: null ELEMENTS throw TypeError (documented; API entries are Go value structs, never null)", () => {
  assert.throws(() => diffEntries([null], []), TypeError);
  assert.throws(() => diffEntries([], [undefined]), TypeError);
});
