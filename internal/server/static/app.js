"use strict";

const $ = (sel) => document.querySelector(sel);
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({
  "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;"
}[c]));

function csrf() {
  const m = document.cookie.match(/(?:^|;\s*)csrf_token=([^;]+)/);
  return m ? m[1] : "";
}

async function api(path, opts = {}) {
  const headers = { "X-CSRF-Token": csrf(), ...(opts.headers || {}) };
  if (opts.body !== undefined) headers["Content-Type"] = "application/json";
  const token = localStorage.getItem("ws_token");
  if (token) headers["Authorization"] = "Bearer " + token;
  const rsp = await fetch(path, { ...opts, headers });
  if (rsp.status === 401) {
    const t = window.prompt("This dashboard requires an auth token (snap set workshop-spawner auth-token=...):");
    if (t) { localStorage.setItem("ws_token", t); location.reload(); }
    throw new Error("authentication required");
  }
  let data = {};
  try { data = await rsp.json(); } catch { /* non-JSON */ }
  if (!rsp.ok || data.ok === false) throw new Error(data.error || rsp.statusText);
  return data;
}

let toastTimer;
function toast(msg, kind = "ok") {
  const el = $("#toast");
  el.textContent = msg;
  el.className = kind;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add("hidden"), 5000);
}

function relTime(iso) {
  if (!iso || iso.startsWith("0001-")) return "—";
  const d = new Date(iso);
  const secs = Math.floor((Date.now() - d.getTime()) / 1000);
  if (secs < 60) return "just now";
  if (secs < 3600) return Math.floor(secs / 60) + "m ago";
  if (secs < 86400) return Math.floor(secs / 3600) + "h ago";
  return Math.floor(secs / 86400) + "d ago";
}

function fmtBytes(n) {
  if (!n) return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return n.toFixed(n >= 100 || i === 0 ? 0 : 1) + " " + units[i];
}

function statusBadge(status) {
  const cls = (status === "Running" || status === "Ready") ? "running" : status === "Stopped" ? "stopped" : "other";
  return `<span class="badge ${cls}">${esc(status)}</span>`;
}

function sdkChips(sdks) {
  return (sdks || []).filter((s) => s.name !== "system").map((s) =>
    `<span class="chip ${s.name === "opencode" ? "oc" : ""}">${esc(s.name)}</span>`).join("");
}

