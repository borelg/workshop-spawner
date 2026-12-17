// T12 static pins (implementer). Spec: plan Task T12 + Review Focus 5 —
// sortable columns, selection-scoped bulk actions, orphan cleanup, no empty
// bordered strip. Per the lead ruling, DOM behavior is verified by code
// review + smoke, not browser automation; these pins turn the reviewed
// invariants into failing tests if a future edit regresses them (unescaped
// names, selection wiped per tick, bulk always global, orphan remove without
// typed confirm, hidden table leaving the wrapper border).
import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const APP = fs.readFileSync(new URL("../../internal/server/static/app.js", import.meta.url), "utf8");
const CSS = fs.readFileSync(new URL("../../internal/server/static/app.css", import.meta.url), "utf8");
const INV = fs.readFileSync(new URL("../../internal/server/templates/inventory.html", import.meta.url), "utf8");

const slice = (from, to) => {
  const a = APP.indexOf(from);
  const b = APP.indexOf(to, a + from.length);
  assert.ok(a >= 0 && b > a, `markers not found: ${from} .. ${to}`);
  return APP.slice(a, b);
};
const inv = () => slice("pages.inventory = () => {", "pages.detail = () => {");

test("template: select-all checkbox and sortable name/status/lastUsed headers with aria-sort", () => {
  assert.match(INV, /<th class="select-cell"><input type="checkbox" id="select-all" aria-label="Select all visible workshops"><\/th>/);
  for (const key of ["name", "status", "lastUsed"]) {
    assert.ok(INV.includes(`<th data-sort="${key}" aria-sort="none">`), `th[data-sort=${key}] with aria-sort="none"`);
    assert.match(INV, new RegExp(`<button type="button" class="sort-btn" data-sort-key="${key}">`));
  }
  assert.match(INV, /<span class="sort-ind" aria-hidden="true"><\/span>/);
});

test("sort: delegated thead click toggles asc/desc, new column starts asc, re-renders", () => {
  const page = inv();
  assert.ok(page.includes('$("#workshops thead").addEventListener("click"'), "sort handler delegated once on thead");
  assert.match(page, /e\.target\.closest\("\[data-sort-key\]"\)/);
  assert.match(page, /if \(sortKey === key\) \{\s*sortDir = sortDir === "asc" \? "desc" : "asc";\s*\} else \{\s*sortKey = key;\s*sortDir = "asc";\s*\}/);
  const handler = page.slice(page.indexOf('$("#workshops thead").addEventListener("click"'));
  assert.match(handler.slice(0, handler.indexOf("});")), /render\(\);/);
});

test("sort: entries pass through sortEntries; aria-sort + indicator reflect state", () => {
  const page = inv();
  assert.match(page, /const entries = sortEntries\(filtered, sortKey, sortDir\);/);
  assert.match(page, /updateSortHeaders\(sortKey, sortDir\);/);
  const fn = slice("function updateSortHeaders(", "const cellHTML = {");
  assert.match(fn, /th\.setAttribute\("aria-sort", active \? \(sortDir === "asc" \? "ascending" : "descending"\) : "none"\)/);
  assert.match(fn, /ind\.textContent = active \? \(sortDir === "asc" \? "▲" : "▼"\) : ""/);
});

test("selection: row checkboxes keyed by entryKey, escaped, accessible label", () => {
  const row = slice("function rowHTML(e)", "const cellHTML = {");
  assert.ok(row.includes('<td class="select-cell"><input type="checkbox" data-select="${esc(entryKey(e))}" aria-label="Select ${esc(e.name)}"></td>'),
    "row checkbox must be keyed by esc(entryKey(e)) with an aria-label");
  assert.ok(!row.includes('data-cell="select"'), "select cell must stay outside the per-cell patch map");
  const page = inv();
  assert.ok(page.includes("const selected = new Set();"), "selection is a Set of entry keys");
  const apply = slice("function applySelection(", "function updateSelectAll(");
  assert.match(apply, /cb\.checked = selected\.has\(cb\.dataset\.select\)/);
  assert.match(page, /applySelection\(tbody, selected\);/);
  // focus on a checkbox survives keyed rebuilds
  const fk = slice("function focusKey(", "function setHTML(");
  assert.ok(fk.includes('"data-select"'), "focusKey must know data-select");
});

