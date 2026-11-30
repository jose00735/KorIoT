"use strict";
// KorIoT Lab UI (Mavericks skin). Talks to the Go engine over /api (JSON) and /api/events (SSE).

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const icon = (id, cls = "ic") => `<svg class="${cls}" aria-hidden="true"><use href="#i-${id}"/></svg>`;

const CHECKLISTS = {
  outlet: ["power on", "power off", "countdown 1 min", "schedule create", "schedule delete", "open energy screen",
    "energy history day", "energy history month", "child lock on", "child lock off", "power-on behaviour",
    "rename device"],
  light: ["power on", "power off", "brightness 10%", "brightness 50%", "brightness 100%", "white warm", "white cold",
    "colour red", "colour green", "colour blue", "scene (built-in) 1", "scene (built-in) 2", "music mode",
    "countdown 1 min", "schedule create", "schedule delete", "rename device"],
  speaker: ["connect", "disconnect", "volume up", "volume down", "volume 20%", "volume 80%", "bass boost on",
    "bass boost off", "eq preset 1", "eq preset 2", "eq preset 3", "light/party mode", "play", "pause", "next",
    "battery query", "rename"],
  climate: ["power on", "power off", "mode cool", "mode fan", "mode dry", "temp 20", "temp 24", "fan low", "fan high",
    "swing on", "swing off", "timer 1 h"],
  tv: ["power", "volume up", "volume down", "mute", "channel up", "input/source", "home", "back", "ok", "app launch"],
  account: ["login", "logout", "open home list", "open device list", "refresh", "share device", "app start (cold)"],
};
// app-level actions, offered whatever the device kind (logging in happens in every session)
const APP_ACTIONS = ["app start (cold)", "login", "logout", "open device list"];
const actionsFor = (kind) => [...new Set([...APP_ACTIONS, ...CHECKLISTS[kind]])];
const KIND_LABEL = { outlet: "Smart plug / outlet", light: "Bulb / RGB light", speaker: "Speaker", climate: "Air conditioner", tv: "TV", account: "Account & device list" };
const STATUS_TEXT = { pending: "Not started", done: "Done", running: "Running…", waiting: "Needs you", failed: "Failed", skipped: "Skipped" };
const STATUS_ICON = { done: "check", running: "gear", waiting: "alert", failed: "x" };
const NAMED_STREAMS = { vm: "VM", capture: "Capture", shell: "Shell", report: "Report", hub: "Home" };
const STAGE_ICON = { host: "host", java: "java", sdk: "sdk", avd: "avd", python: "python", root: "root", frida: "frida",
  app: "vendor", phone: "phone", jadx: "jadx", bt: "bt", capture: "capture", report: "report",
  "pi-card": "board", "pi-connect": "board", "pi-install": "hub", "pi-pair": "hub" };

const S = {
  snap: null, tab: "vm", tree: "vm", closedHeads: {}, selStage: null, filter: "all", follow: true,
  sessions: [], reportSession: null, reportMd: "", kind: "account", device: "", capName: "", capNameEdited: false,
  capFrida: true, dialogs: [], termOpen: false, source: "emulator", phone: null,
  section: (() => { try { return localStorage.getItem("koriot.section") || "home"; } catch { return "home"; } })(),
};

async function api(path, body, method) {
  const opts = { method: method || (body === undefined ? "GET" : "POST"), headers: { "X-KorIoT": "1" } };
  if (body instanceof FormData) opts.body = body;
  else if (body !== undefined) { opts.headers["Content-Type"] = "application/json"; opts.body = JSON.stringify(body); }
  const r = await fetch(path, opts);
  const text = await r.text();
  let data = {};
  try { data = text ? JSON.parse(text) : {}; } catch { data = { error: text }; }
  if (!r.ok) throw new Error(data.error || `HTTP ${r.status}`);
  return data;
}
async function act(fn, what) {
  try { return await fn(); } catch (e) { showMessage(what || "Something went wrong", e.message); }
}

const stageById = (id) => S.snap.stages.find((s) => s.id === id);
const stageNum = (id) => S.snap.stages.findIndex((s) => s.id === id) + 1;
const vm = () => S.snap.vm || { state: "off" };
const plural = (n, w) => `${n.toLocaleString()} ${w}${n === 1 ? "" : "s"}`;

// ---------------- boot ----------------
// What this app is for, decided by the Setup Assistant:
//   pc     — the hub on the PC: everything, the Lab included
//   hub    — the hub on a phone or the Pi: everything but the Lab
//   member — a family member, tenant or guest: only what the home shares
function setProfile(p) {
  S.profile = p;
  document.body.classList.remove("prof-pc", "prof-hub", "prof-member");
  document.body.classList.add("prof-" + p);
  if (p !== "pc") S.section = "home";
}

async function boot() {
  S.snap = await api("/api/state");
  // the Android app and the Pi show Home only: the Lab lives on the PC
  if (S.snap.shell) {
    S.section = "home";
    document.body.classList.add("shell-" + S.snap.shell);
  }
  let su = null;
  try { su = await api("/api/desk/setup"); } catch { /* older hub */ }
  setProfile(su && (su.member || (su.setup && su.setup.profile === "member")) ? "member" : S.snap.shell ? "hub" : "pc");
  if (window.I18n) I18n.set(su && su.setup && su.setup.done ? su.setup.lang : (S.profile === "member" ? "es" : "en"));
  if (su && su.setup && !su.setup.done && window.SetupAssistant) {
    SetupAssistant.show(su); // reloads the page when done
    return;
  }
  if (su && su.setup && su.setup.name) setTimeout(() => setStatus((window.I18n && I18n.lang === "es" ? "Hola, " : "Hello, ") + su.setup.name), 400);
  for (const l of S.snap.logs || []) appendLog(l, false);
  S.sessions = (await api("/api/sessions").catch(() => [])) || [];
  renderAll();
  if (S.section === "lab") selectTab(S.tab);
  refreshPhone();
  if (window.Home) await Home.boot();
  setSection(S.section);
  scrollTerm(true);
  connect();
  layout();
  window.addEventListener("resize", layout);
  setInterval(tick, 2500);
}

function connect() {
  const es = new EventSource("/api/events");
  es.onmessage = (m) => onEvent(JSON.parse(m.data));
  es.onerror = () => setStatus("Reconnecting to the lab engine…");
  es.onopen = () => { if (!S.snap.running) setStatus("Ready"); };
}

function onEvent(e) {
  const s = S.snap;
  switch (e.t) {
    case "trace": if (window.KorConsole) window.KorConsole.deskTrace(e.data); break;
    case "log": appendLog(e, true); if (e.stage === stageRunning()) setStatus(`${stageTitle(e.stage)}: ${e.msg}`); break;
    case "stage": {
      const i = s.stages.findIndex((x) => x.id === e.stage);
      if (i >= 0) s.stages[i] = e.data;
      if (e.status === "running" || e.status === "waiting") s.running = e.stage;
      renderTrack(); renderToolbar(); renderProgress();
      if (S.tab === "home") renderHome();
      if (S.tab === "vm") renderVM();
      if (e.status === "running" && e.label) setStatus(`${stageTitle(e.stage)}: ${e.label}`);
      if (e.status === "failed") setStatus(`${stageTitle(e.stage)} failed: ${e.data.error}`);
      if (e.status === "done") setStatus(`${stageTitle(e.stage)} done`);
      break;
    }
    case "idle": s.running = ""; renderToolbar(); renderProgress(); break;
    case "prompt": s.prompts = (s.prompts || []).concat([e.data]); renderDialog(); break;
    case "prompt_done": s.prompts = (s.prompts || []).filter((p) => p.id !== e.data.id); renderDialog(); break;
    case "vm": s.vm = e.data; renderToolbar(); renderTree(); if (S.tab === "vm") renderVMLive(); break;
    case "procs": s.procs = e.data; break;
    case "settings": s.settings = e.data; if (S.tab === "vm") renderVM(); break;
    case "capture": s.capture = e.data; if (S.tab === "capture") renderCapture(); renderTabs(); break;
    case "report":
      api("/api/sessions").then((x) => { S.sessions = x || []; S.reportSession = e.data.session; renderTree(); loadReport(); });
      break;
  }
  if (window.Home) Home.onLabEvent(e);
}

// ---------------- sections: Home (devices, energy, hubs) and Lab ----------------
function setSection(sec) {
  S.section = sec === "lab" ? "lab" : "home";
  try { localStorage.setItem("koriot.section", S.section); } catch { /* storage unavailable */ }
  document.body.classList.toggle("sec-home", S.section === "home");
  document.body.classList.toggle("sec-lab", S.section === "lab");
  $("#sec-home").setAttribute("aria-checked", S.section === "home"); $("#sec-home").classList.toggle("on", S.section === "home");
  $("#sec-lab").setAttribute("aria-checked", S.section === "lab"); $("#sec-lab").classList.toggle("on", S.section === "lab");
  hideStagePop();
  if (S.section === "home") { $$(".page").forEach((p) => (p.hidden = true)); Home.show(); }
  else { $$(".hpage").forEach((p) => (p.hidden = true)); selectTab(S.tab); renderTrack(); }
  layout();
}