function copyBtn(text) {
  return `<button class="copy" data-copy="${esc(text)}" title="Copy path">copy</button>`;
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

function renderJobPanel(panel, jobId, onDone) {
  panel.classList.remove("hidden");
  const poll = async () => {
    try {
      const { job } = await api("/api/jobs/" + encodeURIComponent(jobId));
      let html = `<h2>Job: ${esc(job.kind)} <span class="badge ${job.status === "done" ? "ok" : job.status === "error" ? "err" : "warn"}">${esc(job.status)}</span></h2>`;
      for (const step of job.steps) {
        html += `<div class="step ${esc(step.status)}"><span class="dot"></span><strong>${esc(step.name)}</strong><span class="muted">${esc(step.detail || "")}</span></div>`;
      }
      if (job.error) html += `<div class="banner error">${esc(job.error)}</div>`;
      panel.innerHTML = html;
      if (job.status === "running") setTimeout(poll, 1500);
      else if (onDone) onDone(job);
    } catch (err) {
      panel.innerHTML = `<div class="banner error">${esc(err.message)}</div>`;
    }
  };
  poll();
}

function renderChangePanel(panel, changeId, onDone) {
  panel.classList.remove("hidden");
  const poll = async () => {
    try {
      const { change } = await api("/api/changes/" + encodeURIComponent(changeId));
      let html = `<h2>${esc(change.summary || change.kind)} <span class="badge ${change.ready ? (change.err ? "err" : "ok") : "warn"}">${esc(change.status)}</span></h2>`;
      for (const task of change.tasks || []) {
        const p = task.progress || {};
        const pct = p.total > 0 ? Math.round((p.done / p.total) * 100) : (task.status === "Done" ? 100 : 0);
        html += `<div class="step"><strong>${esc(task.summary || task.kind)}</strong></div>`;
        html += `<div class="progress"><div style="width:${pct}%"></div></div>`;
        if (task.log && task.log.length) {
          html += `<div class="log">${esc(task.log.slice(-8).join("\n"))}</div>`;
        }
      }
      if (change.err) html += `<div class="banner error">${esc(change.err)}</div>`;
      if (!change.ready) {
        html += `<button class="danger" id="abort-change">Abort</button>`;
      }
      panel.innerHTML = html;
      const abortBtn = $("#abort-change");
      if (abortBtn) abortBtn.onclick = async () => {
        try { await api("/api/changes/" + encodeURIComponent(changeId) + "/abort", { method: "POST", body: "{}" }); }
        catch (err) { toast(err.message, "error"); }
      };
      if (!change.ready) setTimeout(poll, 1500);
      else {
        if (change.err) toast("Operation failed: " + change.err, "error");
        else toast("Operation completed", "ok");
        if (onDone) onDone(change);
      }
    } catch (err) {
      panel.innerHTML = `<div class="banner error">${esc(err.message)}</div>`;
    }
  };
  poll();
}

const pages = {};

pages.inventory = () => {
  let snapshot = null;
  let pollTimer = null;
  const schedule = () => {
    clearInterval(pollTimer);
    const secs = Math.max(2, snapshot && snapshot.refreshInterval ? snapshot.refreshInterval : 5);
    pollTimer = setInterval(load, secs * 1000);
  };
  const load = async () => {
    try {
      snapshot = await api("/api/snapshot");
      render();
      schedule();
    } catch (err) {
      $("#daemon-error").textContent = err.message;
      $("#daemon-error").classList.remove("hidden");
    }
  };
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

    const q = $("#search").value.toLowerCase();
    const filter = $("#status-filter").value;
    const entries = (snapshot.entries || []).filter((e) => {
      if (filter && e.status !== filter) return false;
      if (q && !(e.name.toLowerCase().includes(q) || e.projectPath.toLowerCase().includes(q))) return false;
      return true;
    });
    const tbody = $("#workshops tbody");
    tbody.innerHTML = entries.map((e) => {
      let oc = "—";
      if (e.opencode) {
        const o = e.opencode;
        if (o.installed && o.latest && !o.upToDate) {
          oc = `<span class="badge warn" title="latest: ${esc(o.latest)}">${esc(o.installed)} &uarr;</span>`;
        } else if (o.installed) {
          oc = `<span class="badge ok">${esc(o.installed)}</span>`;
        } else if (o.error) {
          oc = `<span class="badge err" title="${esc(o.error)}">?</span>`;
        }
        if (o.configSource && !o.centralized) oc += ` <span class="badge warn" title="config: ${esc(o.configSource)}">cfg</span>`;
      }
      let git = "—";
      if (e.git && e.git.ok) {
        git = `<span class="chip">${esc(e.git.branch)}${e.git.dirty ? " *" : ""}</span>`;
      } else if (e.git && e.git.error) {
        git = `<span class="badge warn" title="${esc(e.git.error)}">git?</span>`;
      }
      let res = "—";
      if (e.stats && e.running) {
        res = `${fmtBytes(e.stats.memUsage)} · ${e.stats.cpuPercent.toFixed(0)}%`;
      }
      return `<tr>
        <td><a href="/w/${esc(e.projectId)}/${esc(e.name)}"><strong>${esc(e.name)}</strong></a><br>
          <button class="link shell-btn" data-terminal="${esc(e.projectId)}/${esc(e.name)}">Open terminal</button></td>
        <td class="folder" title="${esc(e.projectPath)}">${esc(e.projectPath)} ${copyBtn(e.projectPath)}</td>
        <td>${statusBadge(e.status)}</td>
        <td>${sdkChips(e.sdks)}</td>
        <td>${oc}</td>
        <td>${git}</td>
        <td class="muted">${res}</td>
        <td class="muted">${e.stats ? relTime(e.stats.lastUsedAt) : "—"}</td>
      </tr>`;
    }).join("");
    $("#empty").classList.toggle("hidden", entries.length > 0);
    $("#empty").textContent = snapshot.daemonError
      ? "Cannot reach workshopd. Check the error above, then: sudo snap restart workshop-spawner"
      : "No workshops match. Spawn one, or clear the search and filters.";
    $("#workshops").classList.toggle("hidden", entries.length === 0);

    const orphans = snapshot.orphans || [];
    $("#orphans-section").classList.toggle("hidden", orphans.length === 0);
    $("#orphans").innerHTML = orphans.map((o) =>
      `<li><code>${esc(o.instance)}</code> ${statusBadge(o.status)} <span class="muted">created ${relTime(o.createdAt)}</span></li>`).join("");
  };
  $("#search").oninput = render;
  $("#status-filter").onchange = render;
  $("#refresh-now").onclick = async () => {
    try {
      snapshot = await api("/api/refresh", { method: "POST", body: "{}" });
      render();
      schedule();
      toast("Inventory refreshed", "ok");
    } catch (err) { toast(err.message, "error"); }
  };
  $("#btn-apply-all").onclick = async () => {
    if (!confirm("Mount the central opencode config into ALL workshops with the opencode SDK? Running workshops are briefly stopped and restarted.")) return;
    try {
      const { jobId } = await api("/api/opencode/apply", { method: "POST", body: JSON.stringify({ all: true }) });
      renderJobPanel($("#job-panel"), jobId, load);
    } catch (err) { toast(err.message, "error"); }
  };
  $("#btn-upgrade-all").onclick = async () => {
    if (!confirm("Upgrade opencode to the latest version in ALL running workshops?")) return;
    try {
      const { jobId } = await api("/api/opencode/upgrade", { method: "POST", body: JSON.stringify({ all: true }) });
      renderJobPanel($("#job-panel"), jobId, load);
    } catch (err) { toast(err.message, "error"); }
  };
  load();
};

