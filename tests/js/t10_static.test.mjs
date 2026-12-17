// Independent T10 static pins (tester). Spec: plan Task T10 + Review Focus 5.
// Per the plan's lead ruling, DOM behavior is verified by code review + smoke,
// not browser automation; these pins turn the reviewed invariants into failing
// tests if a future edit regresses them (literal 10s interval, full-tbody
// rewrite, per-tick listeners, unescaped orphan status, unwired onFail,
// missing auth-paused banner). The behavioral side lives in t10_dom_harness.
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");
const CSS = fs.readFileSync(new URL("../../internal/server/static/app.css", import.meta.url), "utf8");

const slice = (from, to) => {
  const a = APP.indexOf(from);
  const b = APP.indexOf(to, a + from.length);
  assert.ok(a >= 0 && b > a, `markers not found: ${from} .. ${to}`);
  return APP.slice(a, b);
};

test("detail poll interval comes from snapshot.refreshInterval with a 2s floor", () => {
  const detail = slice("pages.detail = () => {", "pages.spawn = () => {");
  assert.match(detail, /api\("\/api\/snapshot"\)\s*\.then\(\(snap\) => schedule\(snap\.refreshInterval\)\)/);
  assert.match(detail, /setInterval\(load, Math\.max\(2, secs \|\| 5\) \* 1000\)/);
  assert.match(detail, /\.catch\(\(\) => schedule\(5\)\)/);
});

test("no literal 10000ms setInterval remains anywhere in app.js", () => {
  assert.ok(!/setInterval\([^)]*,\s*10000\s*\)/.test(APP), "hardcoded 10s poll interval found");
});

test("inventory poll interval also honors snapshot.refreshInterval with a 2s floor", () => {
  const inv = slice("pages.inventory = () => {", "pages.detail = () => {");
  assert.match(inv, /Math\.max\(2, snapshot && snapshot\.refreshInterval \? snapshot\.refreshInterval : 5\)/);
  assert.match(inv, /setInterval\(load, secs \* 1000\)/);
});

test("setHTML skips writes on string-equal HTML (section-level render guard)", () => {
  assert.match(APP, /function setHTML\(el, html\) \{\s*if \(el\._lastHTML === html\) return false;/);
  const render = slice("const render = (data) => {", "const loadDevices = async () => {");
  for (const sec of ["#detail-header", "#detail-actions", "#info-section", "#sdks-section"]) {
    assert.ok(render.includes(`setHTML($("${sec}")`), `detail render must setHTML ${sec} through the equality guard`);
  }
  // oc-section is rendered through an aliased element handle
  assert.match(render, /const ocSection = \$\("#oc-section"\);/);
  assert.ok(render.includes("setHTML(ocSection,"), "oc-section must go through setHTML too");
  assert.match(render, /if \(defEl\.textContent !== data\.definition\) defEl\.textContent = data\.definition;/);
});

test("detail render attaches no listeners; handlers are delegated once per page", () => {
  const detail = slice("pages.detail = () => {", "pages.spawn = () => {");
  const render = slice("const render = (data) => {", "const loadDevices = async () => {");
  assert.ok(!render.includes("addEventListener"), "detail render must not add per-tick listeners");
  assert.ok(!render.includes(".onclick"), "detail render must not assign per-tick onclick");
  for (const host of ["#devices-section", "#detail-actions", "#oc-section"]) {
    assert.ok(detail.includes(`$("${host}").addEventListener("click"`), `delegated click handler on ${host}`);
  }
  // delegation targets data attributes that survive innerHTML replacement
  assert.match(detail, /e\.target\.closest\("\[data-action\]"\)/);
  assert.match(detail, /e\.target\.closest\("\[data-attach\]"\)/);
});

test("inventory rebuilds rows only on add/remove/reorder/path change; else per-cell patch", () => {
  const inv = slice("pages.inventory = () => {", "pages.detail = () => {");
  assert.match(inv, /const diff = diffEntries\(renderedEntries, entries\);/);
  assert.match(inv, /const orderChanged = entries\.map\(entryKey\)\.join\("\\u0000"\) !== renderedEntries\.map\(entryKey\)\.join\("\\u0000"\);/);
  assert.match(inv, /if \(diff\.added\.length \|\| diff\.removed\.length \|\| orderChanged \|\| pathChanged\) \{\s*rebuildRows\(tbody, entries\);\s*\} else \{/);
  const elseBranch = inv.slice(inv.indexOf("} else {", inv.indexOf("if (diff.added.length")));
  assert.match(elseBranch, /patchRow\(tr, e, diff\.changed\.get\(tr\.dataset\.key\) \|\| \[\]\)/);
  // rebuildRows is never called outside the structural-change branch
  assert.equal(inv.split("rebuildRows(tbody, entries)").length - 1, 1);
});

test("orphan raw status badge is escaped (Review Focus 5: odd status strings)", () => {
  assert.ok(APP.includes('<span class="badge ${statusKey(o)}">${esc(o.status)}</span>'),
    "orphan badge must render esc(o.status), never the raw API string");
});

test("renderChangePanel wires onFail so a 404 change reloads the detail page", () => {
  const panel = slice("function renderChangePanel(", "const pages = {};");
  assert.match(panel, /\}, 1500, \(err\) => \{ if \(onDone\) onDone\(\{ status: "error", error: err\.message \}\); \}\);/);
  const poll = slice("function startPanelPoll(", "function renderJobPanel(");
  assert.match(poll, /if \(err\.status === 404\) \{\s*showPollError\(panel, err\.message\);\s*if \(onFail\) onFail\(err\);\s*return;/);
  const detail = slice("pages.detail = () => {", "pages.spawn = () => {");
  assert.ok(detail.includes('renderChangePanel($("#change-panel"), changeId, load)'),
    "detail must pass load as onDone so onFail triggers a reload");
});

test("auth-paused banner is shown on 401 and cleared when polling resumes", () => {
  assert.match(APP, /pauseBanner\.className = "banner warn auth-paused";/);
  assert.match(APP, /\$\("#main"\)\.prepend\(pauseBanner\);/);
  assert.match(APP, /function clearAuthPaused\(\) \{\s*if \(pauseBanner\) \{ pauseBanner\.remove\(\); pauseBanner = null; \}\s*\}/);
  const apiFn = slice("async function api(", "function dismissToast(");
  assert.match(apiFn, /if \(rsp\.status === 401\) \{\s*authPaused = true;/);
  assert.match(apiFn, /showAuthPaused\(\);/);
  assert.match(apiFn, /authPaused = false;\s*clearAuthPaused\(\);/);
  assert.ok(CSS.includes(".banner.auth-paused"), "banner must have styling");
});