function stageRunning() { return S.snap.running && S.snap.running !== "…" ? S.snap.running : ""; }
function stageTitle(id) { const st = stageById(id); return st ? st.title : (NAMED_STREAMS[id] || id); }

async function tick() {
  if (S.tab === "vm" && vm().state === "on") refreshScreen();
  if ((S.tab === "capture" && S.source !== "emulator") || S.tab === "vm") refreshPhone();
  if (S.snap.capture && S.snap.capture.active && S.tab === "capture") {
    const st = await api("/api/state").catch(() => null);
    if (st) { S.snap.capture = st.capture; renderCaptureCounters(); }
  }
}

function renderAll() { renderToolbar(); renderTree(); renderTabs(); renderPage(); renderTrack(); renderFilters(); renderDialog(); }
function setStatus(t) { $("#status-text").textContent = t; }
// window chrome: frameless mode (set by the Windows host), maximized state, chrome height for sheets/terminal
function layout() {
  document.body.classList.toggle("frameless", !!window.koriotFrameless);
  document.body.classList.toggle("maximized", window.outerWidth >= screen.availWidth - 2 && window.outerHeight >= screen.availHeight - 2);
  document.documentElement.style.setProperty("--chrome-h", $(".unified").offsetHeight + $(".tabbar").offsetHeight + "px");
  if (!$("#stage-pop").hidden) placePop();
}
const cap = (t) => String(t || "").replace(/^\s*\w/, (c) => c.toUpperCase());
function renderProgress() {
  const id = stageRunning(); const st = id && stageById(id);
  const bar = $("#status-progress");
  if (st && st.status === "running" && st.progress > 0 && st.progress < 1) { bar.hidden = false; bar.firstElementChild.style.width = Math.round(st.progress * 100) + "%"; }
  else bar.hidden = true;
}

// ---------------- toolbar, menus, window controls ----------------
function renderToolbar() {
  if (window.Home) Home.toolbar();
  const st = vm().state;
  const running = !!S.snap.running;
  $$('[data-act="power-on"]').forEach((b) => (b.disabled = st !== "off"));
  $$('[data-act="power-off"]').forEach((b) => (b.disabled = st === "off"));
  $$('[data-act="setup"]').forEach((b) => (b.disabled = running));
  $$('[data-act="cancel"]').forEach((b) => (b.disabled = !running));
  $("#mb-vm").className = "vm-status " + st;
  $("#vm-pill-text").textContent = { off: "koriot-lab: Off", booting: "koriot-lab: Booting…", on: `koriot-lab: Android ${vm().android || ""}` }[st] || st;
  $$('.tx[data-act="terminal"]').forEach((b) => b.classList.toggle("on", S.termOpen));
}

// On phones the toolbar's height changes with the profile (one row for
// family members, two for hubs): drop the menu right under its button.
function placeMenu(m, btn) {
  const pop = m.querySelector(".menu-pop");
  if (!pop || !document.body.classList.contains("shell-phone")) return;
  const r = btn.getBoundingClientRect();
  pop.style.top = `${Math.round(r.bottom + 4)}px`;
  pop.style.maxHeight = `${Math.max(160, window.innerHeight - r.bottom - 16)}px`;
  pop.style.right = "auto";
  pop.style.left = "0px";
  const w = pop.offsetWidth, vw = document.documentElement.clientWidth;
  pop.style.left = `${Math.round(Math.min(Math.max(6, r.left), vw - w - 6))}px`;
}

document.addEventListener("click", (ev) => {
  const menuBtn = ev.target.closest(".menu-btn");
  if (menuBtn) {
    const m = menuBtn.parentElement; const was = m.classList.contains("open");
    $$(".menu").forEach((x) => x.classList.remove("open"));
    if (!was) { m.classList.add("open"); placeMenu(m, menuBtn); }
    return;
  }
  if ($(".menu.open") && !ev.target.closest(".menu-pop")) $$(".menu").forEach((x) => x.classList.remove("open"));
  const a = ev.target.closest("[data-act]");
  if (a && !a.disabled) { $$(".menu").forEach((x) => x.classList.remove("open")); doAct(a.dataset.act, a); }
  if (!ev.target.closest(".popover") && !ev.target.closest(".dk")) hideStagePop();
});
document.addEventListener("mouseover", (ev) => {
  const btn = ev.target.closest(".menu-btn");
  if (btn && $(".menu.open") && !btn.parentElement.classList.contains("open")) {
    $$(".menu").forEach((x) => x.classList.remove("open"));
    btn.parentElement.classList.add("open");
  }
});
// drag the window by its title bar / toolbar background (only when the native frame is hidden)
// start the native move only once the mouse actually moves, so double-click (zoom) still works
let dragFrom = null;
$(".unified").addEventListener("mousedown", (ev) => {
  dragFrom = ev.button === 0 && !ev.target.closest("button, input, label, .tbi") ? { x: ev.screenX, y: ev.screenY } : null;
});
document.addEventListener("mousemove", (ev) => {
  if (!dragFrom || !(ev.buttons & 1)) { dragFrom = null; return; }
  if (Math.abs(ev.screenX - dragFrom.x) + Math.abs(ev.screenY - dragFrom.y) > 3) {
    dragFrom = null;
    if (window.koriotDrag) window.koriotDrag();
  }
});
document.addEventListener("mouseup", () => { dragFrom = null; });
$(".titlerow").addEventListener("dblclick", (ev) => { if (!ev.target.closest("button")) winCtl("zoom"); });
$$("[data-rz]").forEach((h) => h.addEventListener("mousedown", (ev) => {
  if (ev.button === 0 && window.koriotResize) { ev.preventDefault(); window.koriotResize(h.dataset.rz); }
}));
function winCtl(action) { if (window.koriotWindow) window.koriotWindow(action); }

async function doAct(name, el) {
  if (name.startsWith("sec:")) return setSection(name.slice(4));
  if (name.startsWith("h:")) { if (S.section !== "home" && name.startsWith("h:tab:")) setSection("home"); return Home.act(name.slice(2), el); }
  if (name.startsWith("tab:")) return selectTab(name.slice(4));
  if (name.startsWith("run:")) return runStages([name.slice(4)], true);
  if (name.startsWith("url:")) return openURL(name.slice(4));
  if (name.startsWith("win:")) return winCtl(name.slice(4));
  if (name.startsWith("verbose:")) { // Hubs › Verbose
    const v = name.slice(8);
    if (v === "zip") return Verbose.zip();
    if (v === "on" || v === "off") return Verbose.setRecording(v === "on");
    return Verbose.open(v);
  }
  switch (name) {
    case "power-on":
      try { return await api("/api/vm/on", {}); } catch (e) {
        if (/setup|not installed|does not exist/i.test(e.message)) return offerSetup(e.message);
        return showMessage("The virtual machine could not power on.", e.message);
      }
    case "power-off": return act(() => api("/api/vm/off", {}), "The virtual machine could not power off.");
    case "setup": return act(() => api("/api/run", { setup: true }), "The setup could not start.");
    case "cancel": return act(() => api("/api/cancel", {}));
    case "terminal": return S.profile === "pc" ? toggleTerm() : undefined;
    case "settings": return settingsDialog();
    case "jadx": return act(() => api("/api/vm/jadx", {}), "jadx could not open the app.");
    case "open-captures": return act(() => api("/api/open", { what: "captures" }));
    case "open-lab": return act(() => api("/api/open", { what: "lab" }));
  }
}
function runStages(ids, force) { return act(() => api("/api/run", { stages: ids, force }), "The stage could not run."); }
function openURL(url) { return act(() => api("/api/open-url", { url })); }

