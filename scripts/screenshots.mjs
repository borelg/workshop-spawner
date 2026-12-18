// Render the README screenshots from the demo server (make demo) through the
// Chrome DevTools protocol, so interactive states (selection, search, jobs
// panel) can be captured. Needs google-chrome and Node 22+ (global WebSocket).
// usage: node scripts/screenshots.mjs [outdir]   (default docs/screenshots)
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const OUT = process.argv[2] || "docs/screenshots";
const BASE = "http://127.0.0.1:8490";
const PORT = 9333;
const prof = fs.mkdtempSync(path.join(os.tmpdir(), "ws-shots-"));
const chrome = spawn("google-chrome", ["--headless=new", "--disable-gpu", "--hide-scrollbars",
  `--remote-debugging-port=${PORT}`, `--user-data-dir=${prof}`, "about:blank"], { stdio: "ignore" });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let ver;
for (let i = 0; i < 50 && !ver; i++) {
  try { ver = await (await fetch(`http://127.0.0.1:${PORT}/json/version`)).json(); } catch { await sleep(200); }
}
const target = await (await fetch(`http://127.0.0.1:${PORT}/json/new?about:blank`, { method: "PUT" })).json();
const ws = new WebSocket(target.webSocketDebuggerUrl);
await new Promise((r) => ws.addEventListener("open", r));
let seq = 0;
const pending = new Map();
ws.addEventListener("message", (ev) => {
  const m = JSON.parse(ev.data);
  if (m.id && pending.has(m.id)) { pending.get(m.id)(m); pending.delete(m.id); }
});
const send = (method, params = {}) => new Promise((resolve, reject) => {
  const id = ++seq;
  pending.set(id, (m) => (m.error ? reject(new Error(method + ": " + m.error.message)) : resolve(m.result)));
  ws.send(JSON.stringify({ id, method, params }));
});
const js = async (expr) => {
  const r = await send("Runtime.evaluate", { expression: `(async () => { ${expr} })()`, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error("js: " + JSON.stringify(r.exceptionDetails).slice(0, 400));
  return r.result.value;
};
const setup = async (theme, height) => {
  await send("Emulation.setDeviceMetricsOverride", { width: 1440, height, deviceScaleFactor: 2, mobile: false });
  await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-color-scheme", value: theme }] });
};
const go = async (url, theme) => {
  await send("Page.navigate", { url: BASE + url });
  await sleep(600);
  await js(`localStorage.setItem("ws_theme", ${JSON.stringify(theme)}); location.reload();`).catch(() => {});
  await sleep(1500);
};
const shot = async (name) => {
  const { data } = await send("Page.captureScreenshot", { format: "png" });
  fs.writeFileSync(path.join(OUT, name), Buffer.from(data, "base64"));
  console.log("wrote", name);
};
const post = (p, body) => `await fetch(${JSON.stringify(p)}, {method: "POST", headers: {"Content-Type": "application/json",
  "X-CSRF-Token": document.querySelector('meta[name="csrf-token"]').content}, body: JSON.stringify(${JSON.stringify(body)})}).then((r) => r.json())`;

try {
  await send("Page.enable");
  await send("Runtime.enable");

  // 1. Inventory hero: two workshops selected, bulk buttons scoped to them.
  await setup("dark", 820);
  await go("/", "dark");
  await js(`for (const k of ["p1/edge-gateway", "p2/ml-playground"]) {
      const cb = document.querySelector('input[data-select="' + k + '"]');
      cb.checked = true; cb.dispatchEvent(new Event("change", { bubbles: true }));
    }`);
  await sleep(300);
  await shot("inventory-dark.png");

  // 2. Spawn wizard mid-search with SDKs picked.
  await setup("dark", 1130);
  await go("/spawn", "dark");
  await js(`const set = (id, v) => { const el = document.getElementById(id); el.value = v; el.dispatchEvent(new Event("input", { bubbles: true })); };
    set("spawn-path", "/home/gabri/projects/robot-arm");
    set("spawn-name", "dev");
    document.getElementById("sdk-add-opencode").click();
    set("sdk-search", "py");
    await new Promise((r) => setTimeout(r, 900));
    const add = [...document.querySelectorAll("#sdk-results button")].find((b) => b.closest(".sdk-result")?.textContent.includes("python"));
    if (add) add.click();`);
  await sleep(300);
  await shot("spawn-dark.png");

  // 3. Jobs panel: a spawn plus a scoped opencode update, opened from any page.
  await setup("dark", 900);
  await go("/", "dark");
  const r1 = await js(`return ${post("/api/opencode/upgrade", { targets: [{ projectId: "p1", name: "edge-gateway" }, { projectId: "p2", name: "ml-playground" }] })};`);
  const r3 = await js(`return ${post("/api/opencode/apply", { targets: [{ projectId: "p1", name: "edge-gateway" }] })};`);
  console.log("jobs:", JSON.stringify(r1), JSON.stringify(r3));
  await sleep(4000);
  await js(`await refreshJobs(); openJobsPanel();`);
  await sleep(600);
  const rect = await js(`const r = document.querySelector(".jobs-modal").getBoundingClientRect(); return {x: r.x, y: r.y, w: r.width, h: r.height};`);
  const pad = 32;
  const { data } = await send("Page.captureScreenshot", { format: "png",
    clip: { x: rect.x - pad, y: rect.y - pad, width: rect.w + 2 * pad, height: rect.h + 2 * pad, scale: 1 } });
  fs.writeFileSync(path.join(OUT, "jobs-dark.png"), Buffer.from(data, "base64"));
  console.log("wrote jobs-dark.png");

  // 4. Detail page, top half: lifecycle, details, opencode.
  await setup("dark", 1000);
  await go("/w/p1/edge-gateway", "dark");
  await shot("detail-dark.png");

  // 5. Central config editor, light theme.
  await setup("light", 860);
  await go("/config", "light");
  // The demo stores its config in a test temp dir; show the real default path.
  await js(`document.getElementById("config-path").textContent = "~/.config/opencode-workshop/opencode.json";`);
  await shot("config-light.png");
} finally {
  ws.close();
  const exited = new Promise((r) => chrome.once("exit", r));
  chrome.kill();
  await exited;
  fs.rmSync(prof, { recursive: true, force: true, maxRetries: 5 });
}
