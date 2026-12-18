"use strict";

const $ = (sel) => document.querySelector(sel);
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({
  "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"
}[c]));

function focusKey(el) {
  if (el.id) return "#" + CSS.escape(el.id);
  for (const attr of ["data-action", "data-terminal", "data-copy", "data-add", "data-rm",
    "data-chan", "data-attach", "data-detach", "data-safe", "data-cancel-job", "data-select"]) {
    if (el.hasAttribute(attr)) return `[${attr}="${CSS.escape(el.getAttribute(attr))}"]`;
  }
  if (el.tagName === "A" && el.getAttribute("href")) return `a[href="${CSS.escape(el.getAttribute("href"))}"]`;
  return null;
}

function setHTML(el, html) {
  if (el._lastHTML === html) return false;
  const active = document.activeElement;
  const key = active && el.contains(active) ? focusKey(active) : null;
  el.innerHTML = html;
  el._lastHTML = html;
  if (key) {
    const next = el.querySelector(key);
    if (next) next.focus({ preventScroll: true });
  }
  return true;
}

function csrf() {
  const m = document.querySelector('meta[name="csrf-token"]');
  return m ? m.content : "";
}

let authPaused = false;

async function api(path, opts = {}) {
  const headers = { "X-CSRF-Token": csrf(), ...(opts.headers || {}) };
  if (opts.body !== undefined) headers["Content-Type"] = "application/json";
  const token = localStorage.getItem("ws_token");
  if (token) headers["Authorization"] = "Bearer " + token;
  const rsp = await fetch(path, { ...opts, headers });
  if (rsp.status === 401) {
    authPaused = true;
    const t = await askToken();
    if (t) { localStorage.setItem("ws_token", t); location.reload(); }
    showAuthPaused();
    const err = new Error("authentication required");
    err.status = 401;
    throw err;
  }
  let data = {};
  try { data = await rsp.json(); } catch { /* non-JSON */ }
  if (!rsp.ok || data.ok === false) {
    if (rsp.status === 403 && data.error === "missing or invalid CSRF token" &&
        !sessionStorage.getItem("ws_csrf_reloaded")) {
      sessionStorage.setItem("ws_csrf_reloaded", "1");
      location.reload();
    }
    const err = new Error(data.error || rsp.statusText);
    err.status = rsp.status;
    err.data = data;
    throw err;
  }
  if ((opts.method || "GET") !== "GET") sessionStorage.removeItem("ws_csrf_reloaded");
  authPaused = false;
  clearAuthPaused();
  return data;
}

function dismissToast(el) {
  if (!el || !el.isConnected || el.classList.contains("out")) return;
  el.classList.add("out");
  setTimeout(() => el.remove(), 200);
}

function toast(msg, kind = "ok", action = null) {
  const wrap = $("#toasts");
  const el = document.createElement("div");
  el.className = "toast " + kind;
  if (kind === "error") el.setAttribute("role", "alert");
  const span = document.createElement("span");
  span.textContent = msg;
  el.appendChild(span);
  if (action) {
    const act = document.createElement("button");
    act.type = "button";
    act.className = "toast-action";
    act.textContent = action.label;
    act.onclick = () => { action.fn(); dismissToast(el); };
    el.appendChild(act);
  }
  const close = document.createElement("button");
  close.type = "button";
  close.className = "toast-close";
  close.setAttribute("aria-label", "Dismiss notification");
  close.textContent = "×";
  close.onclick = () => dismissToast(el);
  el.appendChild(close);
  wrap.appendChild(el);
  while (wrap.children.length > 4) dismissToast(wrap.firstElementChild);
  if (kind !== "error") setTimeout(() => dismissToast(el), 5000);
}

let modalOpen = false;

// Background is inert while a dialog is open so focus and AT stay inside it.
function setBackgroundInert(on) {
  for (const sel of ["header", "#main"]) {
    const el = document.querySelector(sel);
    if (el) el.inert = on;
  }
}

function openModal(opts) {
  if (modalOpen) return Promise.resolve(opts.input ? null : false);
  if (jobsPanelOpen) closeJobsPanel();
  modalOpen = true;
  return new Promise((resolve) => {
    const backdrop = $("#modal-backdrop");
    const inputWrap = $("#modal-input-wrap");
    const inputEl = $("#modal-input");
    const confirmBtn = $("#modal-confirm");
    const cancelBtn = $("#modal-cancel");
    const prevFocus = document.activeElement;
    const inp = opts.input || null;

    $("#modal-title").textContent = opts.title || "";
    $("#modal-body").textContent = opts.message || "";
    confirmBtn.textContent = opts.confirmLabel || "Confirm";
    cancelBtn.textContent = opts.cancelLabel || "Cancel";
    confirmBtn.classList.toggle("danger", !!opts.danger);
    confirmBtn.classList.toggle("primary", !opts.danger);
    inputWrap.classList.toggle("hidden", !inp);
    if (inp) {
      $("#modal-input-label").textContent = inp.label || "";
      inputEl.type = inp.type || "text";
      inputEl.placeholder = inp.placeholder || "";
      inputEl.value = "";
      confirmBtn.disabled = !!inp.expected;
    } else confirmBtn.disabled = false;

    const close = (result) => {
      backdrop.classList.add("hidden");
      document.body.classList.remove("modal-open");
      setBackgroundInert(false);
      document.removeEventListener("keydown", onKey, true);
      backdrop.removeEventListener("click", onBackdrop);
      confirmBtn.onclick = null;
      cancelBtn.onclick = null;
      inputEl.oninput = null;
      modalOpen = false;
      if (prevFocus && prevFocus.isConnected) prevFocus.focus({ preventScroll: true });
      resolve(result);
    };
    const doConfirm = () => close(inp ? inputEl.value : true);
    const doCancel = () => close(inp ? null : false);
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); doCancel(); }
      else if (e.key === "Enter" && document.activeElement === inputEl) {
        e.preventDefault();
        if (!confirmBtn.disabled) doConfirm();
      } else if (e.key === "Tab") {
        const f = Array.from(backdrop.querySelectorAll("button, input"))
          .filter((el) => !el.disabled && el.offsetParent !== null);
        if (!f.length) return;
        const first = f[0], last = f[f.length - 1];
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
      }
    };
    const onBackdrop = (e) => { if (e.target === backdrop) doCancel(); };
    if (inp && inp.expected) {
      inputEl.oninput = () => { confirmBtn.disabled = inputEl.value !== inp.expected; };
    }
    confirmBtn.onclick = doConfirm;
    cancelBtn.onclick = doCancel;
    document.addEventListener("keydown", onKey, true);
    backdrop.addEventListener("click", onBackdrop);
    backdrop.classList.remove("hidden");
    document.body.classList.add("modal-open");
    setBackgroundInert(true);
    (inp ? inputEl : confirmBtn).focus();
  });
}

let tokenAsk = null;
function askToken() {
  if (!tokenAsk) {
    tokenAsk = openModal({
      title: "Authentication required",
      message: "This dashboard requires an auth token. Set one with: sudo snap set workshop-spawner auth-token=…",
      confirmLabel: "Save token",
      input: { label: "Auth token", type: "password", placeholder: "paste token…" },
    }).then((v) => { tokenAsk = null; return v; });
  }
  return tokenAsk;
}

let pauseBanner = null;
function showAuthPaused() {
  if (pauseBanner) return;
  pauseBanner = document.createElement("div");
  pauseBanner.className = "banner warn auth-paused";
  const msg = document.createElement("span");
  msg.textContent = "Polling paused — enter token to resume";
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "secondary";
  btn.textContent = "Enter token";
  btn.onclick = async () => {
    const t = await askToken();
    if (t) { localStorage.setItem("ws_token", t); location.reload(); }
  };
  pauseBanner.append(msg, btn);
  $("#main").prepend(pauseBanner);
}

function clearAuthPaused() {
  if (pauseBanner) { pauseBanner.remove(); pauseBanner = null; }
}

const rtf = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
const nf0 = new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 });
const nf1 = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });

function relTime(iso) {
  if (!iso || iso.startsWith("0001-")) return "—";
  const secs = Math.round((new Date(iso).getTime() - Date.now()) / 1000);
  const abs = Math.abs(secs);
  if (abs < 60) return rtf.format(secs, "second");
  if (abs < 3600) return rtf.format(Math.round(secs / 60), "minute");
  if (abs < 86400) return rtf.format(Math.round(secs / 3600), "hour");
  return rtf.format(Math.round(secs / 86400), "day");
}

function absTime(iso) {
  if (!iso || iso.startsWith("0001-")) return "";
  return new Date(iso).toLocaleString();
}

function fmtBytes(n) {
  if (!n) return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return (n >= 100 || i === 0 ? nf0 : nf1).format(n) + " " + units[i];
}

function statusBadge(entry) {
  const key = statusKey(entry);
  return `<span class="badge ${key}">${esc(statusLabel(key))}</span>`;
}