// ---------------- Finder-style sidebar ----------------
function renderTree() {
  if (S.section === "home") return Home.tree();
  const f = ($("#lib-filter").value || "").toLowerCase();
  const show = (t) => !f || t.toLowerCase().includes(f);
  const head = (key, label) => `<li><button class="side-head" data-head="${key}">${esc(label)}<span class="tog">${S.closedHeads[key] ? "Show" : "Hide"}</span></button></li>`;
  const node = (key, label, ic, extra = "") => `<li><button class="node ${S.tree === key ? "sel" : ""}" data-node="${esc(key)}">${icon(ic)}<span class="name">${esc(label)}</span>${extra}</button></li>`;
  let h = head("dev", "Devices");
  if (!S.closedHeads.dev && show("koriot-lab")) h += node("vm", "koriot-lab", "vm", `<span class="state-dot ${vm().state}" title="${vm().state}"></span>`);
  const ph = S.phone;
  const phName = ph && ph.connected ? (ph.model || "Phone") : "Phone";
  if (!S.closedHeads.dev && show(phName)) h += node("phone", phName, "phone", `<span class="state-dot ${ph && ph.connected ? (ph.snoop === "full" || ph.snoop === "unknown" ? "on" : "booting") : ""}" title="${ph && ph.connected ? "connected" : "not connected"}"></span>`);
  h += head("cap", "Captures");
  if (!S.closedHeads.cap) {
    if (!S.sessions.length) h += `<li><span class="node" style="color:#8592a0;font-size:12px">No captures yet</span></li>`;
    for (const s of S.sessions.slice(0, 40)) if (show(s.name)) h += node("s:" + s.name, s.name.replace(/^\d{4}-\d{2}-\d{2}-/, ""), "session", s.report ? icon("check", "ok-tick") : "");
  }
  h += head("lab", "Lab");
  if (!S.closedHeads.lab) h += node("settings", "Settings", "gear") + node("labfolder", "Lab Folder", "folder") + node("capfolder", "Captures Folder", "folder");
  $("#tree").innerHTML = h;
}
$("#tree").addEventListener("click", (ev) => {
  const hd = ev.target.closest(".side-head");
  if (hd) { S.closedHeads[hd.dataset.head] = !S.closedHeads[hd.dataset.head]; renderTree(); return; }
  const n = ev.target.closest(".node[data-node]");
  if (!n) return;
  const k = n.dataset.node;
  if (k === "settings") return settingsDialog();
  if (k === "labfolder") return act(() => api("/api/open", { what: "lab" }));
  if (k === "capfolder") return act(() => api("/api/open", { what: "captures" }));
  S.tree = k;
  if (k === "vm") selectTab("vm");
  else if (k === "phone") { S.source = S.source === "emulator" ? "phone" : S.source; selectTab("capture"); refreshPhone(); }
  else if (k.startsWith("s:")) { S.reportSession = k.slice(2); S.reportMd = ""; selectTab("report"); loadReport(); }
  renderTree();
});
$("#lib-filter").addEventListener("input", renderTree);

// ---------------- tabs ----------------
const TABS = [["home", "Welcome", "home"], ["vm", "koriot-lab", "vm"], ["capture", "Capture", "record"], ["report", "Report", "report"]];
function renderTabs() {
  if (S.section === "home") return Home.tabs();
  const rec = S.snap.capture && S.snap.capture.active;
  $("#tabs").innerHTML = TABS.map(([id, label, ic]) => `<button class="tab" role="tab" id="tab-${id}" aria-controls="page-${id}" aria-selected="${S.tab === id}" data-act="tab:${id}">${icon(ic)}${label}${id === "capture" && rec ? '<span class="badge" title="Recording"></span>' : ""}</button>`).join("");
  const title = { home: "Welcome to KorIoT Lab", vm: "koriot-lab", capture: rec ? `Capture — ${S.snap.capture.name}` : "Capture", report: S.reportSession ? `Report — ${S.reportSession}` : "Report" }[S.tab];
  $("#wtitle").textContent = title;
}
function selectTab(id) {
  if (S.section !== "lab") return setSection("lab"); // setSection comes back here
  S.tab = id;
  $$(".hpage").forEach((p) => (p.hidden = true));
  TABS.forEach(([t]) => ($("#page-" + t).hidden = t !== id));
  if (id === "vm") S.tree = "vm";
  renderTabs(); renderTree(); renderPage();
  if (id === "report") api("/api/sessions").then((x) => { S.sessions = x || []; renderTree(); renderReport(); if (!S.reportMd) loadReport(); });
}
function renderPage() { if (S.section === "home") return Home.page(); ({ home: renderHome, vm: renderVM, capture: renderCapture, report: renderReport })[S.tab](); }

// ---------------- welcome ----------------
function renderHome() {
  const steps = S.snap.stages.filter((s) => s.group !== "capture" && s.group !== "hub");
  $("#page-home").innerHTML = `
    <div class="welcome-head">${mavIcon("app", 96)}<div><h1>Welcome to KorIoT Lab</h1>
      <p>Learns how your IoT devices are controlled. The emulator runs the vendor app (VTA+, eWeLink, Dairu…) and records its Wi-Fi and cloud traffic; your real phone records Bluetooth. Every action you tag becomes part of a report a KorIoT plugin is written from. Everything is downloaded into the lab folder; nothing is installed system-wide.</p></div></div>
    <div class="actions group">
      <div class="action">${mavIcon("sdk", 48)}<div><b>Set up the lab</b><span>Downloads Java, the Android SDK and the Python tools, then boots and roots the emulator. Runs only what is missing.</span></div><button class="btn primary" data-act="setup">Set Up Everything</button></div>
      <div class="action">${mavIcon("vendor", 48)}<div><b>Install the vendor app</b><span>Copy VTA+ (or any app) from your phone over USB, or from APK files.</span></div><button class="btn" data-act="run:app">Install…</button></div>
      <div class="action">${mavIcon("phone", 48)}<div><b>Set up your phone for Bluetooth</b><span>A guided, checked walk-through: Developer options, USB debugging and the Bluetooth log. Needed for Bluetooth devices and for pairing.</span></div><button class="btn" data-act="run:phone">Set Up Phone…</button></div>
      <div class="action">${mavIcon("capture", 48)}<div><b>Start a capture</b><span>Wi-Fi and cloud from the emulator, Bluetooth from your phone, or both. Click an action, do it, repeat. Then build the report.</span></div><button class="btn" data-act="tab:capture">Capture</button></div>
    </div>
    <div class="group-title">Recipe</div>
    <table class="list"><thead><tr><th style="width:36px"></th><th>Stage</th><th style="width:130px">Status</th></tr></thead><tbody>
      ${steps.map((s) => `<tr><td>${mavIcon(STAGE_ICON[s.id], 24)}</td><td><b>${esc(s.title)}</b>${s.optional ? ' <span class="muted">(optional)</span>' : ""}<br><span class="muted">${esc(s.summary)}</span></td>
      <td><span class="val s-${s.status}">${STATUS_ICON[s.status] ? icon(STATUS_ICON[s.status], "status-ic") : ""}${STATUS_TEXT[s.status]}</span></td></tr>`).join("")}
    </tbody></table>`;
}

// ---------------- VM summary ----------------
function statusVal(stageId, doneText, otherText) {
  const st = stageById(stageId);
  if (!st) return esc(otherText);
  if (st.status === "done") return `${icon("check", "status-ic s-done")}${esc(doneText)}`;
  if (st.status === "failed") return `${icon("x", "status-ic s-failed")}Failed`;
  if (st.status === "running" || st.status === "waiting") return `${icon("gear", "status-ic s-running")}${STATUS_TEXT[st.status]}`;
  return `<span class="muted">${esc(otherText)}</span>`;
}

function renderVM() {
  const s = S.snap, set = s.settings, v = vm(), fl = s.flags || {};
  const on = v.state !== "off";
  const rows = [
    ["Android image", statusVal("sdk", "Android 11 · Google APIs · x86_64", "Not downloaded")],
    ["Memory", esc(((set.ram_mb || 4096) / 1024).toFixed(set.ram_mb % 1024 ? 1 : 0) + " GB")],
    ["Root & system CA", statusVal("root", "mitmproxy CA trusted", "Not yet")],
    ["Frida server", statusVal("frida", fl.frida ? "frida " + fl.frida : "Installed", "Not installed")],
    ["Network capture", esc(set.proxy_mode === "regular" ? "HTTP proxy (127.0.0.1:8080)" : "WireGuard tunnel (all traffic)")],
    ["Vendor app", set.package ? `<code>${esc(set.package)}</code>` : '<span class="muted">None yet</span>'],
    ["Phone (Bluetooth)", S.phone && S.phone.connected ? `${esc(`${S.phone.maker} ${S.phone.model}`.trim())}${S.phone.snoop === "full" ? ` · ${icon("check", "status-ic s-done")}Bluetooth log on` : S.phone.snoop === "unknown" ? "" : ` · <span class="s-waiting">Bluetooth log ${esc(S.phone.snoop)}</span>`}` : `<span class="muted">${S.phone && S.phone.pending ? "Waiting for “Allow USB debugging?”" : "Not connected"}</span>`],
  ];
  $("#page-vm").innerHTML = `<div class="vm-wrap">
    <div>
      <div class="vm-head">${mavIcon("avd", 88)}<div><h1>koriot-lab</h1><p>Android 11 virtual device for intercepting vendor IoT apps</p></div></div>
      <div class="vm-buttons">
        ${on ? `<button class="btn" data-act="power-off">${icon("stop")}Power Off</button>` : `<button class="btn primary" data-act="power-on">${icon("play")}Power On</button>`}
        <button class="btn" data-act="run:app">Install Vendor App…</button>
        <button class="btn" data-act="run:phone">Set Up Phone…</button>
        <button class="btn" data-act="settings">Settings…</button>
        <button class="btn" data-act="jadx">Open in jadx</button>
      </div>
      <div class="group-title">Devices</div>
      <table class="list"><thead><tr><th style="width:40%">Device</th><th>Summary</th></tr></thead><tbody>${rows.map(([k, val]) => `<tr><td>${esc(k)}</td><td><span class="val">${val}</span></td></tr>`).join("")}</tbody></table>
      <div class="group-title">Virtual Machine Details</div>
      <div class="group"><dl class="details" id="vm-details"></dl></div>
    </div>
    <div><div class="phone"><div class="scr" id="screen"></div></div><div class="screen-cap" id="screen-cap"></div></div>
  </div>`;
  renderVMLive();
}

