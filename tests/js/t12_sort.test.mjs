// T12 sort behavior (implementer). Spec: plan Task T12 — sortable inventory
// columns name/status/lastUsed. sortEntries is pure logic in lib.js so node
// can test ordering, grouping, missing-data handling and non-mutation.
import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const lib = require("../../internal/server/static/lib.js");

const mk = (name, extra = {}) => ({
  projectId: "p1", name, status: "Running", running: true, ...extra,
});
const used = (iso) => ({ stats: { lastUsedAt: iso } });

test("sortEntries: no key preserves server order and returns a copy", () => {
  const entries = [mk("b"), mk("a"), mk("c")];
  const out = lib.sortEntries(entries, null, "asc");
  assert.deepEqual(out.map((e) => e.name), ["b", "a", "c"]);
  assert.notEqual(out, entries);
});

test("sortEntries: name asc/desc", () => {
  const entries = [mk("beta"), mk("alpha"), mk("gamma")];
  assert.deepEqual(lib.sortEntries(entries, "name", "asc").map((e) => e.name),
    ["alpha", "beta", "gamma"]);
  assert.deepEqual(lib.sortEntries(entries, "name", "desc").map((e) => e.name),
    ["gamma", "beta", "alpha"]);
});

test("sortEntries: status groups running/stopped/other; Ready counts as running", () => {
  const entries = [
    mk("idle", { status: "Not launched", running: false }),
    mk("stopped", { status: "Stopped", running: false }),
    mk("ready", { status: "Ready", running: true }),
    { projectId: "p1", name: "odd", status: "Weird" },
  ];
  assert.deepEqual(lib.sortEntries(entries, "status", "asc").map((e) => e.name),
    ["ready", "stopped", "idle", "odd"]);
  assert.deepEqual(lib.sortEntries(entries, "status", "desc").map((e) => e.name),
    ["idle", "odd", "stopped", "ready"]);
});

test("sortEntries: lastUsed asc puts oldest first; missing/zero stats sort as oldest", () => {
  const entries = [
    mk("new", used("2026-12-17T11:00:00Z")),
    mk("none"),
    mk("old", used("2026-12-16T11:00:00Z")),
    mk("zero", used("0001-01-01T00:00:00Z")),
  ];
  const asc = lib.sortEntries(entries, "lastUsed", "asc").map((e) => e.name);
  assert.equal(asc[2], "old");
  assert.equal(asc[3], "new");
  assert.deepEqual(asc.slice(0, 2).sort(), ["none", "zero"]);
  const desc = lib.sortEntries(entries, "lastUsed", "desc").map((e) => e.name);
  assert.equal(desc[0], "new");
  assert.equal(desc[1], "old");
});

test("sortEntries: invalid lastUsed date sorts as oldest, never NaN-poisons order", () => {
  const entries = [mk("bad", used("not-a-date")), mk("new", used("2026-12-17T11:00:00Z"))];
  assert.deepEqual(lib.sortEntries(entries, "lastUsed", "asc").map((e) => e.name), ["bad", "new"]);
});

test("sortEntries: ties break by name ascending regardless of direction", () => {
  const entries = [mk("zulu", { status: "Stopped", running: false }), mk("alpha", { status: "Stopped", running: false })];
  assert.deepEqual(lib.sortEntries(entries, "status", "asc").map((e) => e.name), ["alpha", "zulu"]);
  assert.deepEqual(lib.sortEntries(entries, "status", "desc").map((e) => e.name), ["alpha", "zulu"]);
});

test("sortEntries: does not mutate the input array", () => {
  const entries = [mk("b"), mk("a")];
  lib.sortEntries(entries, "name", "desc");
  assert.deepEqual(entries.map((e) => e.name), ["b", "a"]);
});
