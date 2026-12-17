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

function entryKey(entry) {
  return entry.projectId + "/" + entry.name;
}

function diffEntries(prev, next) {
  const prevMap = new Map((prev || []).map((e) => [entryKey(e), e]));
  const nextMap = new Map((next || []).map((e) => [entryKey(e), e]));
  const added = [];
  const removed = [];
  const changed = new Map();
  for (const [key, e] of nextMap) {
    const p = prevMap.get(key);
    if (!p) { added.push(key); continue; }
    const fields = [];
    for (const f of new Set([...Object.keys(p), ...Object.keys(e)])) {
      if (JSON.stringify(p[f]) !== JSON.stringify(e[f])) fields.push(f);
    }
    if (fields.length) changed.set(key, fields);
  }
  for (const key of prevMap.keys()) {
    if (!nextMap.has(key)) removed.push(key);
  }
  return { added, removed, changed };
}

function sortEntries(entries, key, dir) {
  const list = (entries || []).slice();
  if (!key) return list;
  const rank = { running: 0, stopped: 1, other: 2 };
  const val = (e) => {
    if (key === "name") return e.name || "";
    if (key === "status") return rank[statusKey(e)];
    const iso = e.stats && e.stats.lastUsedAt;
    const t = iso && !iso.startsWith("0001-") ? Date.parse(iso) : 0;
    return Number.isNaN(t) ? 0 : t;
  };
  const mul = dir === "desc" ? -1 : 1;
  list.sort((a, b) => {
    const va = val(a), vb = val(b);
    const c = va < vb ? -1 : va > vb ? 1 : 0;
    if (c !== 0) return c * mul;
    return (a.name || "").localeCompare(b.name || "");
  });
  return list;
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { statusKey, statusLabel, backoffDelay, entryKey, diffEntries, sortEntries };
}