function renderVMLive() {
  if (S.tab !== "vm" || !$("#screen")) return;
  const v = vm(), p = S.snap.paths;
  $("#vm-details").innerHTML = [
    ["State", { off: "Powered off", booting: "Booting", on: "Running" }[v.state]],
    ["adb serial", v.serial || "—"], ["Android", v.android || "—"], ["Root shell", v.state === "on" ? (v.root ? "Yes" : "No") : "—"],
    ["Phones on USB", (v.phones || []).join(", ") || "None"], ["Lab folder", p.Root], ["Captures", p.Captures],
  ].map(([k, val]) => `<dt>${esc(k)}:</dt><dd>${esc(val)}</dd>`).join("");
  const scr = $("#screen");
  if (v.state === "on") {
    if (!scr.querySelector("img")) { scr.innerHTML = '<img alt="Emulator screen">'; refreshScreen(); }
    $("#screen-cap").textContent = "Live preview. Use the emulator window to interact.";
  } else {
    scr.innerHTML = `<div class="off">${v.state === "booting" ? "Booting Android…" : "The virtual machine is powered off."}</div>`;
    $("#screen-cap").textContent = "";
  }
}
function refreshScreen() {
  const img = $("#screen img");
  if (!img) return;
  const n = new Image();
  n.onload = () => { img.src = n.src; };
  n.src = "/api/screen.png?ts=" + Date.now();
}

// ---------------- capture ----------------
const SOURCES = {
  emulator: { label: "Emulator", sub: "Wi-Fi & cloud", icon: "avd" },
  phone: { label: "Phone", sub: "Bluetooth", icon: "phone" },
  both: { label: "Both", sub: "pairing", icon: "frida" },
};
function howItRuns(src, pkg) {
  const known = appName(pkg);
  const app = known ? `<b>${esc(known.name)}</b>` : pkg ? `<code>${esc(pkg)}</code>` : "the vendor app";
  const wg = S.snap.settings.proxy_mode !== "regular";
  const emu = [
    `The lab starts mitmproxy${wg ? " (WireGuard mode)" : ""}${S.capFrida ? ` and restarts ${app} in the emulator under Frida` : ""}.`,
    wg ? "In the emulator, open WireGuard and switch the <b>koriot</b> tunnel on." : "The emulator's traffic already goes through the proxy.",
    "Click an action below, then do exactly that in the app <b>in the emulator</b>. Wait about 3 seconds before the next one.",
    `Press Stop${wg ? ", switch the tunnel off" : ""}, then Build Report.`,
  ];
  const phone = [
    "Your phone is already recording every Bluetooth packet (the HCI snoop log you enabled).",
    "Click an action below, then do exactly that in the vendor app <b>on your phone</b>. Wait about 3 seconds before the next one.",
    "Press Stop. The lab asks the phone for a bug report, keeps only its Bluetooth log, lines up the phone's clock with this PC, and deletes the rest of the bug report (1 to 3 minutes; keep the phone connected and unlocked).",
    "Build Report: Bluetooth writes and notifications appear per action, next to anything else you recorded.",
  ];
  if (S.phone && S.phone.xiaomi) {
    phone[0] += " <b>Xiaomi phone:</b> don't restart it or turn Bluetooth off during the capture; both erase the log.";
    phone[2] = "Press Stop with the phone <b>unlocked on the home screen</b>. The lab opens the dialer and types <code>*#*#284#*#*</code> (Xiaomi's log tool), waits for its package (1 to 3 minutes), keeps only the Bluetooth log and offers to delete the package from the phone. Xiaomi keeps only the last several minutes, so stop soon after the last action.";
  }
  const both = [
    "Log in to the same account in the emulator and on your phone.",
    `The emulator records the cloud side${wg ? " (switch the <b>koriot</b> tunnel on in its WireGuard app)" : ""}; your phone records Bluetooth.`,
    "Click an action below, then do it where it happens: pairing and Bluetooth control <b>on the phone</b>, everything else <b>in the emulator</b>. The emulator's app sees the new device, its keys and its state over the cloud.",
    "Press Stop: the phone's Bluetooth log is pulled (1 to 3 minutes), then Build Report merges both.",
  ];
  const steps = { emulator: emu, phone, both }[src];
  const intro = {
    emulator: "Records the app's Wi-Fi, cloud and local-network traffic, and its decrypted crypto calls.",
    phone: "Records the Bluetooth traffic between the vendor app on your phone and the device: pairing, speakers, Bluetooth-only gadgets.",
    both: "Use this to pair a new device: the Bluetooth setup happens on the phone, the cloud side shows up in the emulator.",
  }[src];
  return `<div class="how"><div class="how-ic">${mavIcon(SOURCES[src].icon, 48)}</div><div><b>How this capture runs</b><p>${intro}</p><ol>${steps.map((x) => `<li>${x}</li>`).join("")}</ol></div></div>`;
}

function phoneLine() {
  const ph = S.phone;
  if (!ph) return `<span class="muted">Checking for a phone…</span>`;
  if (!ph.connected) return ph.pending
    ? `${icon("alert", "status-ic s-waiting")}Phone connected, waiting for “Allow USB debugging?” on the phone`
    : `${icon("alert", "status-ic s-waiting")}No phone connected${ph.set_up ? " (plug it in with USB debugging on)" : ""}`;
  const snoop = { full: [true, "Bluetooth log on"], unknown: [true, "Bluetooth log (cannot be checked on this phone)"], filtered: [false, "Bluetooth log is Filtered: set it to Enabled"], disabled: [false, "Bluetooth log is off"] }[ph.snoop] || [false, ph.snoop];
  return `${icon(snoop[0] ? "check" : "alert", "status-ic " + (snoop[0] ? "s-done" : "s-waiting"))}${esc(`${ph.maker} ${ph.model}`.trim())} · Android ${esc(ph.android)} · ${snoop[1]}${ph.xiaomi ? " · log via Xiaomi's log tool" : ""}`;
}