function sdkChips(sdks) {
  return (sdks || []).filter((s) => s.name !== "system").map((s) =>
    `<span class="chip ${s.name === "opencode" ? "oc" : ""}">${esc(s.name)}</span>`).join("");
}

function copyBtn(text) {
  return `<button class="copy" data-copy="${esc(text)}" title="Copy path">copy</button>`;
}

const termIcon = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/></svg>`;
const boxIcon = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/></svg>`;

function ocCell(e) {
  let oc = "—";
  if (e.opencode) {
    const o = e.opencode;
    if (o.installed && o.latest && !o.upToDate) {
      oc = `<span class="badge warn mono" title="latest: ${esc(o.latest)}">${esc(o.installed)} &uarr;</span>`;
    } else if (o.installed) {
      oc = `<span class="badge ok mono">${esc(o.installed)}</span>`;
    } else if (o.error) {
      oc = `<span class="badge err" title="${esc(o.error)}">?</span>`;
    }
    if (o.configSource && !o.centralized) oc += ` <span class="badge warn" title="config: ${esc(o.configSource)}">cfg</span>`;
  }
  if (e.squad && e.squad.installed) {
    oc += ` <span class="badge ${e.squad.outdated ? "warn" : "ok"}" title="coding squad ${esc(e.squad.version)}${e.squad.outdated ? " (update available)" : ""}">squad</span>`;
  }
  return oc;
}

function gitCell(e) {
  if (e.git && e.git.ok) return `<span class="chip mono">${esc(e.git.branch)}${e.git.dirty ? " *" : ""}</span>`;
  if (e.git && e.git.error) return `<span class="badge warn" title="${esc(e.git.error)}">git?</span>`;
  if (e.git && e.git.notRepo) return `<span class="muted" title="Not a git repository">—</span>`;
  return "—";
}

function resCell(e) {
  if (!e.stats || !e.running) return `<span class="muted">—</span>`;
  const cpu = Math.max(0, Math.min(100, e.stats.cpuPercent || 0));
  const memPct = e.stats.memTotal ? Math.max(0, Math.min(100, (e.stats.memUsage / e.stats.memTotal) * 100)) : 0;
  return `<div class="meters">
    <div class="meter"><span class="meter-label">CPU</span><span class="meter-track"><span class="meter-fill" style="transform:scaleX(${cpu / 100})"></span></span><span class="meter-val">${nf0.format(cpu)}%</span></div>
    <div class="meter"><span class="meter-label">RAM</span><span class="meter-track"><span class="meter-fill" style="transform:scaleX(${memPct / 100})"></span></span><span class="meter-val">${fmtBytes(e.stats.memUsage)}</span></div>
  </div>`;
}

function lastUsedCell(e) {
  return e.stats ? relTime(e.stats.lastUsedAt) : "—";
}

function rowHTML(e) {
  return `<tr data-key="${esc(entryKey(e))}">
    <td class="select-cell"><input type="checkbox" data-select="${esc(entryKey(e))}" aria-label="Select ${esc(e.name)}"></td>
    <td class="name-cell"><a href="/w/${esc(e.projectId)}/${esc(e.name)}"><strong>${esc(e.name)}</strong></a><br>
      <button class="shell-btn" data-terminal="${esc(e.projectId)}/${esc(e.name)}">${termIcon}Terminal</button></td>
    <td class="folder" data-label="Folder" title="${esc(e.projectPath)}"><div class="pathcell"><span>${esc(e.projectPath)}</span>${copyBtn(e.projectPath)}</div></td>
    <td data-cell="status" data-label="Status">${statusBadge(e)}</td>
    <td data-cell="sdks" data-label="SDKs">${sdkChips(e.sdks)}</td>
    <td data-cell="oc" data-label="opencode">${ocCell(e)}</td>
    <td data-cell="git" data-label="Git">${gitCell(e)}</td>
    <td data-cell="res" data-label="Resources">${resCell(e)}</td>
    <td data-cell="lastUsed" data-label="Last used" class="muted" title="${e.stats ? esc(absTime(e.stats.lastUsedAt)) : ""}">${lastUsedCell(e)}</td>
  </tr>`;
}

function applySelection(tbody, selected) {
  for (const cb of tbody.querySelectorAll("input[data-select]")) {
    cb.checked = selected.has(cb.dataset.select);
  }
}

function updateSelectAll(entries, selected) {
  const box = $("#select-all");
  if (!box) return;
  const keys = entries.map(entryKey);
  const n = keys.filter((k) => selected.has(k)).length;
  box.disabled = keys.length === 0;
  box.checked = keys.length > 0 && n === keys.length;
  box.indeterminate = n > 0 && n < keys.length;
}

function updateBulkLabels(selected) {
  const n = selected.size;
  const set = (id, all, sel) => {
    const el = $(id);
    if (el) el.textContent = n ? sel : all;
  };
  set("#btn-apply-all", "Apply config to all", `Apply config to selected (${n})`);
  set("#btn-upgrade-all", "Update all opencode", `Update opencode on selected (${n})`);
  set("#btn-squad-all", "Install squad on all", `Install squad on selected (${n})`);
}

function updateSortHeaders(sortKey, sortDir) {
  for (const th of document.querySelectorAll("#workshops th[data-sort]")) {
    const active = th.dataset.sort === sortKey;
    th.setAttribute("aria-sort", active ? (sortDir === "asc" ? "ascending" : "descending") : "none");
    const ind = th.querySelector(".sort-ind");
    if (ind) ind.textContent = active ? (sortDir === "asc" ? "▲" : "▼") : "";
  }
}

const cellHTML = {
  status: statusBadge,
  sdks: (e) => sdkChips(e.sdks),
  oc: ocCell,
  git: gitCell,
  res: resCell,
  lastUsed: lastUsedCell,
};

const fieldCells = {
  status: ["status"],
  running: ["status", "res"],
  stats: ["res", "lastUsed"],
  opencode: ["oc"],
  squad: ["oc"],
  git: ["git"],
  sdks: ["sdks"],
};

function patchRow(tr, e, fields) {
  const cells = new Set(["lastUsed"]);
  for (const f of fields) for (const c of fieldCells[f] || []) cells.add(c);
  for (const c of cells) {
    const td = tr.querySelector(`[data-cell="${c}"]`);
    const html = cellHTML[c](e);
    if (td._html !== html) {
      td.innerHTML = html;
      td._html = html;
    }
  }
  if (fields.includes("stats")) {
    tr.querySelector('[data-cell="lastUsed"]').title = e.stats ? absTime(e.stats.lastUsedAt) : "";
  }
}

function rebuildRows(tbody, entries) {
  setHTML(tbody, entries.map(rowHTML).join(""));
  const byKey = new Map(entries.map((e) => [entryKey(e), e]));
  for (const tr of tbody.querySelectorAll("tr[data-key]")) {
    const e = byKey.get(tr.dataset.key);
    for (const c of Object.keys(cellHTML)) {
      tr.querySelector(`[data-cell="${c}"]`)._html = cellHTML[c](e);
    }
  }
}

function setConn(ok, detail) {
  const el = $("#conn");
  if (!el) return;
  el.classList.remove("hidden");
  el.classList.toggle("ok", ok);
  el.classList.toggle("err", !ok);
  el.title = detail;
}

document.addEventListener("click", (e) => {
  const btn = e.target.closest("[data-copy]");
  if (btn) navigator.clipboard.writeText(btn.dataset.copy).then(() => toast("Copied", "ok"));
});

