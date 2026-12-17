// Independent T9 probes (tester). Spec: plan Task T9 + Review Focus 5.
// These cases are written against the spec, not the implementation happy path.
import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { statusKey, statusLabel, backoffDelay } = require("../../internal/server/static/lib.js");

// ---- statusKey: probe-mandated normalization cases ----
test("statusKey: running boolean wins over Ready string", () => {
  assert.equal(statusKey({ running: true, status: "Ready" }), "running");
  assert.equal(statusKey({ running: false, status: "Ready" }), "stopped");
});

test("statusKey: Not launched stays other despite running=false", () => {
  assert.equal(statusKey({ running: false, status: "Not launched" }), "other");
  assert.equal(statusKey({ status: "Not launched" }), "other");
});

test("statusKey: Stopped string maps to stopped", () => {
  assert.equal(statusKey({ status: "Stopped" }), "stopped");
});

test("statusKey: unknown / empty / missing / null entry maps to other", () => {
  assert.equal(statusKey({ status: "Installing" }), "other");
  assert.equal(statusKey({ status: "ready" }), "other"); // case-sensitive fallback
  assert.equal(statusKey({ status: "" }), "other");
  assert.equal(statusKey({}), "other");
  assert.equal(statusKey(null), "other");
  assert.equal(statusKey(undefined), "other");
});

test("statusKey: non-boolean running falls back to status string", () => {
  assert.equal(statusKey({ running: "true", status: "Stopped" }), "stopped");
  assert.equal(statusKey({ running: 1, status: "Running" }), "running");
  assert.equal(statusKey({ running: true }), "running");
  assert.equal(statusKey({ running: false }), "stopped");
});

// ---- statusLabel round-trip ----
test("statusLabel round-trips every key back through statusKey", () => {
  assert.equal(statusLabel("running"), "Running");
  assert.equal(statusLabel("stopped"), "Stopped");
  assert.equal(statusLabel("other"), "Not launched");
  for (const key of ["running", "stopped", "other"]) {
    assert.equal(statusKey({ status: statusLabel(key) }), key, `round-trip ${key}`);
  }
});

// ---- backoffDelay ----
const base = (a) => Math.min(30000, 1000 * Math.pow(2, a));

test("backoffDelay: attempt 0..20 within ±20% of capped base, seeds 0..9", () => {
  for (let a = 0; a <= 20; a++) {
    for (let seed = 0; seed <= 9; seed++) {
      const d = backoffDelay(a, seed);
      const b = base(a);
      assert.ok(d >= 0.8 * b && d <= 1.2 * b,
        `attempt ${a} seed ${seed}: ${d} outside ±20% of ${b}`);
    }
  }
});

test("backoffDelay: base caps at 30000 for attempt >= 5", () => {
  for (let a = 5; a <= 20; a++) {
    for (let seed = 0; seed <= 9; seed++) {
      const d = backoffDelay(a, seed);
      assert.ok(d >= 24000 && d <= 36000, `attempt ${a} seed ${seed}: ${d} not capped`);
    }
  }
  assert.ok(backoffDelay(4, 0) < 24000, "attempt 4 must still be below the cap floor");
});

test("backoffDelay: deterministic for the same seed", () => {
  for (let a = 0; a <= 20; a++) {
    for (let seed = 0; seed <= 9; seed++) {
      assert.equal(backoffDelay(a, seed), backoffDelay(a, seed));
    }
  }
});

test("backoffDelay: negative attempt is clamped to attempt 0", () => {
  // A negative attempt must not shrink the delay below the attempt-0 base;
  // it should clamp to attempt 0 (base 1000), mirroring the upper cap.
  for (const seed of [0, 1, 2, 7, 42, 999999]) {
    for (const a of [-1, -2, -5, -20]) {
      assert.equal(backoffDelay(a, seed), backoffDelay(0, seed),
        `attempt ${a} seed ${seed}: expected clamp to attempt 0 (${backoffDelay(0, seed)}), got ${backoffDelay(a, seed)}`);
    }
  }
});
