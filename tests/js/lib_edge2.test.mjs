// T9 round-1 re-verification probes (tester). Pins the backoff contract as
// read from internal/server/static/lib.js: base = min(30000, 1000 * 2^max(0,attempt)),
// jitter applied AFTER capping: round(base * (0.8 + 0.4*r)), r in [0,1).
import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { backoffDelay } = require("../../internal/server/static/lib.js");

test("backoffDelay: attempt -5 clamps to attempt 0 for seeds 0..4", () => {
  for (let seed = 0; seed <= 4; seed++) {
    assert.equal(backoffDelay(-5, seed), backoffDelay(0, seed),
      `seed ${seed}: -5 (${backoffDelay(-5, seed)}) != 0 (${backoffDelay(0, seed)})`);
    // Without the clamp, base would be 1000*2^-5 = 31.25 -> delay ~25..37.
    assert.ok(backoffDelay(-5, seed) >= 800 && backoffDelay(-5, seed) <= 1200,
      `seed ${seed}: clamped delay ${backoffDelay(-5, seed)} outside attempt-0 range`);
  }
});

test("backoffDelay: attempt 0 base within [800, 1200] for seeds 0..4 and no seed", () => {
  for (let seed = 0; seed <= 4; seed++) {
    const d = backoffDelay(0, seed);
    assert.ok(d >= 800 && d <= 1200, `seed ${seed}: ${d} outside [800,1200]`);
  }
  const d = backoffDelay(0);
  assert.ok(d >= 800 && d <= 1200, `no seed: ${d} outside [800,1200]`);
});

test("backoffDelay: attempt 30 uses capped base 30000 with jitter applied after cap", () => {
  // Actual contract (lib.js:20-25): jitter multiplies the CAPPED base, so the
  // result is NOT exactly 30000; it must equal any other capped attempt (>=5)
  // for the same seed and stay within 30000 * [0.8, 1.2].
  for (let seed = 0; seed <= 4; seed++) {
    const d30 = backoffDelay(30, seed);
    assert.equal(d30, backoffDelay(5, seed), `seed ${seed}: attempt 30 != attempt 5`);
    assert.equal(d30, backoffDelay(20, seed), `seed ${seed}: attempt 30 != attempt 20`);
    assert.ok(d30 >= 24000 && d30 <= 36000, `seed ${seed}: ${d30} outside capped ±20%`);
    assert.equal(d30, backoffDelay(30, seed), `seed ${seed}: not deterministic`);
  }
  assert.equal(backoffDelay(30), backoffDelay(5), "no-seed attempt 30 != attempt 5");
  // Jitter must still vary across seeds at the cap (not a constant 30000).
  const values = new Set();
  for (let seed = 0; seed <= 9; seed++) values.add(backoffDelay(30, seed));
  assert.ok(values.size > 1, "capped delay must vary with seed");
});