function renderCapture() {
  const s = S.snap, c = s.capture, set = s.settings, vmOn = vm().state === "on";
  const active = c && c.active;
  const src = active ? c.source || "emulator" : S.source;
  const useEmu = src !== "phone", usePhone = src !== "emulator";
  const phoneOK = S.phone && S.phone.connected && (S.phone.snoop === "full" || S.phone.snoop === "unknown");
  const kinds = Object.keys(CHECKLISTS).map((k) => `<option value="${k}" ${S.kind === k ? "selected" : ""}>${esc(KIND_LABEL[k])}</option>`).join("");
  const blockers = [];
  if (!active) {
    if (c && c.pulling) blockers.push(`Wait for the phone's Bluetooth log from the last capture to finish downloading, or <button class="link" data-stop-pull>stop pulling it</button>.`);
    if (useEmu && !vmOn) blockers.push("Power on the virtual machine first (the setup must be finished and the vendor app installed).");
    if (usePhone && !phoneOK) blockers.push("Your phone is not ready for Bluetooth captures yet. Run <b>Set Up Phone…</b> below; it walks you through each step.");
  }
  const capPkgNow = S.capPkg != null ? S.capPkg : set.package;
  let html = `
    <div class="src-row">
      <span class="field-l">Where do the actions happen?</span>
      <div class="seg-ctl big" role="radiogroup" aria-label="Capture source">${Object.entries(SOURCES).map(([k, v]) => `<button role="radio" aria-checked="${src === k}" class="${src === k ? "on" : ""}" data-src="${k}" ${active ? "disabled" : ""}>${mavIcon(v.icon, 20)}<span><b>${v.label}</b><small>${v.sub}</small></span></button>`).join("")}</div>
    </div>
    ${usePhone ? `<div class="phone-row group"><span class="ph-line">${phoneLine()}</span><button class="btn" data-act="run:phone">${S.phone && S.phone.set_up ? "Set Up Phone Again…" : "Set Up Phone…"}</button></div>` : ""}
    ${!active ? howItRuns(src, capPkgNow) : ""}
    <div class="cap-form">
      <label class="field"><span>Session name</span><input class="input" id="cap-name" value="${esc(active ? c.name : S.capName || capDefaultName(capPkgNow))}" ${active ? "disabled" : ""}></label>
      <label class="field"><span>App</span>${appPicker("cap-pkg", active ? c.package : capPkgNow, active || !useEmu, !active && S.capOther)}</label>
      <label class="field"><span>Device kind</span><select class="input" id="cap-kind">${kinds}</select></label>
      <label class="field"><span>Device label</span><input class="input" id="cap-dev" value="${esc(S.device)}" placeholder="${esc(appSlug(capPkgNow) + "-" + (S.kind === "account" ? "app" : S.kind) + "-living")}"></label>
      ${active ? `<button class="btn danger" id="cap-stop">${icon("stop")}Stop Capture</button>`
               : `<button class="btn primary" id="cap-start" ${blockers.length ? "disabled" : ""}>${icon("record")}Start Capture</button>`}
    </div>
    ${!active && useEmu ? `<label class="check" style="margin-top:10px"><input type="checkbox" id="cap-frida" ${S.capFrida ? "checked" : ""}> Restart the app in the emulator under Frida (TLS unpinning and crypto logging)</label>` : ""}
    ${blockers.map((b) => `<div class="notice">${icon("alert")}<span>${b}</span></div>`).join("")}
    ${active && useEmu && set.proxy_mode !== "regular" ? `<div class="notice">${icon("alert")}<span>Recording. In the emulator, switch the <b>koriot</b> tunnel on in the WireGuard app now, and off after you stop.</span></div>` : ""}`;
  if (active) {
    const cur = c.current;
    const where = src === "phone" ? "on your phone" : src === "both" ? "on the phone (Bluetooth) or in the emulator (everything else)" : "in the emulator";
    const done = new Set((c.history || []).filter((h) => h.type === "tag" && h.device === S.device).map((h) => h.action));
    html += `<div class="cap-live"><div>
      <div class="group"><div class="now ${cur ? "" : "idle"}"><span class="rec-dot"></span>
        ${cur ? `<div><b>${esc(cur.action)}</b><div class="since">${esc(cur.device || "no device label")} · since ${new Date(cur.ts * 1000).toLocaleTimeString("en-GB")} · do it ${where}</div></div>`
              : `<div><b>Idle</b><div class="since">Click an action, then do it ${where}</div></div>`}
        <span class="spacer"></span>
        <button class="btn ${cur ? "primary" : ""}" id="tag-stop" ${cur ? "" : "disabled"} title="The action is over: what the app sends from now on is background traffic">${icon("check")}Action Finished</button>
        <button class="btn" id="tag-mark">${icon("tag")}Mark Moment</button>
      </div></div>
      <div class="tokens" role="group" aria-label="Actions">${actionsFor(S.kind).map((a, i) => `${i === APP_ACTIONS.length ? '<span class="tok-sep" aria-hidden="true"></span>' : ""}<button class="token ${cur && cur.action === a ? "on" : ""} ${done.has(a) ? "done" : ""}" data-tag="${esc(a)}">${esc(a)}</button>`).join("")}</div>
      <div class="custom-row"><input class="input" id="tag-custom" placeholder="Another action, e.g. scene ‘Reading’"><button class="btn" id="tag-custom-go">Start Action</button></div>
      <p class="hint" style="margin-top:12px">One change at a time. Click the action, do it ${where}, wait about 3 seconds, then the next one. For long ones (logging in, pairing, scrolling a history), click <b>Action Finished</b> when it is done.</p>
    </div><div>
      <div class="group counters" id="cap-counters"></div>
      <div class="history"><table class="list"><thead><tr><th>Time</th><th>Action</th></tr></thead><tbody>${(c.history || []).slice().reverse().slice(0, 80).map((h) => `<tr><td>${new Date(h.ts * 1000).toLocaleTimeString("en-GB")}</td><td>${h.type === "tag" ? esc(`${h.device ? h.device + " · " : ""}${h.action}`) : h.type === "stop" ? '<span class="muted">finished</span>' : "mark " + esc(h.note)}</td></tr>`).join("")}</tbody></table></div>
    </div></div>`;
  } else if (c && !c.active) {
    const csrc = c.source || "emulator";
    if (c.pulling) {
      html += `<div class="notice pulling">${mavIcon("phone", 32)}<span><b>Pulling the Bluetooth log from your phone…</b><br>The phone is writing a bug report (1 to 3 minutes). Keep it connected and unlocked. Only the Bluetooth log is kept.<br><span class="aqua-progress wide"><span style="width:100%"></span></span>
        <button class="btn" data-stop-pull>Stop Pulling</button> <span class="muted">You can pull it again later with Try Again.</span></span></div>`;
    } else if (csrc !== "emulator" && c.phone_log === "stopped") {
      html += `<div class="notice">${icon("alert")}<span><b>You stopped pulling the Bluetooth log.</b><br>The partial bug report was deleted. Everything else from this capture is saved.<br><button class="link" id="cap-pull">Try again</button> · <button class="link" id="cap-build">build the report without it</button></span></div>`;
    } else if (csrc !== "emulator" && c.phone_log && c.phone_log.startsWith("failed")) {
      html += `<div class="notice">${icon("alert")}<span><b>The Bluetooth log could not be pulled.</b><br>${esc(cap(c.phone_log.replace(/^failed: /, "")))}<br><button class="link" id="cap-pull">Try again</button></span></div>`;
    } else {
      const parts = [];
      if (csrc !== "phone") parts.push("switch the WireGuard tunnel off in the emulator");
      html += `<div class="notice ok">${icon("check")}<span>Capture <b>${esc(c.name)}</b> stopped${c.phone_log ? ` · phone: ${esc(c.phone_log)}` : ""}. ${parts.length ? cap(parts.join(", ")) + ", then" : "Now"} <button class="link" id="cap-build">build its report</button>.</span></div>`;
    }
  }
  $("#page-capture").innerHTML = html;
  renderCaptureCounters();
  $$("[data-stop-pull]").forEach((b) => (b.onclick = () => { b.disabled = true; act(() => api("/api/capture/stop-pull", {}), "The pull could not be stopped."); }));
  const val = (id) => ($(id) ? $(id).value.trim() : "");
  $$("[data-src]").forEach((b) => (b.onclick = () => { S.source = b.dataset.src; if (S.source !== "emulator") refreshPhone(); renderCapture(); }));
  $("#cap-kind").onchange = (e) => { S.kind = e.target.value; if (!S.capNameEdited) S.capName = ""; renderCapture(); };
  wireAppPicker(document, "cap-pkg", (pkg) => {
    S.capOther = pkg === "*";
    S.capPkg = S.capOther ? "" : pkg;
    if (!S.capNameEdited) S.capName = "";
    const a = appName(pkg);
    if (a && a.kind && CHECKLISTS[a.kind]) S.kind = a.kind;
    renderCapture();
    if (S.capOther && $("#cap-pkg")) $("#cap-pkg").focus();
  });
  if ($("#cap-pkg")) $("#cap-pkg").oninput = (e) => { S.capPkg = e.target.value.trim(); };
  $("#cap-dev").oninput = (e) => { S.device = e.target.value.trim(); };
  if ($("#cap-name")) $("#cap-name").oninput = (e) => { S.capName = e.target.value; S.capNameEdited = true; };
  if ($("#cap-frida")) $("#cap-frida").onchange = (e) => { S.capFrida = e.target.checked; renderCapture(); };
  if ($("#cap-start")) $("#cap-start").onclick = () => act(() => api("/api/capture/start", { name: val("#cap-name"), package: val("#cap-pkg"), source: src, frida: S.capFrida }), "The capture could not start.");
  if ($("#cap-stop")) $("#cap-stop").onclick = () => act(() => api("/api/capture/stop", {}));
  if ($("#cap-pull")) $("#cap-pull").onclick = () => act(() => api("/api/capture/pull-phone", {}), "The phone log could not be pulled.");
  if ($("#cap-build")) $("#cap-build").onclick = () => { S.reportSession = c.name; selectTab("report"); buildReport(); };
  const tag = (action) => act(() => api("/api/capture/tag", { type: "tag", device: S.device, action, kind: S.kind }), "The action could not be tagged.");
  $$("[data-tag]").forEach((b) => (b.onclick = () => tag(b.dataset.tag)));
  if ($("#tag-stop")) $("#tag-stop").onclick = () => act(() => api("/api/capture/tag", { type: "stop" }));
  if ($("#tag-mark")) $("#tag-mark").onclick = () => act(() => api("/api/capture/tag", { type: "mark", note: val("#tag-custom") || "mark" }));
  if ($("#tag-custom-go")) $("#tag-custom-go").onclick = () => { const v = val("#tag-custom"); if (v) tag(v); };
}
async function refreshPhone() {
  const ph = await api("/api/phone").catch(() => null);
  if (!ph) return;
  const changed = JSON.stringify(ph) !== JSON.stringify(S.phone);
  S.phone = ph;
  if (changed) { renderTree(); if (S.tab === "capture" && !(S.snap.capture && S.snap.capture.active)) renderCapture(); if (S.tab === "vm") renderVM(); }
}
function renderCaptureCounters() {
  const el = $("#cap-counters"), c = S.snap.capture;
  if (!el || !c) return;
  const n = c.counts || {};
  const src = c.source || "emulator";
  const cols = src === "phone" ? [["ble", "Bluetooth (pulled at stop)"]] : src === "both" ? [["flows", "Network"], ["frida", "Crypto"], ["ble", "Bluetooth (at stop)"]] : [["flows", "Network"], ["frida", "Crypto"]];
  el.style.gridTemplateColumns = `repeat(${cols.length}, 1fr)`;
  el.innerHTML = cols.map(([k, l]) => `<div><b>${(n[k] || 0).toLocaleString()}</b><span>${l}</span></div>`).join("");
}