document.addEventListener("click", async (e) => {
  const btn = e.target.closest("[data-terminal]");
  if (!btn) return;
  const [pid, name] = btn.dataset.terminal.split("/");
  btn.disabled = true;
  try {
    await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/terminal`, { method: "POST", body: "{}" });
    toast("Terminal opened in " + name, "ok");
  } catch (err) {
    toast(err.message, "error");
  } finally {
    btn.disabled = false;
  }
});

const jobLabels = {
  "spawn": "Spawning workshop",
  "apply-config": "Applying opencode config",
  "upgrade-opencode": "Updating opencode",
  "install-squad": "Installing coding squad",
  "uninstall-squad": "Removing coding squad",
};

const panelPollers = new WeakMap();
const pollJitterSeed = (Math.random() * 0x7fffffff) | 0;

function stopPanelPoll(panel) {
  const st = panelPollers.get(panel);
  if (st) {
    st.cancelled = true;
    clearTimeout(st.timer);
    panelPollers.delete(panel);
  }
}

function showPollError(panel, msg) {
  let el = panel.querySelector("[data-poll-error]");
  if (!el) {
    el = document.createElement("div");
    el.className = "banner error";
    el.setAttribute("data-poll-error", "");
    panel.appendChild(el);
  }
  el.textContent = msg;
}

function clearPollError(panel) {
  const el = panel.querySelector("[data-poll-error]");
  if (el) el.remove();
}

function startPanelPoll(panel, tick, intervalMs, onFail) {
  stopPanelPoll(panel);
  const st = { cancelled: false, timer: null, attempt: 0 };
  panelPollers.set(panel, st);
  const run = async () => {
    if (st.cancelled) return;
    if (authPaused) { st.timer = setTimeout(run, 1000); return; }
    try {
      const done = await tick(st);
      if (st.cancelled) return;
      st.attempt = 0;
      clearPollError(panel);
      if (!done) st.timer = setTimeout(run, intervalMs);
    } catch (err) {
      if (st.cancelled) return;
      if (err.status === 401 || authPaused) { st.timer = setTimeout(run, 1000); return; }
      if (err.status === 404) {
        showPollError(panel, err.message);
        if (onFail) onFail(err);
        return;
      }
      st.attempt++;
      showPollError(panel, err.message);
      st.timer = setTimeout(run, backoffDelay(st.attempt, pollJitterSeed));
    }
  };
  run();
}

function renderJobPanel(panel, jobId, onDone) {
  panel.classList.remove("hidden");
  startPanelPoll(panel, async (st) => {
    const { job } = await api("/api/jobs/" + encodeURIComponent(jobId));
    if (st.cancelled) return true;
    let html = `<h2>${esc(jobLabels[job.kind] || job.kind)} <span class="badge ${job.status === "done" ? "ok" : job.status === "error" ? "err" : "warn"}">${esc(job.status)}</span></h2>`;
    for (const step of job.steps) {
      html += `<div class="step ${esc(step.status)}"><span class="dot"></span><strong>${esc(step.name)}</strong><span class="muted">${esc(step.detail || "")}</span></div>`;
    }
    if (job.error) html += `<div class="banner error">${esc(job.error)}</div>`;
    setHTML(panel, html);
    if (job.status === "running") return false;
    if (onDone) onDone(job);
    return true;
  }, 1500, (err) => { if (onDone) onDone({ status: "error", error: err.message }); });
}

function renderChangePanel(panel, changeId, onDone) {
  panel.classList.remove("hidden");
  startPanelPoll(panel, async (st) => {
    const { change } = await api("/api/changes/" + encodeURIComponent(changeId));
    if (st.cancelled) return true;
    let html = `<h2>${esc(change.summary || change.kind)} <span class="badge ${change.ready ? (change.err ? "err" : "ok") : "warn"}">${esc(change.status)}</span></h2>`;
    for (const task of change.tasks || []) {
      const p = task.progress || {};
      const pct = p.total > 0 ? Math.round((p.done / p.total) * 100) : (task.status === "Done" ? 100 : 0);
      html += `<div class="step"><strong>${esc(task.summary || task.kind)}</strong></div>`;
      html += `<div class="progress"><div data-p="${pct}" style="transform:scaleX(${pct / 100})"></div></div>`;
      if (task.log && task.log.length) {
        html += `<div class="log">${esc(task.log.slice(-8).join("\n"))}</div>`;
      }
    }
    if (change.err) html += `<div class="banner error">${esc(change.err)}</div>`;
    if (!change.ready) {
      html += `<button class="danger" id="abort-change">Abort</button>`;
    }
    const prev = Array.from(panel.querySelectorAll(".progress > div")).map((b) => +b.dataset.p || 0);
    const changed = setHTML(panel, html);
    if (changed) {
      panel.querySelectorAll(".progress > div").forEach((bar, i) => {
        const target = +bar.dataset.p || 0;
        const from = prev[i];
        if (from !== undefined && from !== target) {
          bar.style.transform = `scaleX(${from / 100})`;
          requestAnimationFrame(() => requestAnimationFrame(() => {
            bar.style.transform = `scaleX(${target / 100})`;
          }));
        }
      });
      const abortBtn = $("#abort-change");
      if (abortBtn) abortBtn.onclick = async () => {
        abortBtn.disabled = true;
        try { await api("/api/changes/" + encodeURIComponent(changeId) + "/abort", { method: "POST", body: "{}" }); }
        catch (err) { toast(err.message, "error"); abortBtn.disabled = false; }
      };
    }
    if (!change.ready) return false;
    if (change.err) toast("Operation failed: " + change.err, "error");
    else toast("Operation completed", "ok");
    if (onDone) onDone(change);
    return true;
  }, 1500, (err) => { if (onDone) onDone({ status: "error", error: err.message }); });
}

let jobsData = null;
let jobsIntervalSecs = 5;
let jobsPanelOpen = false;
let jobsPrevFocus = null;
let jobsPollStarted = false;
const cancellingJobs = new Set();
const jobsPoll = { timer: null, attempt: 0 };

function setJobsInterval(secs) {
  jobsIntervalSecs = Math.max(2, Number(secs) || 5);
}

function renderJobsBadge() {
  const badge = $("#jobs-badge");
  if (!badge) return;
  const running = (jobsData || []).filter((j) => j.status === "running").length;
  badge.classList.toggle("hidden", running === 0);
  const count = $("#jobs-count");
  const text = String(running);
  if (count.textContent !== text) count.textContent = text;
}

function jobCardHTML(job) {
  const cls = job.status === "done" ? "ok" : job.status === "error" ? "err" : "warn";
  const cancel = job.status === "running"
    ? `<button class="danger" data-cancel-job="${esc(job.id)}"${cancellingJobs.has(job.id) ? " disabled" : ""}>Cancel</button>`
    : "";
  let html = `<div class="job-card">
    <div class="job-head">
      <strong>${esc(jobLabels[job.kind] || job.kind)}</strong>
      <span class="badge ${cls}">${esc(job.status)}</span>
      <span class="spacer"></span>
      <span class="muted" title="${esc(absTime(job.createdAt))}">${esc(relTime(job.createdAt))}</span>
      ${cancel}
    </div>`;
  for (const step of job.steps || []) {
    html += `<div class="step ${esc(step.status)}"><span class="dot"></span><strong>${esc(step.name)}</strong><span class="muted">${esc(step.detail || "")}</span></div>`;
  }
  if (job.error) html += `<div class="banner error">${esc(job.error)}</div>`;
  return html + `</div>`;
}

function renderJobsPanel() {
  if (!jobsPanelOpen) return;
  if (!jobsData) { setHTML($("#jobs-list"), `<p class="muted">Loading jobs…</p>`); return; }
  if (!jobsData.length) { setHTML($("#jobs-list"), `<p class="muted">No active or recent jobs.</p>`); return; }
  setHTML($("#jobs-list"), jobsData.map(jobCardHTML).join(""));
}

async function refreshJobs() {
  const data = await api("/api/jobs");
  jobsData = data.jobs || [];
  renderJobsBadge();
  renderJobsPanel();
}

function openJobsPanel() {
  if (jobsPanelOpen || modalOpen) return;
  jobsPanelOpen = true;
  jobsPrevFocus = document.activeElement;
  renderJobsPanel();
  $("#jobs-backdrop").classList.remove("hidden");
  document.body.classList.add("modal-open");
  setBackgroundInert(true);
  document.addEventListener("keydown", jobsPanelKey, true);
  $("#jobs-close").focus();
}

function closeJobsPanel() {
  if (!jobsPanelOpen) return;
  jobsPanelOpen = false;
  $("#jobs-backdrop").classList.add("hidden");
  document.body.classList.remove("modal-open");
  setBackgroundInert(false);
  document.removeEventListener("keydown", jobsPanelKey, true);
  if (jobsPrevFocus && jobsPrevFocus.isConnected) jobsPrevFocus.focus({ preventScroll: true });
}

function jobsPanelKey(e) {
  if (e.key === "Escape") { e.preventDefault(); closeJobsPanel(); return; }
  if (e.key !== "Tab") return;
  const f = Array.from($("#jobs-backdrop").querySelectorAll("button"))
    .filter((el) => !el.disabled && el.offsetParent !== null);
  if (!f.length) return;
  const first = f[0], last = f[f.length - 1];
  if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
  else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
}

async function pollJobs() {
  if (authPaused) { jobsPoll.timer = setTimeout(pollJobs, 1000); return; }
  try {
    await refreshJobs();
    jobsPoll.attempt = 0;
    jobsPoll.timer = setTimeout(pollJobs, jobsIntervalSecs * 1000);
  } catch (err) {
    if (err.status === 401 || authPaused) { jobsPoll.timer = setTimeout(pollJobs, 1000); return; }
    jobsPoll.attempt++;
    jobsPoll.timer = setTimeout(pollJobs, backoffDelay(jobsPoll.attempt, pollJitterSeed));
  }
}

function startJobsPoller() {
  if (jobsPollStarted) return;
  jobsPollStarted = true;
  api("/api/snapshot").then((snap) => setJobsInterval(snap.refreshInterval)).catch(() => {});
  pollJobs();
}

const pages = {};

pages.inventory = () => {
  let snapshot = null;
  let pollTimer = null;
  let firstRender = true;
  let renderedEntries = [];
  let sortKey = null;
  let sortDir = "asc";
  const selected = new Set();
  const removingOrphans = new Set();
  const schedule = () => {
    clearInterval(pollTimer);
    const secs = Math.max(2, snapshot && snapshot.refreshInterval ? snapshot.refreshInterval : 5);
    setJobsInterval(secs);
    pollTimer = setInterval(load, secs * 1000);
  };
  const load = async () => {
    if (document.hidden || authPaused) return;
    try {
      snapshot = await api("/api/snapshot");
      render();
      schedule();
    } catch (err) {
      if (err.status === 401) return;
      $("#daemon-error").textContent = err.message;
      $("#daemon-error").classList.remove("hidden");
      setConn(false, "workshopd unreachable: " + err.message);
      if (!snapshot) {
        setHTML($("#workshops tbody"), `<tr><td colspan="9" class="muted">Could not load workshops. See the error above.</td></tr>`);
        renderedEntries = [];
      }
    }
  };
  document.addEventListener("visibilitychange", () => { if (!document.hidden) load(); });
  const render = () => {
    if (!snapshot) return;
    const daemonErr = $("#daemon-error");
    if (snapshot.daemonError) {
      daemonErr.textContent = "workshopd: " + snapshot.daemonError;
      daemonErr.classList.remove("hidden");
    } else daemonErr.classList.add("hidden");
    const lxdErr = $("#lxd-error");
    if (snapshot.lxdError) {
      lxdErr.textContent = "LXD stats unavailable: " + snapshot.lxdError;
      lxdErr.classList.remove("hidden");
    } else lxdErr.classList.add("hidden");
    $("#meta-info").textContent =
      `workshopd ${snapshot.daemonVersion || "?"} · ${(snapshot.entries || []).length} workshops · updated ${relTime(snapshot.takenAt)}`;
    $("#meta-info").title = absTime(snapshot.takenAt);

    const q = $("#search").value.toLowerCase();
    const filterVal = $("#status-filter").value;
    const filterKey = filterVal ? statusKey({ status: filterVal }) : "";
    setConn(!snapshot.daemonError, snapshot.daemonError
      ? "workshopd unreachable: " + snapshot.daemonError
      : "workshopd " + (snapshot.daemonVersion || "?") + " · connected");

    const all = snapshot.entries || [];
    const counts = { running: 0, stopped: 0, other: 0 };
    let outdated = 0;
    for (const e of all) {
      counts[statusKey(e)]++;
      if (e.opencode && e.opencode.installed && e.opencode.latest && !e.opencode.upToDate) outdated++;
    }
    const orphans = snapshot.orphans || [];
    const attention = outdated + orphans.length;
    const keys = ["running", "stopped", "other"];
    const tile = (key) => `
      <button type="button" class="kpi" data-kpi="${key}" aria-pressed="${filterKey === key}" title="Show only: ${esc(statusLabel(key))}">
        <span class="kpi-dot ${key}" aria-hidden="true"></span><span class="kpi-label">${esc(statusLabel(key))}</span>
        <span class="kpi-num">${counts[key]}</span>
      </button>`;
    setHTML($("#fleet"),
      `<div class="fleet-total"><span class="fleet-num">${all.length}</span><span class="fleet-cap">${all.length === 1 ? "workshop" : "workshops"}</span></div>
      <div class="fleet-main">
        <div class="fleet-bar" aria-hidden="true">${keys.filter((k) => counts[k]).map((k) =>
          `<span class="seg ${k}" style="flex-grow:${counts[k]}"></span>`).join("")}</div>
        <div class="fleet-legend" role="group" aria-label="Filter by status">${keys.map(tile).join("")}
          <span class="kpi static${attention ? " attention" : ""}" title="${outdated} outdated opencode · ${orphans.length} orphaned instances">
            <span class="kpi-dot warn" aria-hidden="true"></span><span class="kpi-num">${attention}</span><span class="kpi-label">${attention === 1 ? "needs" : "need"} attention</span>
          </span>
        </div>
      </div>`);

    const filtered = all.filter((e) => {
      if (filterKey && statusKey(e) !== filterKey) return false;
      if (q && !(e.name.toLowerCase().includes(q) || e.projectPath.toLowerCase().includes(q))) return false;
      return true;
    });
    const entries = sortEntries(filtered, sortKey, sortDir);
    if (!snapshot.daemonError) {
      const live = new Set(all.map(entryKey));
      for (const key of selected) {
        if (!live.has(key)) selected.delete(key);
      }
    }
    const tbody = $("#workshops tbody");
    tbody.classList.toggle("animate", firstRender);
    const diff = diffEntries(renderedEntries, entries);
    const orderChanged = entries.map(entryKey).join("\u0000") !== renderedEntries.map(entryKey).join("\u0000");
    const pathChanged = [...diff.changed.values()].some((fields) => fields.includes("projectPath"));
    if (diff.added.length || diff.removed.length || orderChanged || pathChanged) {
      rebuildRows(tbody, entries);
    } else {
      const byKey = new Map(entries.map((e) => [entryKey(e), e]));
      for (const tr of tbody.querySelectorAll("tr[data-key]")) {
        const e = byKey.get(tr.dataset.key);
        if (e) patchRow(tr, e, diff.changed.get(tr.dataset.key) || []);
      }
      tbody._lastHTML = null;
    }
    applySelection(tbody, selected);
    renderedEntries = entries;
    firstRender = false;
    updateSelectAll(entries, selected);
    updateBulkLabels(selected);
    updateSortHeaders(sortKey, sortDir);
    const emptyEl = $("#empty");
    emptyEl.classList.toggle("hidden", entries.length > 0);
    if (!entries.length) {
      if (snapshot.daemonError) {
        setHTML(emptyEl, `${boxIcon}<h2>Can't reach workshopd</h2><p>Check the error above, then run <code>sudo snap restart workshop-spawner</code>.</p>`);
      } else if (!all.length) {
        setHTML(emptyEl, `${boxIcon}<h2>No workshops yet</h2><p>Spawn your first environment: pick a folder, a base and SDKs — one form, done.</p><a class="button primary" href="/spawn">Spawn workshop</a>`);
      } else {
        setHTML(emptyEl, `${boxIcon}<h2>No matches</h2><p>Nothing matches the current search and filters.</p><button class="secondary" data-clear-filters>Clear filters</button>`);
      }
    }
    $("#workshops-wrap").classList.toggle("hidden", entries.length === 0);

    $("#orphans-section").classList.toggle("hidden", orphans.length === 0);
    setHTML($("#orphans"), orphans.map((o) =>
      `<li><code>${esc(o.instance)}</code> <span class="badge ${statusKey(o)}">${esc(o.status)}</span> <span class="muted" title="${esc(absTime(o.createdAt))}">created ${relTime(o.createdAt)}</span><span class="spacer"></span><button class="danger" data-remove-orphan="${esc(o.instance)}"${removingOrphans.has(o.instance) ? " disabled" : ""}>Remove</button></li>`).join(""));
  };
  const params = new URLSearchParams(location.search);
  $("#search").value = params.get("q") || "";
  const statusParam = params.get("status") || "";
  if (Array.from($("#status-filter").options).some((o) => o.value === statusParam)) {
    $("#status-filter").value = statusParam;
  }
  const syncURL = () => {
    const p = new URLSearchParams();
    const q = $("#search").value.trim();
    const st = $("#status-filter").value;
    if (q) p.set("q", q);
    if (st) p.set("status", st);
    const qs = p.toString();
    history.replaceState(null, "", location.pathname + (qs ? "?" + qs : ""));
  };
  $("#search").oninput = () => { syncURL(); render(); };
  $("#status-filter").onchange = () => { syncURL(); render(); };
  $("#fleet").addEventListener("click", (e) => {
    const kpi = e.target.closest("[data-kpi]");
    if (!kpi) return;
    const sel = $("#status-filter");
    const key = kpi.dataset.kpi;
    const current = sel.value ? statusKey({ status: sel.value }) : "";
    const opt = Array.from(sel.options).find((o) => o.value && statusKey({ status: o.value }) === key);
    sel.value = current === key ? "" : (opt ? opt.value : "");
    syncURL();
    render();
  });
  $("#empty").addEventListener("click", (e) => {
    if (e.target.closest("[data-clear-filters]")) {
      $("#search").value = "";
      $("#status-filter").value = "";
      syncURL();
      render();
    }
  });
  $("#workshops thead").addEventListener("click", (e) => {
    const btn = e.target.closest("[data-sort-key]");
    if (!btn) return;
    const key = btn.dataset.sortKey;
    if (sortKey === key) {
      sortDir = sortDir === "asc" ? "desc" : "asc";
    } else {
      sortKey = key;
      sortDir = "asc";
    }
    render();
  });
  $("#select-all").addEventListener("change", () => {
    const on = $("#select-all").checked;
    for (const e of renderedEntries) {
      if (on) selected.add(entryKey(e));
      else selected.delete(entryKey(e));
    }
    applySelection($("#workshops tbody"), selected);
    updateSelectAll(renderedEntries, selected);
    updateBulkLabels(selected);
  });
  $("#workshops tbody").addEventListener("change", (e) => {
    const cb = e.target.closest("input[data-select]");
    if (!cb) return;
    if (cb.checked) selected.add(cb.dataset.select);
    else selected.delete(cb.dataset.select);
    updateSelectAll(renderedEntries, selected);
    updateBulkLabels(selected);
  });
  $("#orphans").addEventListener("click", async (e) => {
    const btn = e.target.closest("[data-remove-orphan]");
    if (!btn) return;
    const name = btn.dataset.removeOrphan;
    if (removingOrphans.has(name)) return;
    const typed = await openModal({
      title: "Remove orphaned instance",
      message: `This permanently deletes the LXD instance "${name}" and everything inside it. Type the instance name to confirm.`,
      confirmLabel: "Remove instance",
      danger: true,
      input: { label: "Instance name", placeholder: "type the name to confirm…", expected: name },
    });
    if (typed !== name) return;
    removingOrphans.add(name);
    btn.disabled = true;
    try {
      await api(`/api/orphans/${encodeURIComponent(name)}/remove`, { method: "POST", body: JSON.stringify({ confirm: name }) });
      toast("Orphaned instance removed", "ok");
      snapshot = await api("/api/refresh", { method: "POST", body: "{}" });
      render();
      schedule();
    } catch (err) { toast(err.message, "error"); }
    finally { removingOrphans.delete(name); btn.disabled = false; }
  });
  $("#refresh-now").onclick = async () => {
    const btn = $("#refresh-now");
    btn.disabled = true;
    try {
      snapshot = await api("/api/refresh", { method: "POST", body: "{}" });
      render();
      schedule();
      toast("Inventory refreshed", "ok");
    } catch (err) { toast(err.message, "error"); }
    finally { btn.disabled = false; }
  };
  const bulkScope = () => ({ n: selected.size, keys: new Set(selected) });
  const bulkBody = (scope) => {
    if (!scope.n) return { all: true };
    const targets = ((snapshot && snapshot.entries) || [])
      .filter((e) => scope.keys.has(entryKey(e)))
      .map((e) => ({ projectId: e.projectId, name: e.name }));
    return targets.length ? { targets } : null;
  };
  const runBulk = async (btn, endpoint, modal, scope) => {
    const ok = await openModal(modal);
    if (!ok) return;
    const body = bulkBody(scope);
    if (!body) { toast("selection no longer exists", "error"); return; }
    btn.disabled = true;
    try {
      const { jobId } = await api(endpoint, { method: "POST", body: JSON.stringify(body) });
      renderJobPanel($("#job-panel"), jobId, load);
    } catch (err) { toast(err.message, "error"); }
    finally { btn.disabled = false; }
  };
  $("#btn-apply-all").onclick = () => {
    const scope = bulkScope();
    const n = scope.n;
    const scopeText = n ? `selected (${n})` : "all";
    return runBulk($("#btn-apply-all"), "/api/opencode/apply", {
      title: n ? `Apply config to ${n} selected workshops` : "Apply config to all workshops",
      message: n
        ? "Mount the central opencode config into the selected workshops with the opencode SDK. Running workshops are briefly stopped and restarted."
        : "Mount the central opencode config into every workshop with the opencode SDK. Running workshops are briefly stopped and restarted.",
      confirmLabel: `Apply to ${scopeText}`,
      danger: true,
    }, scope);
  };
  $("#btn-upgrade-all").onclick = () => {
    const scope = bulkScope();
    const n = scope.n;
    const scopeText = n ? `selected (${n})` : "all";
    return runBulk($("#btn-upgrade-all"), "/api/opencode/upgrade", {
      title: n ? `Update opencode on ${n} selected workshops` : "Update all opencode",
      message: n
        ? "Upgrade opencode to the latest version in the selected running workshops."
        : "Upgrade opencode to the latest version in every running workshop.",
      confirmLabel: `Update ${scopeText}`,
    }, scope);
  };
  $("#btn-squad-all").onclick = () => {
    const scope = bulkScope();
    const n = scope.n;
    const scopeText = n ? `selected (${n})` : "all";
    return runBulk($("#btn-squad-all"), "/api/squad/install", {
      title: n ? `Install coding squad on ${n} selected workshops` : "Install coding squad on all workshops",
      message: n
        ? "Write the squad agents, /squad command and coding skills into the project folder of the selected workshops with the opencode SDK. No workshop is stopped; restart opencode inside each workshop to load the squad."
        : "Write the squad agents, /squad command and coding skills into the project folder of every workshop with the opencode SDK. No workshop is stopped; restart opencode inside each workshop to load the squad.",
      confirmLabel: `Install on ${scopeText}`,
    }, scope);
  };
  load();
};