test("selection: survives ticks; cleared only by explicit user action, never wholesale on render", () => {
  const page = inv();
  assert.ok(!page.includes("selected.clear()"), "render/filter must not wipe the selection");
  // stale keys are pruned only when the inventory is trustworthy
  assert.match(page, /if \(!snapshot\.daemonError\) \{[\s\S]*?selected\.delete\(key\);/);
  const change = page.slice(page.indexOf('$("#workshops tbody").addEventListener("change"'));
  const handler = change.slice(0, change.indexOf("});"));
  assert.match(handler, /e\.target\.closest\("input\[data-select\]"\)/);
  assert.match(handler, /if \(cb\.checked\) selected\.add\(cb\.dataset\.select\);/);
  assert.match(handler, /else selected\.delete\(cb\.dataset\.select\);/);
  // per-cell patching never touches the checkbox: cellHTML has no select entry
  const cells = slice("const cellHTML = {", "const fieldCells = {");
  assert.ok(!cells.includes("select"), "patch map must not include the select cell");
});

test("select-all respects the current filter and drives checked/indeterminate state", () => {
  const page = inv();
  const change = page.slice(page.indexOf('$("#select-all").addEventListener("change"'));
  const handler = change.slice(0, change.indexOf("});"));
  assert.match(handler, /for \(const e of renderedEntries\) \{/);
  assert.match(handler, /if \(on\) selected\.add\(entryKey\(e\)\);/);
  assert.match(handler, /else selected\.delete\(entryKey\(e\)\);/);
  const fn = slice("function updateSelectAll(", "function updateBulkLabels(");
  assert.match(fn, /box\.checked = keys\.length > 0 && n === keys\.length;/);
  assert.match(fn, /box\.indeterminate = n > 0 && n < keys\.length;/);
  assert.match(page, /updateSelectAll\(entries, selected\);/);
});

test("bulk: labels and request body reflect selection scope (selected (n) vs all)", () => {
  const labels = slice("function updateBulkLabels(", "function updateSortHeaders(");
  for (const [id, all, sel] of [
    ["#btn-apply-all", "Apply config to all", "Apply config to selected (${n})"],
    ["#btn-upgrade-all", "Update all opencode", "Update opencode on selected (${n})"],
    ["#btn-squad-all", "Install squad on all", "Install squad on selected (${n})"],
  ]) {
    assert.ok(labels.includes(`"${id}"`), `label wiring for ${id}`);
    assert.ok(labels.includes(`"${all}"`), `all-scope label for ${id}`);
    assert.ok(labels.includes("`" + sel + "`"), `selected-scope label for ${id}`);
  }
  assert.ok(labels.includes("el.textContent = n ? sel : all;"), "labels written via textContent");
  const page = inv();
  assert.match(page, /const bulkScope = \(\) => \(\{ n: selected\.size, keys: new Set\(selected\) \}\);/,
    "scope (count + key snapshot) must be captured at click");
  const body = page.slice(page.indexOf("const bulkBody = (scope) => {"));
  const fn = body.slice(0, body.indexOf("\n  };"));
  assert.match(fn, /if \(!scope\.n\) return \{ all: true \};/);
  assert.match(fn, /\(\(snapshot && snapshot\.entries\) \|\| \[\]\)/, "bulk body must survive a click before the first load");
  assert.match(fn, /\.filter\(\(e\) => scope\.keys\.has\(entryKey\(e\)\)\)/);
  assert.match(fn, /\.map\(\(e\) => \(\{ projectId: e\.projectId, name: e\.name \}\)\)/);
  assert.match(fn, /return targets\.length \? \{ targets \} : null;/,
    "empty resolution of a non-empty selection must abort, never escalate to all");
  const run = page.slice(page.indexOf("const runBulk = async (btn, endpoint, modal, scope) => {"));
  const runFn = run.slice(0, run.indexOf("\n  };"));
  assert.match(runFn, /const body = bulkBody\(scope\);/);
  assert.match(runFn, /if \(!body\) \{ toast\("selection no longer exists", "error"\); return; \}/);
  assert.equal(page.split("const scope = bulkScope();").length - 1, 3, "every bulk handler captures scope at click");
  for (const id of ["#btn-apply-all", "#btn-upgrade-all", "#btn-squad-all"]) {
    assert.ok(page.includes(`$(id).onclick`) || page.includes(`$("${id}").onclick`), `handler for ${id}`);
  }
  assert.equal(page.split("JSON.stringify(body)").length - 1, 1, "one shared bulk body builder");
  assert.ok(INV.includes('id="btn-squad-all"'), "inventory toolbar carries the squad bulk button");
  assert.match(page, /updateBulkLabels\(selected\);/);
});

test("orphan remove: escaped name, typed-name modal reused, exact confirm POST, in-flight guard", () => {
  const page = inv();
  assert.ok(page.includes('data-remove-orphan="${esc(o.instance)}"'), "orphan button name must be escaped");
  assert.ok(page.includes("removingOrphans.has(o.instance)"), "orphan button disabled while in flight");
  const click = page.slice(page.indexOf('$("#orphans").addEventListener("click"'));
  const handler = click.slice(0, click.indexOf("\n  });"));
  assert.match(handler, /e\.target\.closest\("\[data-remove-orphan\]"\)/);
  assert.match(handler, /if \(removingOrphans\.has\(name\)\) return;/);
  assert.match(handler, /input: \{ label: "Instance name", placeholder: "type the name to confirm…", expected: name \}/);
  assert.match(handler, /if \(typed !== name\) return;/);
  assert.match(handler, /api\(`\/api\/orphans\/\$\{encodeURIComponent\(name\)\}\/remove`, \{ method: "POST", body: JSON\.stringify\(\{ confirm: name \}\) \}\)/);
  assert.match(handler, /snapshot = await api\("\/api\/refresh", \{ method: "POST", body: "\{\}" \}\);/,
    "remove must force a refresh so the deleted orphan disappears immediately");
  assert.match(handler, /finally \{ removingOrphans\.delete\(name\);/);
  // the orphan raw status badge stays escaped (T10 pin, must not regress)
  assert.ok(page.includes('<span class="badge ${statusKey(o)}">${esc(o.status)}</span>'));
});

test("empty result hides the bordered wrapper, not just the table", () => {
  assert.match(INV, /<div class="table-wrap" id="workshops-wrap">/);
  const page = inv();
  assert.ok(page.includes('$("#workshops-wrap").classList.toggle("hidden", entries.length === 0);'),
    "wrapper border must hide with the empty table");
  assert.ok(!page.includes('$("#workshops").classList.toggle("hidden"'), "old table-only hide must be gone");
  assert.ok(INV.includes('colspan="9"'), "skeleton colspan covers the selection column");
  assert.ok(page.includes('colspan="9"'), "load-error row colspan covers the selection column");
});

test("css: sort buttons, selection column and orphan rows styled with current tokens", () => {
  for (const sel of [".sort-btn", ".sort-ind", "th.select-cell", "#orphans li"]) {
    assert.ok(CSS.includes(sel), `missing style for ${sel}`);
  }
  const sortBtn = CSS.slice(CSS.indexOf(".sort-btn {"), CSS.indexOf(".sort-ind"));
  assert.ok(sortBtn.includes("background: none"), "sort header button must be quiet chrome");
  assert.ok(CSS.includes('th[aria-sort="ascending"] .sort-btn'), "active sort header highlighted");
});