// ---------------- report ----------------
function renderReport() {
  const list = S.sessions;
  const sel = S.reportSession || (list[0] && list[0].name);
  S.reportSession = sel;
  const cur = list.find((s) => s.name === sel);
  const busy = S.snap.running === "report";
  $("#page-report").innerHTML = list.length ? `<div class="rep-wrap">
    <div class="sessions" role="listbox" aria-label="Capture sessions">${list.map((s) => `<button class="sess ${s.name === sel ? "sel" : ""}" data-sess="${esc(s.name)}">${icon("session")}<span>${esc(s.name)}<small>${s.tags} actions · ${new Date(s.modified).toLocaleString()}</small></span>${s.report ? icon("check", "ok-mark") : ""}</button>`).join("")}</div>
    <div>
      <div class="rep-tools">
        <button class="btn primary" id="rep-build" ${busy ? "disabled" : ""}>${icon("report")}${cur && cur.report ? "Rebuild Report" : "Build Report"}</button>
        <button class="btn" id="rep-open">${icon("folder")}Show in Folder</button>
        <button class="btn" id="rep-copy" ${S.reportMd ? "" : "disabled"}>${icon("copy")}Copy</button>
        <span class="muted" style="font-size:11px">Attach capture-report.md to Claude and ask for a KorIoT plugin.</span>
      </div>
      <div id="found-box"></div>
      <article class="md" id="rep-md">${S.reportMd ? md(S.reportMd) : `<div class="empty"><b>No report for this session yet</b><span>Build it to see what changed between your tagged actions. Bluetooth logs from the bridge are merged automatically.</span></div>`}</article>
    </div></div>`
    : `<div class="empty">${mavIcon("report", 64)}<b>No captures yet</b><span>Start one from the Capture tab. Each session gets a folder under ${esc(S.snap.paths.Captures)}.</span><button class="btn primary" data-act="tab:capture">${icon("record")}Go to Capture</button></div>`;
  $$("[data-sess]").forEach((b) => (b.onclick = () => { S.reportSession = b.dataset.sess; S.reportMd = ""; renderTabs(); loadReport(); }));
  if ($("#rep-build")) $("#rep-build").onclick = buildReport;
  if ($("#rep-open")) $("#rep-open").onclick = () => act(() => api("/api/open", { what: "session", session: S.reportSession }));
  if ($("#rep-copy")) $("#rep-copy").onclick = async () => { await navigator.clipboard.writeText(S.reportMd).catch(() => {}); setStatus("Report copied to the clipboard"); };
  if (sel) renderFound(sel);
}

// devices whose ID and key appear in the capture: add them to Home in one click.
// Keys stay on this PC (they are never in capture-report.md).
async function renderFound(session) {
  const box = $("#found-box"); if (!box) return;
  let found;
  try { found = await api("/api/desk/found/" + encodeURIComponent(session)); } catch { box.innerHTML = ""; return; }
  if (S.reportSession !== session || !$("#found-box")) return;
  if (!found.length) { box.innerHTML = ""; return; }
  const rooms = await api("/api/home/state").then((st) => st.rooms || []).catch(() => []);
  box.innerHTML = `<div class="found">
    <div class="found-h">${mavIcon("home", 32)}<div><b>Devices in this capture</b><span>Their IDs and local keys were in the app's traffic. Add them to Home: the hub finds their IP address and protocol on your Wi-Fi by itself. The keys stay on this PC and the hub.</span></div></div>
    <table class="list"><thead><tr><th>Name</th><th>Device ID</th><th>Type</th><th>Key</th><th style="width:130px">Room</th><th style="width:150px"></th></tr></thead><tbody>
    ${found.map((d, i) => `<tr><td><b>${esc(d.name || d.remote_id)}</b><br><span class="muted">${esc(d.vendor === "tuya" ? "Tuya" : d.vendor === "ewelink" ? "eWeLink" : d.vendor)}${d.category ? " · " + esc(d.category) : ""}</span></td>
      <td><code>${esc(d.remote_id)}</code></td>
      <td>${d.plugin ? esc(d.plugin_name) : `<span class="muted">${d.vendor === "ewelink" ? "eWeLink support comes with its driver" : "no plugin yet"}</span>`}</td>
      <td><span class="muted">${d.key_len} characters</span></td>
      <td>${d.in_home ? "" : `<select class="input" data-room="${i}"><option value="">No room</option>${rooms.map((r) => `<option>${esc(r)}</option>`).join("")}</select>`}</td>
      <td>${d.in_home ? (d.key_changed ? `<button class="btn" data-found="${i}">Update Key</button>` : `<span class="val s-done">${icon("check", "status-ic")}In Home</span>`)
        : `<button class="btn primary" data-found="${i}" ${d.plugin ? "" : "disabled"}>Add to Home</button>`}</td></tr>`).join("")}
    </tbody></table></div>`;
  $$("[data-found]", box).forEach((b) => (b.onclick = () => {
    const d = found[+b.dataset.found]; const room = $(`[data-room="${b.dataset.found}"]`, box);
    b.disabled = true;
    act(async () => {
      await api("/api/desk/found/" + encodeURIComponent(session) + "/add", { remote_id: d.remote_id, name: d.name, room: room ? room.value : "", plugin: d.plugin });
      setStatus(d.in_home ? `Updated ${d.name}'s key` : `Added ${d.name} to Home: the hub is looking for it on your Wi-Fi`);
      if (window.Home) Home.reload();
      renderFound(session);
    }, d.in_home ? "The key could not be updated." : "The device could not be added.").finally(() => { b.disabled = false; });
  }));
}
async function loadReport() {
  if (!S.reportSession) { renderReport(); return; }
  const r = await api("/api/report/" + encodeURIComponent(S.reportSession)).catch(() => ({ markdown: "" }));
  S.reportMd = r.markdown || "";
  if (S.tab === "report") { renderReport(); renderTabs(); }
}
function buildReport() { if (S.reportSession) act(() => api("/api/report/" + encodeURIComponent(S.reportSession), {}), "The report could not be built."); }

