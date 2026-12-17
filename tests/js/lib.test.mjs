import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { statusKey, statusLabel, backoffDelay, diffEntries, entryKey } = require("../../internal/server/static/lib.js");

test("statusKey maps Ready to running", () => {
  assert.equal(statusKey({ status: "Ready" }), "running");
});

test("statusKey maps Running to running", () => {
  assert.equal(statusKey({ status: "Running" }), "running");
});

test("statusKey maps Stopped to stopped", () => {
  assert.equal(statusKey({ status: "Stopped" }), "stopped");
});

test("statusKey maps unknown status to other", () => {
  assert.equal(statusKey({ status: "Installing" }), "other");
  assert.equal(statusKey({ status: "" }), "other");
  assert.equal(statusKey({}), "other");
});

test("statusKey running boolean takes precedence over status string", () => {
  assert.equal(statusKey({ running: true, status: "Stopped" }), "running");
  assert.equal(statusKey({ running: false, status: "Running" }), "stopped");
  assert.equal(statusKey({ running: true, status: "Ready" }), "running");
});

test("statusKey not-launched entries stay other despite running=false", () => {
  assert.equal(statusKey({ running: false, status: "Not launched" }), "other");
  assert.equal(statusKey({ status: "Not launched" }), "other");
});

test("statusLabel maps keys to display labels", () => {
  assert.equal(statusLabel("running"), "Running");
  assert.equal(statusLabel("stopped"), "Stopped");
  assert.equal(statusLabel("other"), "Not launched");
});

const base = (attempt) => Math.min(30000, 1000 * Math.pow(2, attempt));

test("backoffDelay stays within ±20% of the base delay", () => {
  for (let attempt = 0; attempt <= 8; attempt++) {
    for (const seed of [0, 1, 2, 7, 42, 12345, 999999]) {
      const d = backoffDelay(attempt, seed);
      assert.ok(d >= 0.8 * base(attempt) && d <= 1.2 * base(attempt),
        `attempt ${attempt} seed ${seed}: ${d} outside ±20% of ${base(attempt)}`);
    }
  }
});

test("backoffDelay is monotonic in attempt before the cap", () => {
  for (const seed of [0, 3, 42]) {
    let prev = 0;
    for (let attempt = 0; attempt <= 4; attempt++) {
      const d = backoffDelay(attempt, seed);
      assert.ok(d > prev, `attempt ${attempt} seed ${seed}: ${d} not > ${prev}`);
      prev = d;
    }
  }
});

test("backoffDelay caps the base at 30s", () => {
  for (let attempt = 5; attempt <= 20; attempt++) {
    for (const seed of [0, 1, 42, 999999]) {
      const d = backoffDelay(attempt, seed);
      assert.ok(d >= 24000 && d <= 36000, `attempt ${attempt} seed ${seed}: ${d} outside capped range`);
    }
  }
  assert.ok(backoffDelay(4, 0) < 24000, "attempt 4 must still be below the capped range");
});

test("backoffDelay is deterministic for the same seed", () => {
  for (let attempt = 0; attempt <= 6; attempt++) {
    assert.equal(backoffDelay(attempt, 42), backoffDelay(attempt, 42));
  }
});

test("backoffDelay jitter varies with the seed", () => {
  const values = new Set();
  for (let seed = 0; seed < 10; seed++) values.add(backoffDelay(3, seed));
  assert.ok(values.size > 1, "jitter must differ across seeds");
  assert.notEqual(backoffDelay(2, 1), backoffDelay(2, 2));
});

test("backoffDelay works without a seed argument", () => {
  const d = backoffDelay(0);
  assert.ok(d >= 800 && d <= 1200);
});

test("backoffDelay clamps negative attempts to attempt 0", () => {
  for (const seed of [0, 42, 999999]) {
    assert.equal(backoffDelay(-1, seed), backoffDelay(0, seed));
    assert.equal(backoffDelay(-20, seed), backoffDelay(0, seed));
  }
});

// ---- diffEntries (T10): keyed inventory diffing ----

const entry = (pid, name, extra = {}) => ({
  projectId: pid, name, status: "Stopped", running: false, ...extra,
});

test("entryKey joins projectId and name with a slash", () => {
  assert.equal(entryKey(entry("p1", "dev")), "p1/dev");
  assert.equal(entryKey({ projectId: "p2", name: "a b" }), "p2/a b");
});

test("diffEntries: identical lists report no adds, removes or changes", () => {
  const list = [entry("p1", "dev"), entry("p1", "prod")];
  const d = diffEntries(list, list.map((e) => ({ ...e })));
  assert.deepEqual(d.added, []);
  assert.deepEqual(d.removed, []);
  assert.equal(d.changed.size, 0);
});