pages.detail = () => {
  const pid = document.body.dataset.pid;
  const name = document.body.dataset.name;
  let entry = null;
  let acting = false;
  let ocBusy = false;
  let squadBusy = false;
  let devicesBusy = false;

  const load = async () => {
    if (document.hidden || authPaused) return;
    try {
      const data = await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}`);
      entry = data.entry;
      render(data);
      setConn(true, "workshopd connected");
    } catch (err) {
      if (err.status === 401) return;
      setHTML($("#detail-header"), `<div class="banner error">${esc(err.message)}</div>`);
      setConn(false, "workshopd unreachable: " + err.message);
    }
  };
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) { load(); loadDevices(); }
  });

  const render = (data) => {
    const e = data.entry;
    setHTML($("#detail-header"), `
      <h1>${esc(e.name)} ${statusBadge(e)}</h1>
      <p class="muted"><code>${esc(e.projectPath)}</code> ${copyBtn(e.projectPath)}</p>` +
      (!e.launched ? `<div class="banner warn">This workshop is not launched. The definition file is kept on disk, so <strong>Launch</strong> recreates the environment from scratch. To remove it from the list entirely, delete its definition file (workshop.yaml or .workshop/${esc(e.name)}.yaml) in the project folder.</div>` : ""));

    const actions = [];
    if (e.running) actions.push("stop", "refresh", "restore");
    else if (e.launched) actions.push("start");
    else actions.push("launch");
    if (e.launched) actions.push("remove");
    setHTML($("#detail-actions"),
      `<button class="secondary" data-terminal="${esc(pid)}/${esc(name)}">${termIcon}Open terminal</button>` +
      actions.map((a) =>
        `<button data-action="${a}" class="${a === "remove" ? "danger" : a === "start" || a === "launch" ? "primary" : "secondary"}">${a[0].toUpperCase() + a.slice(1)}</button>`).join(""));

    const kv = [
      ["Project ID", e.projectId],
      ["Base", e.base || "—"],
      ["Runtime", e.runtime || "—"],
      ["Hostname", e.hostname || "—"],
      ["Lock ID", e.lockId || "—"],
      ["Definition", e.definitionPath || "—"],
    ];
    if (e.stats) {
      kv.push(["Created", relTime(e.stats.createdAt)], ["Last used", relTime(e.stats.lastUsedAt)],
        ["Memory", fmtBytes(e.stats.memUsage) + (e.stats.memTotal ? " / " + fmtBytes(e.stats.memTotal) : "")],
        ["Disk", fmtBytes(e.stats.diskUsage)], ["CPU", e.stats.cpuPercent.toFixed(1) + "%"]);
    }
    if (e.git && e.git.ok) {
      kv.push(["Git branch", e.git.branch + (e.git.dirty ? " (dirty)" : " (clean)")], ["Git remote", e.git.remote || "—"]);
    } else if (e.git && e.git.error) {
      kv.push(["Git", "unavailable: " + e.git.error]);
    } else if (e.git && e.git.notRepo) {
      kv.push(["Git", "not a git repository"]);
    }
    if (e.notes && e.notes.length) {
      kv.push(["Notes", e.notes.join(" · ")]);
    }
    setHTML($("#info-section"), `<h2>Details</h2><dl class="kv">${kv.map(([k, v]) =>
      `<dt>${esc(k)}</dt><dd>${esc(v)}</dd>`).join("")}</dl>`);

    const ocSection = $("#oc-section");
    if (e.opencode) {
      const o = e.opencode;
      setHTML(ocSection, `
        <h2>opencode</h2>
        <dl class="kv">
          <dt>Installed</dt><dd>${esc(o.installed || "unknown")}</dd>
          <dt>Latest</dt><dd>${esc(o.latest || "unknown")}</dd>
          <dt>Up to date</dt><dd>${o.upToDate ? '<span class="badge ok">yes</span>' : '<span class="badge warn">no</span>'}</dd>
          <dt>Config source</dt><dd>${esc(o.configSource || "SDK default")} ${o.centralized ? '<span class="badge ok">centralized</span>' : o.configSource ? '<span class="badge warn">not central</span>' : ""}</dd>
          <dt>Coding squad</dt><dd>${e.squad && e.squad.installed
            ? `<span class="badge ok mono">v${esc(e.squad.version)}</span>${e.squad.outdated ? ' <span class="badge warn">update available</span>' : ""}`
            : '<span class="muted">not installed</span>'}</dd>
        </dl>
        ${o.error ? `<div class="banner warn">${esc(o.error)}</div>` : ""}
        <div class="toolbar" style="margin-top:16px">
          <button id="oc-upgrade" class="${!o.upToDate && e.running ? "primary" : "secondary"}">Update opencode</button>
          <button id="oc-apply" class="secondary">Apply central config</button>
          ${e.squad && e.squad.installed
            ? `${e.squad.outdated ? '<button id="squad-update" class="secondary">Update squad</button>' : ""}<button id="squad-remove" class="danger">Remove squad</button>`
            : '<button id="squad-install" class="secondary">Install coding squad</button>'}
        </div>`);
    } else {
      setHTML(ocSection, `<h2>opencode</h2><p class="muted">This workshop does not include the opencode SDK.</p>`);
    }

    let sdksHtml = "<h2>SDKs</h2>";
    if (!(e.sdks || []).length) sdksHtml += `<p class="muted">None.</p>`;
    for (const s of e.sdks || []) {
      sdksHtml += `<div class="panel"><h3 style="margin-top:0">${esc(s.name)} ${s.version ? esc(s.version) : ""} <span class="muted">${esc(s.channel || "")}</span></h3>`;
      if (s.health) sdksHtml += `<p>Health: <span class="badge ${s.health.code === "ok" || !s.health.code ? "ok" : "warn"}">${esc(s.health.message || s.health.code || "ok")}</span></p>`;
      if ((s.mounts || []).length) {
        sdksHtml += `<table><thead><tr><th>Mount plug</th><th>Host source</th><th>Target</th></tr></thead><tbody>` +
          s.mounts.map((m) => {
            const src = m.hostSource || m.workshopSource || "—";
            return `<tr><td>${esc(m.plug.plug)}</td><td class="folder" title="${esc(src)}">${esc(src)}</td><td class="folder" title="${esc(m.workshopTarget)}">${esc(m.workshopTarget)}</td></tr>`;
          }).join("") +
          `</tbody></table>`;
      }
      if ((s.tunnels || []).length) {
        sdksHtml += `<table><thead><tr><th>Tunnel</th><th>From</th><th>To</th></tr></thead><tbody>` +
          s.tunnels.map((t) => {
            const from = `${t.from.protocol}://${t.from.host || ""}${t.from.port ? ":" + t.from.port : ""}${t.from.path || ""}`;
            const to = `${t.to.protocol}://${t.to.host || ""}${t.to.port ? ":" + t.to.port : ""}${t.to.path || ""}`;
            return `<tr><td>${esc(t.plug.plug)}</td><td class="folder" title="${esc(from)}">${esc(from)}</td><td class="folder" title="${esc(to)}">${esc(to)}</td></tr>`;
          }).join("") +
          `</tbody></table>`;
      }
      sdksHtml += `</div>`;
    }
    setHTML($("#sdks-section"), sdksHtml);

    if (data.definition) {
      $("#definition-section").classList.remove("hidden");
      const defEl = $("#definition-content");
      if (defEl.textContent !== data.definition) defEl.textContent = data.definition;
    }
  };

  const loadDevices = async () => {
    if (authPaused) return;
    const listEl = $("#devices-list");
    const serialsEl = $("#serials-list");
    try {
      const data = await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices`);
      const devs = data.devices || [];
      if (!devs.length) {
        setHTML(listEl, `<p class="muted">No passthrough devices configured.</p>`);
      } else {
        setHTML(listEl, `<div class="table-wrap"><table><thead><tr><th>Device</th><th>Type</th><th>Match / source</th><th>Boot</th><th><span class="sr-only">Actions</span></th></tr></thead><tbody>` +
          devs.map((d) => {
            const a = d.attrs || {};
            const match = a.source || [a.subsystem && "subsystem:" + a.subsystem, a.vendorid && "vendor:" + a.vendorid, a.productid && "product:" + a.productid].filter(Boolean).join(" ") || "—";
            const safety = d.passthrough
              ? (d.bootSafe ? `<span class="badge ok">safe</span>` : `<span class="badge err">blocks boot</span>`)
              : `<span class="muted">workshop</span>`;
            let buttons = "";
            if (d.passthrough && !d.bootSafe) buttons += `<button class="secondary" data-safe="${esc(d.name)}">Make boot-safe</button> `;
            if (d.passthrough) buttons += `<button class="danger" data-detach="${esc(d.name)}">Detach</button>`;
            return `<tr><td><code>${esc(d.name)}</code></td><td>${esc(a.type || "?")}</td><td class="folder" title="${esc(match)}">${esc(match)}</td><td>${safety}</td><td>${buttons}</td></tr>`;
          }).join("") + `</tbody></table></div>`);
      }
      const serials = data.serials || [];
      if (!serials.length) {
        setHTML(serialsEl, `<p class="muted">No serial devices currently plugged into the host (ttyUSB / ttyACM).</p>`);
      } else {
        setHTML(serialsEl, serials.map((s) => `
          <div class="sdk-result">
            <code>${esc(s.path)}</code>
            <span class="muted">${esc(s.model || "")}${s.vendorId ? " (" + esc(s.vendorId) + ":" + esc(s.productId) + ")" : ""}</span>
            ${s.byId ? `<span class="muted" title="${esc(s.byId)}">by-id</span>` : ""}
            <span class="spacer"></span>
            <button class="primary" data-attach="${esc(s.path)}">Attach</button>
          </div>`).join(""));
      }
    } catch (err) {
      if (err.status === 401) return;
      setHTML(listEl, `<div class="banner warn">${esc(err.message)}</div>`);
      setHTML(serialsEl, "");
    }
  };

  $("#devices-section").addEventListener("click", async (e) => {
    if (devicesBusy) return;
    const attach = e.target.closest("[data-attach]");
    const detach = e.target.closest("[data-detach]");
    const safe = e.target.closest("[data-safe]");
    const btn = attach || detach || safe;
    if (!btn) return;
    if (detach) {
      const ok = await openModal({
        title: "Detach device",
        message: `Detach "${detach.dataset.detach}" from "${name}"?`,
        confirmLabel: "Detach",
        danger: true,
      });
      if (!ok) return;
    }
    devicesBusy = true;
    btn.disabled = true;
    try {
      if (attach) {
        await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices/attach`, {
          method: "POST", body: JSON.stringify({ path: attach.dataset.attach }),
        });
        toast("Device attached (hotplug, boot-safe)", "ok");
      } else if (detach) {
        await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices/detach`, {
          method: "POST", body: JSON.stringify({ device: detach.dataset.detach }),
        });
        toast("Device detached", "ok");
      } else {
        await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices/make-safe`, {
          method: "POST", body: JSON.stringify({ device: safe.dataset.safe }),
        });
        toast("Device is now boot-safe", "ok");
      }
      loadDevices();
    } catch (err) {
      toast(err.message, "error");
    } finally { devicesBusy = false; btn.disabled = false; }
  });

  const squadAction = async (endpoint, btn) => {
    if (squadBusy) return;
    squadBusy = true;
    btn.disabled = true;
    try {
      const { jobId } = await api(endpoint, { method: "POST", body: JSON.stringify({ projectId: pid, name }) });
      renderJobPanel($("#job-panel"), jobId, (job) => {
        load();
        if (job.status === "done") toast("Done — restart opencode inside the workshop to load the change", "ok");
      });
    } catch (err) { toast(err.message, "error"); }
    finally { squadBusy = false; btn.disabled = false; }
  };

  $("#detail-actions").addEventListener("click", async (e) => {
    const btn = e.target.closest("[data-action]");
    if (!btn || acting) return;
    const action = btn.dataset.action;
    const label = action[0].toUpperCase() + action.slice(1);
    let confirmName = "";
    if (action === "remove") {
      const typed = await openModal({
        title: "Remove workshop",
        message: `This deletes the "${name}" environment. The definition file is kept, so it stays listed as Not launched and can be launched again. Type the workshop name to confirm.`,
        confirmLabel: "Remove workshop",
        danger: true,
        input: { label: "Workshop name", placeholder: "type the name to confirm…", expected: name },
      });
      if (typed !== name) return;
      confirmName = typed;
    } else {
      const messages = {
        start: `Start "${name}"?`,
        stop: `Stop "${name}"? The environment is shut down; your files are kept.`,
        launch: `Launch "${name}"? The environment is created from the definition file.`,
      };
      const ok = await openModal({
        title: `${label} workshop`,
        message: messages[action] || `${label} "${name}"?`,
        confirmLabel: label,
      });
      if (!ok) return;
    }
    acting = true;
    btn.disabled = true;
    try {
      const { changeId } = await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/actions`, {
        method: "POST", body: JSON.stringify({ action, confirm: confirmName }),
      });
      renderChangePanel($("#change-panel"), changeId, load);
    } catch (err) { toast(err.message, "error"); }
    finally { acting = false; btn.disabled = false; }
  });

  $("#oc-section").addEventListener("click", async (e) => {
    const btn = e.target.closest("button");
    if (!btn) return;
    if (btn.id === "oc-upgrade") {
      if (ocBusy) return;
      ocBusy = true;
      btn.disabled = true;
      try {
        const { jobId } = await api("/api/opencode/upgrade", { method: "POST", body: JSON.stringify({ projectId: pid, name }) });
        renderJobPanel($("#job-panel"), jobId, load);
      } catch (err) { toast(err.message, "error"); }
      finally { ocBusy = false; btn.disabled = false; }
    } else if (btn.id === "oc-apply") {
      if (ocBusy) return;
      const ok = await openModal({
        title: "Apply central config",
        message: `Mount the central opencode config into "${name}". The workshop is briefly stopped and restarted.`,
        confirmLabel: "Apply config",
        danger: true,
      });
      if (!ok) return;
      ocBusy = true;
      btn.disabled = true;
      try {
        const { jobId } = await api("/api/opencode/apply", { method: "POST", body: JSON.stringify({ projectId: pid, name }) });
        renderJobPanel($("#job-panel"), jobId, load);
      } catch (err) { toast(err.message, "error"); }
      finally { ocBusy = false; btn.disabled = false; }
    } else if (btn.id === "squad-install" || btn.id === "squad-update") {
      squadAction("/api/squad/install", btn);
    } else if (btn.id === "squad-remove") {
      const ok = await openModal({
        title: "Remove coding squad",
        message: `Remove the squad agents, command and skills from "${name}"? Files you modified are kept; your own .opencode files are never touched.`,
        confirmLabel: "Remove squad",
        danger: true,
      });
      if (!ok) return;
      squadAction("/api/squad/uninstall", btn);
    }
  });

  let pollTimer = null;
  const schedule = (secs) => {
    clearInterval(pollTimer);
    setJobsInterval(secs);
    pollTimer = setInterval(load, Math.max(2, secs || 5) * 1000);
  };
  load();
  loadDevices();
  api("/api/snapshot")
    .then((snap) => schedule(snap.refreshInterval))
    .catch(() => schedule(5));
};

pages.spawn = () => {
  const selected = [];
  const renderSelected = () => {
    const el = $("#sdk-selected");
    if (!selected.length) { setHTML(el, `<p class="muted">No SDKs selected yet.</p>`); return; }
    setHTML(el, selected.map((s, i) => `
      <div class="sdk-selected-item">
        <span class="chip ${s.name === "opencode" ? "oc" : ""}">${esc(s.name)}</span>
        <input placeholder="channel (default: latest/stable)" aria-label="Channel for ${esc(s.name)}" autocomplete="off" data-chan="${i}" value="${esc(s.channel || "")}">
        <button type="button" class="danger" data-rm="${i}">Remove</button>
      </div>`).join(""));
    el.querySelectorAll("[data-chan]").forEach((inp) => {
      inp.oninput = () => { selected[+inp.dataset.chan].channel = inp.value.trim(); };
    });
    el.querySelectorAll("[data-rm]").forEach((btn) => {
      btn.onclick = () => { selected.splice(+btn.dataset.rm, 1); renderSelected(); };
    });
  };
  const addSdk = (name) => {
    if (selected.some((s) => s.name === name)) { toast(name + " already selected", "error"); return; }
    selected.push({ name, channel: "" });
    renderSelected();
  };
  $("#sdk-add-opencode").onclick = () => addSdk("opencode");

  const searchEl = $("#sdk-search");
  const resultsEl = $("#sdk-results");
  searchEl.setAttribute("role", "combobox");
  searchEl.setAttribute("aria-expanded", "false");
  searchEl.setAttribute("aria-controls", "sdk-results");
  searchEl.setAttribute("aria-autocomplete", "list");
  resultsEl.setAttribute("role", "listbox");
  resultsEl.setAttribute("aria-label", "SDK search results");

  let searchTimer = null;
  let searchAbort = null;
  let searchSeq = 0;
  let activeResult = -1;

  const setActive = (i) => {
    const opts = resultsEl.querySelectorAll('[role="option"]');
    if (!opts.length) return;
    activeResult = Math.max(0, Math.min(opts.length - 1, i));
    opts.forEach((el, j) => {
      const on = j === activeResult;
      el.classList.toggle("active", on);
      el.setAttribute("aria-selected", on ? "true" : "false");
    });
    searchEl.setAttribute("aria-activedescendant", opts[activeResult].id);
    opts[activeResult].scrollIntoView({ block: "nearest" });
  };
  const closeResults = () => {
    activeResult = -1;
    searchEl.setAttribute("aria-expanded", "false");
    searchEl.removeAttribute("aria-activedescendant");
    setHTML(resultsEl, "");
  };
  const renderResults = (sdks) => {
    const list = (sdks || []).slice(0, 12);
    activeResult = -1;
    searchEl.removeAttribute("aria-activedescendant");
    searchEl.setAttribute("aria-expanded", list.length ? "true" : "false");
    setHTML(resultsEl, list.length ? list.map((s, i) => `
      <div class="sdk-result" role="option" id="sdk-opt-${i}" aria-selected="false">
        <strong>${esc(s.name)}</strong>
        <span class="muted">${esc(s.summary || "")}</span>
        <span class="spacer"></span>
        <button type="button" class="secondary" data-add="${esc(s.name)}">Add</button>
      </div>`).join("") : `<p class="muted">No SDKs found.</p>`);
    resultsEl.querySelectorAll("[data-add]").forEach((btn) => {
      btn.onclick = () => addSdk(btn.dataset.add);
    });
  };

  searchEl.oninput = () => {
    clearTimeout(searchTimer);
    searchSeq++;
    if (searchAbort) { searchAbort.abort(); searchAbort = null; }
    const q = searchEl.value.trim();
    if (!q) { closeResults(); return; }
    searchTimer = setTimeout(async () => {
      const seq = ++searchSeq;
      const ctrl = new AbortController();
      searchAbort = ctrl;
      setHTML(resultsEl, `<p class="muted">Searching…</p>`);
      try {
        const { sdks } = await api("/api/sdks/find?q=" + encodeURIComponent(q), { signal: ctrl.signal });
        if (seq !== searchSeq) return;
        renderResults(sdks);
      } catch (err) {
        if (err.name === "AbortError" || seq !== searchSeq) return;
        toast(err.message, "error");
      } finally {
        if (searchAbort === ctrl) searchAbort = null;
      }
    }, 350);
  };
  searchEl.addEventListener("keydown", (e) => {
    const opts = resultsEl.querySelectorAll('[role="option"]');
    if (e.key === "ArrowDown" && opts.length) {
      e.preventDefault();
      setActive(activeResult + 1);
    } else if (e.key === "ArrowUp" && opts.length) {
      e.preventDefault();
      setActive(activeResult <= 0 ? opts.length - 1 : activeResult - 1);
    } else if (e.key === "Enter" && opts.length) {
      e.preventDefault();
      if (activeResult >= 0 && opts[activeResult]) {
        const btn = opts[activeResult].querySelector("[data-add]");
        if (btn) addSdk(btn.dataset.add);
      }
    } else if (e.key === "Escape" && opts.length) {
      e.preventDefault();
      searchSeq++;
      if (searchAbort) { searchAbort.abort(); searchAbort = null; }
      closeResults();
    }
  });

  $("#spawn-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const req = {
      path: $("#spawn-path").value.trim(),
      name: $("#spawn-name").value.trim(),
      base: $("#spawn-base").value.trim(),
      sdks: selected,
      overwrite: $("#spawn-overwrite").checked,
      centralConfig: $("#spawn-central").checked,
      latestOpencode: $("#spawn-latest").checked,
      codingSquad: $("#spawn-squad").checked,
    };
    const submit = $("#spawn-submit");
    submit.disabled = true;
    submit.textContent = "Spawning…";
    const restore = () => { submit.disabled = false; submit.textContent = "Spawn"; };
    try {
      const { jobId } = await api("/api/spawn", { method: "POST", body: JSON.stringify(req) });
      renderJobPanel($("#job-panel"), jobId, (job) => {
        restore();
        if (job.status === "done" && job.result) {
          toast("Workshop spawned", "ok");
          const cmd = `cd "${req.path}" && workshop shell`;
          $("#job-panel").insertAdjacentHTML("beforeend",
            `<p><a class="button primary" href="/w/${esc(job.result.projectId)}/${esc(job.result.name)}">Open workshop</a></p>
             <p class="muted">Shell access: <code>${esc(cmd)}</code> ${copyBtn(cmd)}</p>`);
        }
      });
    } catch (err) {
      toast(err.message, "error");
      restore();
    }
  };
  renderSelected();
};

pages.config = () => {
  let savedValue = null;
  const dirty = () => savedValue !== null && $("#config-editor").value !== savedValue;
  window.addEventListener("beforeunload", (e) => {
    if (dirty()) { e.preventDefault(); e.returnValue = ""; }
  });
  const setBlocked = (blocked) => {
    $("#config-editor").disabled = blocked;
    $("#config-save").disabled = blocked;
  };
  const load = async () => {
    try {
      const data = await api("/api/opencode/config");
      $("#config-path").textContent = data.path;
      $("#config-editor").value = data.config;
      savedValue = data.config;
      $("#config-meta").textContent =
        (data.exists ? "Existing config loaded." : "No config yet — a starter template is shown.") +
        (data.latest ? ` Latest opencode on npm: ${data.latest}.` : "");
      $("#config-error").classList.add("hidden");
      setBlocked(false);
    } catch (err) {
      if (err.status === 422 && err.data && err.data.invalid) {
        $("#config-error").textContent =
          "The stored config is not valid JSON. It is hidden to protect API keys. Fix the file on disk, then reload.";
        $("#config-error").classList.remove("hidden");
        $("#config-editor").value = "";
        savedValue = null;
        setBlocked(true);
        return;
      }
      toast(err.message, "error");
    }
  };
  $("#config-save").onclick = async () => {
    try {
      JSON.parse($("#config-editor").value);
    } catch (err) {
      $("#config-error").textContent = `Invalid JSON: ${err.message}`;
      $("#config-error").classList.remove("hidden");
      return;
    }
    const btn = $("#config-save");
    btn.disabled = true;
    btn.textContent = "Saving…";
    try {
      await api("/api/opencode/config", { method: "PUT", body: JSON.stringify({ config: $("#config-editor").value }) });
      $("#config-error").classList.add("hidden");
      toast("Config saved. Mounted workshops pick it up immediately.", "ok");
      await load();
    } catch (err) {
      $("#config-error").textContent = err.message;
      $("#config-error").classList.remove("hidden");
    } finally { btn.disabled = false; btn.textContent = "Save"; }
  };
  $("#config-reload").onclick = async () => {
    if (dirty()) {
      const ok = await openModal({
        title: "Discard unsaved changes?",
        message: "The editor has unsaved edits. Reloading replaces them with the stored config.",
        confirmLabel: "Discard and reload",
        danger: true,
      });
      if (!ok) return;
    }
    load();
  };
  $("#config-squad-all").onclick = async () => {
    const ok = await openModal({
      title: "Install coding squad on all workshops",
      message: "Write the squad agents, /squad command and coding skills into the project folder of every workshop with the opencode SDK. No workshop is stopped; restart opencode inside each workshop to load the squad.",
      confirmLabel: "Install on all",
    });
    if (!ok) return;
    const btn = $("#config-squad-all");
    btn.disabled = true;
    try {
      const { jobId } = await api("/api/squad/install", { method: "POST", body: JSON.stringify({ all: true }) });
      renderJobPanel($("#job-panel"), jobId);
    } catch (err) { toast(err.message, "error"); }
    finally { btn.disabled = false; }
  };
  $("#config-apply-all").onclick = async () => {
    const ok = await openModal({
      title: "Apply config to all workshops",
      message: "Mount this config into every workshop with the opencode SDK. Running workshops are briefly stopped and restarted.",
      confirmLabel: "Apply to all",
      danger: true,
    });
    if (!ok) return;
    const btn = $("#config-apply-all");
    btn.disabled = true;
    try {
      const { jobId } = await api("/api/opencode/apply", { method: "POST", body: JSON.stringify({ all: true }) });
      renderJobPanel($("#job-panel"), jobId);
    } catch (err) { toast(err.message, "error"); }
    finally { btn.disabled = false; }
  };
  load();
};

pages.settings = () => {
  let baseline = null;
  const fields = () => ({
    "refresh-interval": $("#set-refresh").value,
    "git-enabled": String($("#set-git").checked),
    "lxd-enabled": String($("#set-lxd").checked),
    "user": $("#set-user").value,
    "opencode-config-dir": $("#set-ocdir").value,
    "spawn-root": $("#set-spawnroot").value,
    "auth-token": $("#set-token").value,
  });
  const dirty = () => baseline !== null && JSON.stringify(fields()) !== baseline;
  window.addEventListener("beforeunload", (e) => {
    if (dirty()) { e.preventDefault(); e.returnValue = ""; }
  });
  const load = async () => {
    try {
      const { settings } = await api("/api/settings");
      $("#set-refresh").value = settings.refreshInterval;
      $("#set-git").checked = settings.gitEnabled;
      $("#set-lxd").checked = settings.lxdEnabled;
      $("#set-user").value = settings.user;
      $("#set-ocdir").value = settings.opencodeConfigDir;
      $("#set-spawnroot").value = settings.spawnRoot;
      $("#set-token").value = "";
      $("#set-token").placeholder = settings.authTokenSet ? "set (enter to replace)" : "not set";
      baseline = JSON.stringify(fields());
      setHTML($("#readonly-info"),
        `Port: <code>${esc(settings.port)}</code> · workshopd socket: <code>${esc(settings.workshopSocket)}</code> · LXD socket: <code>${esc(settings.lxdSocket)}</code><br>` +
        (settings.inSnap ? "Running as a snap." : "Running outside a snap (env vars WS_* apply; saving is disabled)."));
    } catch (err) { toast(err.message, "error"); }
  };
  $("#settings-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const body = {
      "refresh-interval": $("#set-refresh").value.trim(),
      "git-enabled": String($("#set-git").checked),
      "lxd-enabled": String($("#set-lxd").checked),
      "user": $("#set-user").value.trim(),
      "opencode-config-dir": $("#set-ocdir").value.trim(),
      "spawn-root": $("#set-spawnroot").value.trim(),
    };
    if ($("#set-token").value) body["auth-token"] = $("#set-token").value;
    const btn = ev.submitter || $('#settings-form button[type="submit"]');
    if (btn) { btn.disabled = true; btn.textContent = "Saving…"; }
    try {
      await api("/api/settings", { method: "PUT", body: JSON.stringify(body) });
      $("#set-token").value = "";
      $("#set-token").placeholder = "set (enter to replace)";
      baseline = JSON.stringify(fields());
      toast("Saved. Restart to apply: sudo snap restart workshop-spawner", "ok", {
        label: "Copy command",
        fn: () => navigator.clipboard.writeText("sudo snap restart workshop-spawner")
          .then(() => toast("Copied", "ok")),
      });
    } catch (err) { toast(err.message, "error"); }
    finally { if (btn) { btn.disabled = false; btn.textContent = "Save"; } }
  };
  load();
};

const page = document.body.dataset.page;
const themeToggle = $("#theme-toggle");
const setTheme = (t, persist) => {
  document.documentElement.dataset.theme = t;
  if (persist) localStorage.setItem("ws_theme", t);
  const label = t === "dark" ? "Switch to light theme" : "Switch to dark theme";
  themeToggle.setAttribute("aria-label", label);
  themeToggle.title = label;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.content = t === "dark" ? "#101418" : "#f7f8f9";
};
setTheme(document.documentElement.dataset.theme === "dark" ? "dark" : "light", false);
themeToggle.onclick = () => setTheme(document.documentElement.dataset.theme === "dark" ? "light" : "dark", true);
matchMedia("(prefers-color-scheme: dark)").addEventListener("change", (e) => {
  if (!localStorage.getItem("ws_theme")) setTheme(e.matches ? "dark" : "light", false);
});
const pageTitles = { inventory: "Workshops", spawn: "Spawn a workshop", config: "opencode config", settings: "Settings" };
const pageTitle = page === "detail" ? (document.body.dataset.name || "Workshop") : pageTitles[page];
if (pageTitle) document.title = pageTitle + " · Workshop Spawner";
document.querySelectorAll("nav a").forEach((a) => {
  const active = a.dataset.nav === page;
  a.classList.toggle("active", active);
  if (active) a.setAttribute("aria-current", "page");
  else a.removeAttribute("aria-current");
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "/" || e.ctrlKey || e.metaKey || e.altKey) return;
  const tag = document.activeElement && document.activeElement.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
  const s = $("#search");
  if (s) { e.preventDefault(); s.focus(); }
});
$("#jobs-badge").onclick = openJobsPanel;
$("#jobs-close").onclick = closeJobsPanel;
$("#jobs-backdrop").addEventListener("click", (e) => { if (e.target === e.currentTarget) closeJobsPanel(); });
$("#jobs-list").addEventListener("click", async (e) => {
  const btn = e.target.closest("[data-cancel-job]");
  if (!btn) return;
  const id = btn.dataset.cancelJob;
  if (cancellingJobs.has(id)) return;
  cancellingJobs.add(id);
  btn.disabled = true;
  try {
    await api("/api/jobs/" + encodeURIComponent(id) + "/cancel", { method: "POST", body: "{}" });
    await refreshJobs();
  } catch (err) {
    toast(err.message, "error");
  } finally {
    cancellingJobs.delete(id);
    renderJobsPanel();
  }
});
startJobsPoller();
if (pages[page]) pages[page]();