// tiny markdown renderer for capture-report.md (headings, tables, lists, code, bold)
function md(src) {
  const inline = (t) => esc(t).replace(/`([^`]+)`/g, "<code>$1</code>").replace(/\*\*([^*]+)\*\*/g, "<b>$1</b>");
  const out = []; const lines = src.split("\n"); let i = 0;
  while (i < lines.length) {
    const l = lines[i];
    if (/^#{1,3} /.test(l)) { const n = l.match(/^#+/)[0].length; out.push(`<h${n}>${inline(l.slice(n + 1))}</h${n}>`); i++; continue; }
    if (l.startsWith("|")) {
      const rows = []; while (i < lines.length && lines[i].startsWith("|")) rows.push(lines[i++]);
      const cells = (r) => r.replace(/^\||\|$/g, "").split(" | ").map((c) => c.trim());
      const body = rows.filter((r) => !/^\|[-| ]+\|$/.test(r));
      out.push("<table><thead><tr>" + cells(body[0]).map((c) => `<th>${inline(c)}</th>`).join("") + "</tr></thead><tbody>" +
        body.slice(1).map((r) => "<tr>" + cells(r).map((c) => `<td>${inline(c)}</td>`).join("") + "</tr>").join("") + "</tbody></table>");
      continue;
    }
    if (l.startsWith("- ")) { const items = []; while (i < lines.length && lines[i].startsWith("- ")) items.push(lines[i++].slice(2)); out.push("<ul>" + items.map((x) => `<li>${inline(x)}</li>`).join("") + "</ul>"); continue; }
    if (l.trim()) out.push(`<p>${inline(l)}</p>`);
    i++;
  }
  return out.join("");
}

// ---------------- the Dock: recipe stages ----------------
function renderTrack() {
  const st = S.snap.stages.filter((s) => s.group !== "hub"); let h = ""; let lastGroup = st[0] && st[0].group;
  st.forEach((s, i) => {
    if (s.group !== lastGroup) { h += '<li class="dock-sep" aria-hidden="true"></li>'; lastGroup = s.group; }
    const badge = s.status === "waiting" ? "!" : s.status === "failed" ? "×" : "";
    const prog = s.status === "running" && s.progress > 0 && s.progress < 1 ? `<span class="dprog"><span style="width:${Math.round(s.progress * 100)}%"></span></span>` : "";
    h += `<li class="dk ${s.status} ${S.selStage === s.id ? "sel" : ""}"><button data-stage="${s.id}" aria-label="${esc(`Stage ${i + 1}: ${s.title}, ${STATUS_TEXT[s.status]}${s.optional ? ", optional" : ""}`)}" title="${esc(`${i + 1}. ${s.title} — ${STATUS_TEXT[s.status]}`)}">
      ${mavIcon(STAGE_ICON[s.id], 50)}<span class="lbl">${esc(s.title)}${s.optional ? "*" : ""}</span><span class="light"></span></button>
      ${badge ? `<span class="badge">${badge}</span>` : ""}${prog}</li>`;
  });
  $("#track").innerHTML = h;
  $$("[data-stage]").forEach((b) => (b.onclick = (ev) => { ev.stopPropagation(); showStagePop(b.dataset.stage, b); }));
  if (S.selStage && !$("#stage-pop").hidden) { fillStagePop(S.selStage); placePop(); }
}
function showStagePop(id, el) {
  if (S.selStage === id && !$("#stage-pop").hidden) return hideStagePop();
  S.selStage = id;
  $$(".dk").forEach((d) => d.classList.toggle("sel", d.querySelector("[data-stage]").dataset.stage === id));
  fillStagePop(id);
  $("#stage-pop").hidden = false;
  placePop(el);
}
function placePop(el) {
  el = el || $(`[data-stage="${S.selStage}"]`);
  if (!el) return;
  const pop = $("#stage-pop"); const r = el.getBoundingClientRect();
  const cx = r.left + r.width / 2;
  const left = Math.max(8, Math.min(window.innerWidth - pop.offsetWidth - 8, cx - pop.offsetWidth / 2));
  pop.style.left = left + "px";
  pop.style.top = r.top - pop.offsetHeight - 12 + "px";
  pop.style.setProperty("--arrow", cx - left + "px");
}
function fillStagePop(id) {
  const s = stageById(id); const busy = !!S.snap.running; const isCap = s.group === "capture";
  $("#stage-pop").innerHTML = `<div class="ph">${mavIcon(STAGE_ICON[id], 40)}<div><b>${stageNum(id)}. ${esc(s.title)}${s.optional ? " (optional)" : ""}</b>
      <span class="s-${s.status}">${STATUS_ICON[s.status] ? icon(STATUS_ICON[s.status], "status-ic") : ""} ${STATUS_TEXT[s.status]}</span></div></div>
    <p>${esc(s.summary)}</p>
    ${s.status === "failed" && s.error ? `<div class="err">${esc(s.error)}</div>` : ""}
    ${s.status === "running" && s.label ? `<p class="muted">${esc(s.label)}</p>` : ""}
    <div class="row">
      <button class="btn" id="pop-log">Show Output</button>
      ${isCap ? `<button class="btn primary" data-act="tab:${id}">Open ${esc(s.title)}</button>`
              : `<button class="btn primary" id="pop-run" ${busy ? "disabled" : ""}>${s.status === "done" ? "Run Again" : s.status === "failed" ? "Retry" : "Run Stage"}</button>`}
    </div>`;
  if ($("#pop-run")) $("#pop-run").onclick = () => { runStages([id], true); hideStagePop(); };
  $("#pop-log").onclick = () => { S.filter = id; renderFilters(); rerenderTerm(); openTerm(); hideStagePop(); };
}
function hideStagePop() { $("#stage-pop").hidden = true; S.selStage = null; $$(".dk").forEach((d) => d.classList.remove("sel")); }
window.addEventListener("resize", () => { if (!$("#stage-pop").hidden) placePop(); });

// ---------------- Terminal (Quake drop-down) ----------------
const LOG = [];
function appendLog(e, live) {
  LOG.push(e);
  if (LOG.length > 6000) LOG.splice(0, LOG.length - 6000);
  if (!live) return;
  if (matches(e)) {
    const out = $("#q-out");
    out.insertAdjacentHTML("beforeend", lineHTML(e));
    while (out.childElementCount > 4000) out.firstElementChild.remove();
    scrollTerm();
    $("#q-count").textContent = plural(out.childElementCount, "line");
  }
  if (!$(`.q-filter[data-f="${e.stage}"]`)) renderFilters();
}
const matches = (e) => S.filter === "all" || e.stage === S.filter;
function lineHTML(e) {
  const t = new Date(e.ts * 1000).toLocaleTimeString("en-GB");
  return `<div class="ln ${e.lvl}"><span class="ts">${t}</span><span class="sg">${esc(stageTitle(e.stage))}</span><span class="m">${esc(e.msg)}</span></div>`;
}
function rerenderTerm() {
  const rows = LOG.filter(matches).slice(-4000);
  $("#q-out").innerHTML = rows.map(lineHTML).join("");
  $("#q-count").textContent = plural(rows.length, "line");
  scrollTerm(true);
}
function scrollTerm(force) { const o = $("#q-out"); if (S.follow || force) o.scrollTop = o.scrollHeight; }
function renderFilters() {
  const seen = new Set(LOG.map((l) => l.stage));
  const ids = ["all", ...S.snap.stages.map((s) => s.id).filter((id) => seen.has(id)), ...Object.keys(NAMED_STREAMS).filter((k) => seen.has(k) && !stageById(k))];
  $("#q-filters").innerHTML = ids.map((id) => `<button class="q-filter" data-f="${id}" aria-pressed="${S.filter === id}">${id === "all" ? "All output" : esc(stageTitle(id))}</button>`).join("");
  $$(".q-filter").forEach((b) => (b.onclick = () => { S.filter = b.dataset.f; renderFilters(); rerenderTerm(); }));
}
function openTerm() {
  const q = $("#quake");
  if (S.termOpen) return;
  S.termOpen = true;
  rerenderTerm(); renderToolbar(); // content first, then a pure transform slide
  q.hidden = false; q.classList.add("hiding");
  requestAnimationFrame(() => requestAnimationFrame(() => q.classList.remove("hiding")));
  setTimeout(() => $("#q-input").focus(), 60);
}
function closeTerm() {
  const q = $("#quake");
  if (!S.termOpen) return;
  S.termOpen = false; q.classList.add("hiding"); renderToolbar();
  setTimeout(() => { if (!S.termOpen) q.hidden = true; }, 230);
}
function toggleTerm() { S.termOpen ? closeTerm() : openTerm(); }
$("#q-close").onclick = closeTerm;
$("#q-clear").onclick = () => { LOG.length = 0; rerenderTerm(); };
$("#q-follow").onchange = (e) => { S.follow = e.target.checked; scrollTerm(); };
const cmdHistory = []; let hpos = 0;
$("#q-form").onsubmit = (ev) => {
  ev.preventDefault();
  const v = $("#q-input").value.trim();
  if (!v) return;
  cmdHistory.push(v); hpos = cmdHistory.length;
  $("#q-input").value = "";
  if (S.filter !== "all" && S.filter !== "shell") { S.filter = "all"; renderFilters(); rerenderTerm(); }
  act(() => api("/api/shell", { cmd: v }));
};
$("#q-input").addEventListener("keydown", (e) => {
  if (e.key === "ArrowUp" && hpos > 0) { e.preventDefault(); e.target.value = cmdHistory[--hpos]; }
  if (e.key === "ArrowDown") { e.preventDefault(); hpos = Math.min(cmdHistory.length, hpos + 1); e.target.value = cmdHistory[hpos] || ""; }
});
document.addEventListener("keydown", (e) => {
  const inField = e.target.matches("input, textarea, select") && e.target.id !== "q-input";
  if ((e.key === "`" || e.code === "Backquote") && !e.altKey && !e.metaKey && S.profile === "pc") {
    if (e.ctrlKey || (!inField && (e.target.id !== "q-input" || !e.target.value))) { e.preventDefault(); toggleTerm(); return; }
  }
  if (e.key === "Escape") {
    if (!$("#stage-pop").hidden) return hideStagePop();
    if (S.termOpen) return closeTerm();
    if (S.dialogs.length) { S.dialogs.shift(); renderDialog(); return; }
    $$(".menu").forEach((x) => x.classList.remove("open"));
  }
});

// ---------------- sheets ----------------
const linkify = (t) => esc(t).replace(/https:\/\/[^\s<]+/g, (u) => `<a href="#" data-url="${u}">${u}</a>`);
const SHEET_ICON = { license: "sdk", pick: "avd", upload: "vendor", choice: "app", info: "app", guide: "phone" };

function renderDialog() {
  const d = $("#dialog");
  const p = (S.snap.prompts || [])[0];
  const local = S.dialogs[0];
  if (!p && !local) { d.hidden = true; d.innerHTML = ""; return; }
  d.hidden = false;
  if (p) return promptSheet(p);
  d.innerHTML = local.html;
  local.bind(d);
}
const sheet = (iconName, title, body, footer, bodyCls = "") => `<div class="sheet" role="dialog" aria-modal="true" aria-label="${esc(title)}">
  <div class="sic">${mavIcon(iconName, 64)}</div><div class="stext"><h2>${esc(title)}</h2><div class="body ${bodyCls}">${body}</div></div><footer>${footer}</footer></div>`;

