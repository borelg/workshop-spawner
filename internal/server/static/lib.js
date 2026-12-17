"use strict";

function statusKey(entry) {
  if (!entry) return "other";
  if (typeof entry.running === "boolean" && entry.status !== "Not launched") {
    return entry.running ? "running" : "stopped";
  }
  if (entry.status === "Running" || entry.status === "Ready") return "running";
  if (entry.status === "Stopped") return "stopped";
  return "other";
}

function statusLabel(key) {
  if (key === "running") return "Running";
  if (key === "stopped") return "Stopped";
  return "Not launched";
}

function backoffDelay(attempt, jitterSeed) {
  const base = Math.min(30000, 1000 * Math.pow(2, Math.max(0, attempt)));
  let t = ((jitterSeed === undefined ? 0 : jitterSeed) >>> 0) + 0x6D2B79F5;
  t = Math.imul(t ^ (t >>> 15), t | 1);
  t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
  const r = ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  return Math.round(base * (0.8 + 0.4 * r));
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { statusKey, statusLabel, backoffDelay };
}
