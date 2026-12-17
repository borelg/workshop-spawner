import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { statusKey, statusLabel, backoffDelay } = require("../../internal/server/static/lib.js");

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