function promptSheet(p) {
  const d = $("#dialog");
  const answer = (a) => act(() => api("/api/prompt/" + p.id, { answer: a }));
  const ic = p.stage && STAGE_ICON[p.stage] ? STAGE_ICON[p.stage] : SHEET_ICON[p.kind] || "app";
  if (p.kind === "pick") {
    d.innerHTML = sheet(ic, p.title, `${linkify(p.body)}<input class="input" id="pick-q" placeholder="Filter" style="width:100%;margin-top:10px" aria-label="Filter the list"><ul class="pick-list" id="pick-list"></ul>`,
      `<span class="left" id="pick-sel">Nothing selected</span><button class="btn" id="dlg-cancel">Cancel</button><button class="btn primary" id="dlg-ok" disabled>Choose</button>`);
    let chosen = "";
    const draw = () => {
      const q = $("#pick-q").value.toLowerCase();
      $("#pick-list").innerHTML = [...new Set(p.options)].filter((o) => o.toLowerCase().includes(q)).slice(0, 400)
        .map((o) => `<li><button class="${o === chosen ? "sel" : ""}" data-o="${esc(o)}">${esc(o)}</button></li>`).join("");
      $$("#pick-list [data-o]").forEach((b) => { b.onclick = () => { chosen = b.dataset.o; $("#pick-sel").textContent = chosen; $("#dlg-ok").disabled = false; draw(); }; b.ondblclick = () => answer(b.dataset.o); });
    };
    $("#pick-q").oninput = draw; draw(); $("#pick-q").focus();
    $("#dlg-ok").onclick = () => answer(chosen);
    $("#dlg-cancel").onclick = () => answer("");
  } else if (p.kind === "upload") {
    d.innerHTML = sheet(ic, p.title, `${linkify(p.body)}<input type="file" id="apk-files" accept=".apk" multiple style="display:block;margin-top:12px">`,
      `<span class="left" id="up-info"></span><button class="btn" id="dlg-cancel">Cancel</button><button class="btn primary" id="dlg-ok" disabled>Upload</button>`);
    $("#apk-files").onchange = (e) => { $("#dlg-ok").disabled = !e.target.files.length; $("#up-info").textContent = `${e.target.files.length} file(s)`; };
    $("#dlg-ok").onclick = async () => {
      const fd = new FormData();
      for (const f of $("#apk-files").files) fd.append("apk", f);
      fd.append("prompt", p.id);
      $("#dlg-ok").disabled = true; $("#up-info").textContent = "Uploading…";
      await act(() => api("/api/upload", fd), "The upload failed.");
    };
    $("#dlg-cancel").onclick = () => answer("");
  } else {
    const opts = p.options.slice().reverse();
    d.innerHTML = sheet(ic, p.title, linkify(p.body),
      `<span class="left">${esc(stageTitle(p.stage))}</span>${opts.map((o, i) => `<button class="btn ${i === opts.length - 1 ? "primary" : ""}" data-ans="${esc(o)}">${esc(o)}</button>`).join("")}`,
      p.kind === "license" ? "license" : p.kind === "guide" ? "guide" : "");
    $$("[data-ans]", d).forEach((b) => (b.onclick = () => answer(b.dataset.ans)));
    const primary = $(".btn.primary", d); if (primary) primary.focus();
  }
  $$("[data-url]", d).forEach((a) => (a.onclick = (e) => { e.preventDefault(); openURL(a.dataset.url); }));
}

function localDialog(html, bind) {
  const entry = { html, bind: (d) => bind(d, close) };
  function close() { S.dialogs = S.dialogs.filter((x) => x !== entry); renderDialog(); }
  S.dialogs.push(entry); renderDialog();
}
// First run on the phone: what KorIoT calls you (kept on the phone only).
function askName() {
  localDialog(sheet("app", "Welcome to KorIoT",
    `<p>What should KorIoT call you? It greets you with it each time you open the app.</p>
     <label class="field"><span>Your name</span><input class="input" id="nm-in" autocomplete="given-name" spellcheck="false"></label>`,
    `<button class="btn primary" id="nm-ok">Continue</button>`),
    (d, close) => {
      const go = () => {
        const v = $("#nm-in", d).value.trim();
        if (!v) { $("#nm-in", d).focus(); return; }
        KorAndroid.setUserName(v); close(); setStatus("Hola, " + v);
      };
      $("#nm-ok", d).onclick = go;
      $("#nm-in", d).onkeydown = (e) => { if (e.key === "Enter") go(); };
      $("#nm-in", d).focus();
    });
}
function showMessage(title, msg) {
  setStatus(`${title} ${cap(msg)}`);
  localDialog(sheet("app", title, linkify(cap(msg)), `<button class="btn primary" id="msg-ok">OK</button>`),
    (d, close) => { $("#msg-ok", d).onclick = close; $("#msg-ok", d).focus(); });
}
function offerSetup(msg) {
  setStatus("The lab is not set up yet.");
  localDialog(sheet("avd", "koriot-lab can't start yet", linkify(cap(msg) + ".\n\nSet Up Everything downloads and prepares the emulator first. It only runs the stages that are missing."),
    `<button class="btn" id="os-cancel">Not Now</button><button class="btn primary" id="os-go">Set Up Everything</button>`),
    (d, close) => {
      $("#os-cancel", d).onclick = close;
      $("#os-go", d).onclick = () => { close(); act(() => api("/api/run", { setup: true }), "The setup could not start."); };
      $("#os-go", d).focus();
    });
}
// Vendor app picker: the known apps by name, or "Other…" with a package field.
function appPicker(id, value, disabled, wantOther) {
  const apps = (S.snap && S.snap.apps) || [];
  const known = apps.some((a) => a.package === value);
  const other = wantOther || (!!value && !known);
  return `<select class="input" id="${id}-sel" ${disabled ? "disabled" : ""}>
      ${value || other ? "" : `<option value="" selected>Choose an app…</option>`}
      ${apps.map((a) => `<option value="${esc(a.package)}" ${a.package === value ? "selected" : ""}>${esc(a.name)} (${esc(a.devices)})</option>`).join("")}
      <option value="*" ${other ? "selected" : ""}>Other app…</option></select>
    <input class="input app-other" id="${id}" value="${esc(value || "")}" placeholder="Android package, e.g. com.example.app" ${disabled ? "disabled" : ""} ${other ? "" : "hidden"}>`;
}
function wireAppPicker(root, id, onPick) {
  const sel = $(`#${id}-sel`, root), inp = $(`#${id}`, root);
  if (!sel) return;
  sel.onchange = () => {
    const v = sel.value;
    inp.hidden = v !== "*";
    if (v === "*") { inp.value = ""; inp.focus(); } else inp.value = v;
    if (onPick) onPick(v);
  };
}
const appSlug = (pkg) => { const a = appName(pkg); return a ? a.name.toLowerCase().replace(/[^a-z0-9]+/g, "") .replace(/\d+$/, "") || "app" : (pkg || "app").split(".").pop(); };
const capDefaultName = (pkg) => `${appSlug(pkg)}-${S.kind}`;
const appName = (pkg) => ((S.snap && S.snap.apps) || []).find((a) => a.package === pkg);

function settingsDialog() {
  const s = S.snap.settings;
  const body = `<div class="form-grid">
      <label class="field"><span>Memory</span><select class="input" id="set-ram">${[3072, 4096, 6144, 8192].map((m) => `<option value="${m}" ${s.ram_mb === m ? "selected" : ""}>${m / 1024} GB</option>`).join("")}</select></label>
      <label class="field"><span>Network capture</span><select class="input" id="set-proxy">
        <option value="wireguard" ${s.proxy_mode !== "regular" ? "selected" : ""}>WireGuard tunnel: all traffic, including MQTT (recommended)</option>
        <option value="regular" ${s.proxy_mode === "regular" ? "selected" : ""}>HTTP proxy: HTTP and HTTPS only</option></select></label>
      <label class="field"><span>Vendor app</span>${appPicker("set-pkg", s.package, false)}</label>
      <span class="muted" style="font-size:11px">Network mode applies the next time the virtual machine powers on. Memory changes after re-running the “Emulator” stage. Bluetooth is recorded on your real phone (Set Up Phone…).</span>
    </div>`;
  localDialog(sheet("avd", "Virtual Machine Settings", body, `<button class="btn" id="set-cancel">Cancel</button><button class="btn primary" id="set-save">Save</button>`),
    (d, close) => {
      $("#set-cancel", d).onclick = close;
      wireAppPicker(d, "set-pkg");
      $("#set-save", d).onclick = async () => {
        const next = { ...s, ram_mb: +$("#set-ram", d).value, proxy_mode: $("#set-proxy", d).value, package: $("#set-pkg", d).value.trim(),
          bluetooth: false };
        const r = await act(() => api("/api/settings", next), "The settings could not be saved.");
        if (r) { S.snap.settings = r; close(); renderPage(); }
      };
    });
}

boot().catch((e) => { document.body.innerHTML = `<p style="padding:20px;font:13px sans-serif;color:#fff">KorIoT Lab could not load: ${esc(e.message)}</p>`; });