pages.detail = () => {
  const pid = document.body.dataset.pid;
  const name = document.body.dataset.name;
  let entry = null;

  const load = async () => {
    try {
      const data = await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}`);
      entry = data.entry;
      render(data);
    } catch (err) {
      $("#detail-header").innerHTML = `<div class="banner error">${esc(err.message)}</div>`;
    }
  };

  const render = (data) => {
    const e = data.entry;
    $("#detail-header").innerHTML = `
      <h1>${esc(e.name)} ${statusBadge(e.status)}</h1>
      <p class="muted"><code>${esc(e.projectPath)}</code> ${copyBtn(e.projectPath)}</p>` +
      (!e.launched ? `<div class="banner warn">This workshop is not launched. The definition file is kept on disk, so <strong>Launch</strong> recreates the environment from scratch. To remove it from the list entirely, delete its definition file (workshop.yaml or .workshop/${esc(e.name)}.yaml) in the project folder.</div>` : "");

    const actions = [];
    if (e.running) actions.push("stop", "refresh", "restore");
    else if (e.launched) actions.push("start");
    else actions.push("launch");
    if (e.launched) actions.push("remove");
    $("#detail-actions").innerHTML =
      `<button class="secondary" data-terminal="${esc(pid)}/${esc(name)}">Open terminal</button>` +
      actions.map((a) =>
        `<button data-action="${a}" class="${a === "remove" ? "danger" : a === "stop" ? "secondary" : "primary"}">${a[0].toUpperCase() + a.slice(1)}</button>`).join("");
    document.querySelectorAll("[data-action]").forEach((btn) => {
      btn.onclick = async () => {
        const action = btn.dataset.action;
        let confirmName = "";
        if (action === "remove") {
          confirmName = window.prompt(`Type the workshop name "${name}" to confirm removal:`);
          if (confirmName !== name) return;
        } else if (!confirm(`Run "${action}" on ${name}?`)) return;
        try {
          const { changeId } = await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/actions`, {
            method: "POST", body: JSON.stringify({ action, confirm: confirmName }),
          });
          renderChangePanel($("#change-panel"), changeId, load);
        } catch (err) { toast(err.message, "error"); }
      };
    });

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
    }
    if (e.notes && e.notes.length) {
      kv.push(["Notes", e.notes.join(" · ")]);
    }
    $("#info-section").innerHTML = `<h2>Details</h2><dl class="kv">${kv.map(([k, v]) =>
      `<dt>${esc(k)}</dt><dd>${esc(v)}</dd>`).join("")}</dl>`;

    const ocSection = $("#oc-section");
    if (e.opencode) {
      const o = e.opencode;
      ocSection.innerHTML = `
        <h2>opencode</h2>
        <dl class="kv">
          <dt>Installed</dt><dd>${esc(o.installed || "unknown")}</dd>
          <dt>Latest</dt><dd>${esc(o.latest || "unknown")}</dd>
          <dt>Up to date</dt><dd>${o.upToDate ? '<span class="badge ok">yes</span>' : '<span class="badge warn">no</span>'}</dd>
          <dt>Config source</dt><dd>${esc(o.configSource || "SDK default")} ${o.centralized ? '<span class="badge ok">centralized</span>' : o.configSource ? '<span class="badge warn">not central</span>' : ""}</dd>
        </dl>
        ${o.error ? `<div class="banner warn">${esc(o.error)}</div>` : ""}
        <div class="toolbar" style="margin-top:12px">
          <button id="oc-upgrade" class="primary">Update opencode</button>
          <button id="oc-apply" class="secondary">Apply central config</button>
        </div>`;
      $("#oc-upgrade").onclick = async () => {
        try {
          const { jobId } = await api("/api/opencode/upgrade", { method: "POST", body: JSON.stringify({ projectId: pid, name }) });
          renderJobPanel($("#job-panel"), jobId, load);
        } catch (err) { toast(err.message, "error"); }
      };
      $("#oc-apply").onclick = async () => {
        if (!confirm("Mount the central config? The workshop is briefly stopped and restarted.")) return;
        try {
          const { jobId } = await api("/api/opencode/apply", { method: "POST", body: JSON.stringify({ projectId: pid, name }) });
          renderJobPanel($("#job-panel"), jobId, load);
        } catch (err) { toast(err.message, "error"); }
      };
    } else {
      ocSection.innerHTML = `<h2>opencode</h2><p class="muted">This workshop does not include the opencode SDK.</p>`;
    }

    let sdksHtml = "<h2>SDKs</h2>";
    if (!(e.sdks || []).length) sdksHtml += `<p class="muted">None.</p>`;
    for (const s of e.sdks || []) {
      sdksHtml += `<div class="panel"><h3 style="margin-top:0">${esc(s.name)} ${s.version ? esc(s.version) : ""} <span class="muted">${esc(s.channel || "")}</span></h3>`;
      if (s.health) sdksHtml += `<p>Health: <span class="badge ${s.health.code === "ok" || !s.health.code ? "ok" : "warn"}">${esc(s.health.message || s.health.code || "ok")}</span></p>`;
      if ((s.mounts || []).length) {
        sdksHtml += `<table><thead><tr><th>Mount plug</th><th>Host source</th><th>Target</th></tr></thead><tbody>` +
          s.mounts.map((m) => `<tr><td>${esc(m.plug.plug)}</td><td class="folder">${esc(m.hostSource || m.workshopSource || "—")}</td><td class="folder">${esc(m.workshopTarget)}</td></tr>`).join("") +
          `</tbody></table>`;
      }
      if ((s.tunnels || []).length) {
        sdksHtml += `<table><thead><tr><th>Tunnel</th><th>From</th><th>To</th></tr></thead><tbody>` +
          s.tunnels.map((t) => `<tr><td>${esc(t.plug.plug)}</td><td>${esc(t.from.protocol)}://${esc(t.from.host || "")}${t.from.port ? ":" + t.from.port : ""}${esc(t.from.path || "")}</td><td>${esc(t.to.protocol)}://${esc(t.to.host || "")}${t.to.port ? ":" + t.to.port : ""}${esc(t.to.path || "")}</td></tr>`).join("") +
          `</tbody></table>`;
      }
      sdksHtml += `</div>`;
    }
    $("#sdks-section").innerHTML = sdksHtml;

    if (data.definition) {
      $("#definition-section").classList.remove("hidden");
      $("#definition-content").textContent = data.definition;
    }
  };

  const loadDevices = async () => {
    const listEl = $("#devices-list");
    const serialsEl = $("#serials-list");
    try {
      const data = await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices`);
      const devs = data.devices || [];
      if (!devs.length) {
        listEl.innerHTML = `<p class="muted">No passthrough devices configured.</p>`;
      } else {
        listEl.innerHTML = `<div class="table-wrap"><table><thead><tr><th>Device</th><th>Type</th><th>Match / source</th><th>Boot</th><th></th></tr></thead><tbody>` +
          devs.map((d) => {
            const a = d.attrs || {};
            const match = a.source || [a.subsystem && "subsystem:" + a.subsystem, a.vendorid && "vendor:" + a.vendorid, a.productid && "product:" + a.productid].filter(Boolean).join(" ") || "—";
            const safety = d.passthrough
              ? (d.bootSafe ? `<span class="badge ok">safe</span>` : `<span class="badge err">blocks boot</span>`)
              : `<span class="muted">workshop</span>`;
            let buttons = "";
            if (d.passthrough && !d.bootSafe) buttons += `<button class="secondary" data-safe="${esc(d.name)}">Make boot-safe</button> `;
            if (d.passthrough) buttons += `<button class="danger" data-detach="${esc(d.name)}">Detach</button>`;
            return `<tr><td><code>${esc(d.name)}</code></td><td>${esc(a.type || "?")}</td><td class="folder">${esc(match)}</td><td>${safety}</td><td>${buttons}</td></tr>`;
          }).join("") + `</tbody></table></div>`;
      }
      const serials = data.serials || [];
      if (!serials.length) {
        serialsEl.innerHTML = `<p class="muted">No serial devices currently plugged into the host (ttyUSB / ttyACM).</p>`;
      } else {
        serialsEl.innerHTML = serials.map((s) => `
          <div class="sdk-result">
            <code>${esc(s.path)}</code>
            <span class="muted">${esc(s.model || "")}${s.vendorId ? " (" + esc(s.vendorId) + ":" + esc(s.productId) + ")" : ""}</span>
            ${s.byId ? `<span class="muted" title="${esc(s.byId)}">by-id</span>` : ""}
            <span class="spacer"></span>
            <button class="primary" data-attach="${esc(s.path)}">Attach</button>
          </div>`).join("");
      }
    } catch (err) {
      listEl.innerHTML = `<div class="banner warn">${esc(err.message)}</div>`;
      serialsEl.innerHTML = "";
    }
  };

  $("#devices-section").addEventListener("click", async (e) => {
    const attach = e.target.closest("[data-attach]");
    const detach = e.target.closest("[data-detach]");
    const safe = e.target.closest("[data-safe]");
    try {
      if (attach) {
        await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices/attach`, {
          method: "POST", body: JSON.stringify({ path: attach.dataset.attach }),
        });
        toast("Device attached (hotplug, boot-safe)", "ok");
      } else if (detach) {
        if (!confirm(`Detach device "${detach.dataset.detach}"?`)) return;
        await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices/detach`, {
          method: "POST", body: JSON.stringify({ device: detach.dataset.detach }),
        });
        toast("Device detached", "ok");
      } else if (safe) {
        await api(`/api/workshops/${encodeURIComponent(pid)}/${encodeURIComponent(name)}/devices/make-safe`, {
          method: "POST", body: JSON.stringify({ device: safe.dataset.safe }),
        });
        toast("Device is now boot-safe", "ok");
      } else return;
      loadDevices();
    } catch (err) {
      toast(err.message, "error");
    }
  });

  load();
  loadDevices();
  setInterval(load, 10000);
};

pages.spawn = () => {
  const selected = [];
  const renderSelected = () => {
    const el = $("#sdk-selected");
    if (!selected.length) { el.innerHTML = `<p class="muted">No SDKs selected yet.</p>`; return; }
    el.innerHTML = selected.map((s, i) => `
      <div class="sdk-selected-item">
        <span class="chip ${s.name === "opencode" ? "oc" : ""}">${esc(s.name)}</span>
        <input placeholder="channel (default: latest/stable)" data-chan="${i}" value="${esc(s.channel || "")}">
        <button type="button" class="danger" data-rm="${i}">Remove</button>
      </div>`).join("");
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

  let searchTimer;
  $("#sdk-search").oninput = () => {
    clearTimeout(searchTimer);
    const q = $("#sdk-search").value.trim();
    if (!q) { $("#sdk-results").innerHTML = ""; return; }
    searchTimer = setTimeout(async () => {
      try {
        const { sdks } = await api("/api/sdks/find?q=" + encodeURIComponent(q));
        $("#sdk-results").innerHTML = (sdks || []).slice(0, 12).map((s) => `
          <div class="sdk-result">
            <strong>${esc(s.name)}</strong>
            <span class="muted">${esc(s.summary || "")}</span>
            <span class="spacer"></span>
            <button type="button" class="secondary" data-add="${esc(s.name)}">Add</button>
          </div>`).join("") || `<p class="muted">No SDKs found.</p>`;
        document.querySelectorAll("[data-add]").forEach((btn) => {
          btn.onclick = () => addSdk(btn.dataset.add);
        });
      } catch (err) { toast(err.message, "error"); }
    }, 350);
  };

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
    };
    $("#spawn-submit").disabled = true;
    try {
      const { jobId } = await api("/api/spawn", { method: "POST", body: JSON.stringify(req) });
      renderJobPanel($("#job-panel"), jobId, (job) => {
        $("#spawn-submit").disabled = false;
        if (job.status === "done" && job.result) {
          toast("Workshop spawned", "ok");
          $("#job-panel").insertAdjacentHTML("beforeend",
            `<p><a class="button primary" href="/w/${esc(job.result.projectId)}/${esc(job.result.name)}">Open workshop</a></p>
             <p class="muted">Shell access: <code>cd ${esc(req.path)} && workshop shell</code></p>`);
        }
      });
    } catch (err) {
      toast(err.message, "error");
      $("#spawn-submit").disabled = false;
    }
  };
  renderSelected();
};

pages.config = () => {
  const load = async () => {
    try {
      const data = await api("/api/opencode/config");
      $("#config-path").textContent = data.path;
      $("#config-editor").value = data.config;
      $("#config-meta").textContent =
        (data.exists ? "Existing config loaded." : "No config yet — a starter template is shown.") +
        (data.latest ? ` Latest opencode on npm: ${data.latest}.` : "");
      $("#config-error").classList.add("hidden");
    } catch (err) { toast(err.message, "error"); }
  };
  $("#config-save").onclick = async () => {
    try {
      await api("/api/opencode/config", { method: "PUT", body: JSON.stringify({ config: $("#config-editor").value }) });
      $("#config-error").classList.add("hidden");
      toast("Config saved. Mounted workshops pick it up immediately.", "ok");
      load();
    } catch (err) {
      $("#config-error").textContent = err.message;
      $("#config-error").classList.remove("hidden");
    }
  };
  $("#config-reload").onclick = load;
  $("#config-apply-all").onclick = async () => {
    if (!confirm("Mount this config into ALL workshops with the opencode SDK? Running workshops are briefly stopped and restarted.")) return;
    try {
      const { jobId } = await api("/api/opencode/apply", { method: "POST", body: JSON.stringify({ all: true }) });
      renderJobPanel($("#job-panel"), jobId);
    } catch (err) { toast(err.message, "error"); }
  };
  load();
};

pages.settings = () => {
  const load = async () => {
    try {
      const { settings } = await api("/api/settings");
      $("#set-refresh").value = settings.refreshInterval;
      $("#set-git").checked = settings.gitEnabled;
      $("#set-lxd").checked = settings.lxdEnabled;
      $("#set-user").value = settings.user;
      $("#set-ocdir").value = settings.opencodeConfigDir;
      $("#set-spawnroot").value = settings.spawnRoot;
      $("#set-token").placeholder = settings.authTokenSet ? "set (enter to replace)" : "not set";
      $("#readonly-info").innerHTML =
        `Port: <code>${esc(settings.port)}</code> · workshopd socket: <code>${esc(settings.workshopSocket)}</code> · LXD socket: <code>${esc(settings.lxdSocket)}</code><br>` +
        (settings.inSnap ? "Running as a snap." : "Running outside a snap (env vars WS_* apply; saving is disabled).");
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
    try {
      await api("/api/settings", { method: "PUT", body: JSON.stringify(body) });
      toast("Saved. Restart to apply: sudo snap restart workshop-spawner", "ok");
    } catch (err) { toast(err.message, "error"); }
  };
  load();
};

const page = document.body.dataset.page;
document.querySelectorAll("nav a").forEach((a) => {
  if (a.dataset.nav === page) a.classList.add("active");
});
if (pages[page]) pages[page]();