test("diffEntries: detects added entries by key", () => {
  const prev = [entry("p1", "dev")];
  const next = [entry("p1", "dev"), entry("p2", "new")];
  const d = diffEntries(prev, next);
  assert.deepEqual(d.added, ["p2/new"]);
  assert.deepEqual(d.removed, []);
  assert.equal(d.changed.size, 0);
});

test("diffEntries: detects removed entries by key", () => {
  const prev = [entry("p1", "dev"), entry("p2", "old")];
  const next = [entry("p1", "dev")];
  const d = diffEntries(prev, next);
  assert.deepEqual(d.added, []);
  assert.deepEqual(d.removed, ["p2/old"]);
  assert.equal(d.changed.size, 0);
});

test("diffEntries: reports changed top-level field names per key", () => {
  const prev = [entry("p1", "dev", { stats: { cpuPercent: 10, memUsage: 5 } })];
  const next = [entry("p1", "dev", { status: "Running", running: true, stats: { cpuPercent: 42, memUsage: 5 } })];
  const d = diffEntries(prev, next);
  assert.deepEqual(d.added, []);
  assert.deepEqual(d.removed, []);
  assert.ok(d.changed instanceof Map);
  assert.deepEqual([...d.changed.keys()], ["p1/dev"]);
  assert.deepEqual(d.changed.get("p1/dev").sort(), ["running", "stats", "status"]);
});

test("diffEntries: nested object changes report the top-level field only", () => {
  const prev = [entry("p1", "dev", {
    opencode: { installed: "1.0.0", upToDate: true },
    git: { ok: true, branch: "main", dirty: false },
    sdks: [{ name: "opencode", channel: "latest/stable" }],
    squad: { installed: false, version: "", outdated: false },
  })];
  const next = [entry("p1", "dev", {
    opencode: { installed: "1.1.0", upToDate: true },
    git: { ok: true, branch: "main", dirty: true },
    sdks: [{ name: "opencode", channel: "latest/stable" }, { name: "go", channel: "" }],
    squad: { installed: true, version: "3", outdated: false },
  })];
  const d = diffEntries(prev, next);
  assert.deepEqual(d.changed.get("p1/dev").sort(), ["git", "opencode", "sdks", "squad"]);
});

test("diffEntries: unchanged fields are not reported", () => {
  const prev = [entry("p1", "dev", { projectPath: "/a", status: "Running", running: true })];
  const next = [entry("p1", "dev", { projectPath: "/a", status: "Stopped", running: false })];
  const d = diffEntries(prev, next);
  assert.deepEqual(d.changed.get("p1/dev").sort(), ["running", "status"]);
});

test("diffEntries: reordering entries reports no changes", () => {
  const a = entry("p1", "a", { status: "Running", running: true });
  const b = entry("p1", "b");
  const c = entry("p2", "c");
  const d = diffEntries([a, b, c], [c, a, b]);
  assert.deepEqual(d.added, []);
  assert.deepEqual(d.removed, []);
  assert.equal(d.changed.size, 0);
});

test("diffEntries: same name in different projects are distinct keys", () => {
  const prev = [entry("p1", "dev")];
  const next = [entry("p2", "dev")];
  const d = diffEntries(prev, next);
  assert.deepEqual(d.added, ["p2/dev"]);
  assert.deepEqual(d.removed, ["p1/dev"]);
  assert.equal(d.changed.size, 0);
});

test("diffEntries: empty and missing lists", () => {
  const empty = diffEntries([], []);
  assert.deepEqual(empty.added, []);
  assert.deepEqual(empty.removed, []);
  assert.equal(empty.changed.size, 0);
  const fromNothing = diffEntries(null, [entry("p1", "dev")]);
  assert.deepEqual(fromNothing.added, ["p1/dev"]);
  const toNothing = diffEntries([entry("p1", "dev")], undefined);
  assert.deepEqual(toNothing.removed, ["p1/dev"]);
});

test("diffEntries: combined add, remove and change in one diff", () => {
  const prev = [entry("p1", "keep"), entry("p1", "gone"), entry("p1", "mutate")];
  const next = [entry("p1", "keep"), entry("p1", "mutate", { status: "Running", running: true }), entry("p1", "fresh")];
  const d = diffEntries(prev, next);
  assert.deepEqual(d.added, ["p1/fresh"]);
  assert.deepEqual(d.removed, ["p1/gone"]);
  assert.deepEqual([...d.changed.keys()], ["p1/mutate"]);
  assert.deepEqual(d.changed.get("p1/mutate").sort(), ["running", "status"]);
});
