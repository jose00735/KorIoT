// KorIoT Console: a split panel that rises from the bottom of the window.
// Left: what KorIoT tells devices and clouds, step by step and readable.
// Right: the bytes on the wire, which the hub can record and save as a pcap.
"use strict";
(function () {
  const MAX_T = 2500, MAX_P = 4000;
  const C = {
    open: false, traces: [], packets: [], seen: new Set(), layer: "all", beats: false, q: "", pq: "",
    follow: true, pfollow: true, status: { recording: false }, sel: null, loaded: false, split: 0.55,
  };
  const el = (id) => document.getElementById(id);
  const e = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const hm = (t) => { const d = new Date(t); return d.toLocaleTimeString("en-GB") + "." + String(d.getMilliseconds()).padStart(3, "0"); };
  const kb = (n) => (n >= 1048576 ? (n / 1048576).toFixed(1) + " MB" : n >= 1024 ? (n / 1024).toFixed(1) + " KB" : n + " B");
  try { const v = parseFloat(localStorage.getItem("koriot.console.split")); if (v > 0.2 && v < 0.8) C.split = v; } catch { /* no storage */ }

  // ---------- readable details ----------
  const capNames = { switch: "power", brightness: "brightness", color_temp: "white temperature", color: "colour", light_effect: "scene",
    countdown: "timer", child_lock: "child lock", power_on_state: "after a power cut", indicator: "status light", power_meter: "meter" };
  function dpName(devId, key) {
    const H = window.Home; if (!H || !H.device) return "";
    const d = H.device(devId); const p = d && H.plugin(d.plugin); if (!p) return "";
    for (const c of p.capabilities || []) {
      if (c.bind && (c.bind.key === key || c.bind.mode_key === key || c.bind.colour_key === key)) {
        if (c.bind.mode_key === key) return "mode";
        return capNames[c.type] || c.type;
      }
      for (const [f, b] of Object.entries(c.fields || {})) if (b.key === key) return (capNames[c.type] || c.type) + " " + f;
      for (const r of c.requires || []) if (r.key === key) return "mode";
    }
    return "";
  }
  function dpsLine(devId, dps) {
    if (!dps || typeof dps !== "object") return "";
    return Object.entries(dps).map(([k, v]) => {
      const n = dpName(devId, k);
      return `<span class="cn-dp"><i>DP ${e(k)}${n ? " " + e(n) : ""}</i> = <b>${e(typeof v === "string" ? v : JSON.stringify(v))}</b></span>`;
    }).join(" ");
  }
  function details(t) {
    const f = t.fields || {};
    const rows = [];
    if (f.dps) rows.push(`<div class="cn-kv"><span>data points</span><div>${dpsLine(t.device, f.dps)}</div></div>`);
    for (const [k, v] of Object.entries(f)) {
      if (k === "dps" || (k === "payload" && f.dps)) continue;
      let val = typeof v === "object" ? JSON.stringify(v) : String(v);
      if (typeof v === "object" && val.length > 90) val = JSON.stringify(v, null, 1);
      rows.push(`<div class="cn-kv"><span>${e(k.replace(/_/g, " "))}</span><pre>${e(val.length > 4000 ? val.slice(0, 4000) + " …" : val)}</pre></div>`);
    }
    if (t.error) rows.push(`<div class="cn-kv err"><span>error</span><pre>${e(t.error)}</pre></div>`);
    return rows.join("");
  }
  const isBeat = (t) => /^heartbeat/.test(t.title || "") || (t.fields && /HEART_BEAT/.test(t.fields.command || ""));
  const arrow = (d) => (d === "out" ? "→" : d === "in" ? "←" : "•");
  const layerName = { command: "command", device: "device", cloud: "cloud", discovery: "discovery" };

  function traceHTML(t, i) {
    const who = t.name ? `<span class="cn-who">${e(t.name)}</span>` : "";
    const f = t.fields || {};
    let extra = f.dps ? `<span class="cn-sum">${dpsLine(t.device, f.dps)}</span>` : "";
    let title = f.dps ? (t.title || "").replace(/\s\{.*$/, "") : t.title;
    if (t.layer === "command" && f.raw) {
      title = `${f.capability}.${f.action} ${Object.entries(f.params || {}).map(([k, v]) => `${k}=${typeof v === "object" ? JSON.stringify(v) : v}`).join(" ")}`;
      extra = `<span class="cn-sum">→ ${dpsLine(t.device, f.raw)}</span>`;
    }
    return `<div class="cn-t ${e(t.dir)} ${t.error ? "bad" : ""}" data-i="${i}">
      <span class="ts">${hm(t.time)}</span><span class="ar">${arrow(t.dir)}</span><span class="ly ly-${e(t.layer)}">${e(layerName[t.layer] || t.layer)}</span>
      <span class="m">${who}${e(title)}${extra}${t.error ? ` <span class="cn-err">${e(t.error)}</span>` : ""}</span></div>`;
  }
  const tVisible = (t) => (C.layer === "all" || t.layer === C.layer) && (C.beats || !isBeat(t)) &&
    (!C.q || JSON.stringify(t).toLowerCase().includes(C.q));
  const pVisible = (p) => (C.beats || !/HEART_BEAT/.test(p.info || "")) &&
    (!C.pq || `${p.remote} ${p.local} ${p.info} ${p.proto} ${devName(p.device)}`.toLowerCase().includes(C.pq));
  const devName = (id) => { const d = id && window.Home && window.Home.device && window.Home.device(id); return d ? d.name : ""; };

  function packetHTML(p, i) {
    return `<div class="cn-p ${e(p.dir)} ${C.sel === p ? "sel" : ""}" data-i="${i}"><span>${hm(p.time)}</span><span class="ar">${arrow(p.dir)}</span>
      <span>${e(p.proto.toUpperCase())}</span><span title="${e(p.local)}">${e(p.remote)}</span><span class="n">${p.len}</span>
      <span class="inf">${devName(p.device) ? `<b>${e(devName(p.device))}</b> ` : ""}${e(p.info || "")}</span></div>`;
  }

  // ---------- rendering ----------
  function renderTraces() {
    const out = el("cn-traces"); if (!out) return;
    const list = C.traces.map((t, i) => [t, i]).filter(([t]) => tVisible(t)).slice(-800);
    out.innerHTML = list.length ? list.map(([t, i]) => traceHTML(t, i)).join("") :
      `<p class="cn-empty">Nothing yet. Switch a device on or off, sign in to a vendor account, or wait for a device to announce itself on your Wi-Fi.</p>`;
    if (C.follow) out.scrollTop = out.scrollHeight;
  }
  function renderPackets() {
    const out = el("cn-packets"); if (!out) return;
    const list = C.packets.map((p, i) => [p, i]).filter(([p]) => pVisible(p)).slice(-1200);
    out.innerHTML = list.length ? list.map(([p, i]) => packetHTML(p, i)).join("") :
      `<p class="cn-empty">No packets yet. The hub's connections to your devices and the devices' Wi-Fi announcements show up here.</p>`;
    if (C.pfollow) out.scrollTop = out.scrollHeight;
  }
  function renderStatus() {
    const s = C.status || {};
    const b = el("cn-rec"); if (!b) return;
    b.classList.toggle("on", !!s.recording);
    b.innerHTML = s.recording ? `<span class="rd"></span>Stop` : `<span class="rd"></span>Record`;
    const since = s.recording && s.since ? Math.max(0, Math.round((Date.now() - new Date(s.since)) / 1000)) : 0;
    el("cn-recinfo").textContent = s.recording ? `recording ${String(Math.floor(since / 60)).padStart(2, "0")}:${String(since % 60).padStart(2, "0")} · ${s.packets} packets · ${kb(s.bytes || 0)}${s.full ? " · full" : ""}`
      : s.packets ? `last recording: ${s.packets} packets · ${kb(s.bytes || 0)}` : `${C.packets.length} recent packets`;
  }
  function showHex(p) {
    const box = el("cn-hex"); if (!box) return;
    if (!p) { box.hidden = true; return; }
    const bytes = (p.hex || "").match(/../g) || [];
    let rows = "";
    for (let o = 0; o < bytes.length; o += 16) {
      const chunk = bytes.slice(o, o + 16);
      const asc = chunk.map((h) => { const c = parseInt(h, 16); return c >= 32 && c < 127 ? String.fromCharCode(c) : "."; }).join("");
      rows += `${o.toString(16).padStart(4, "0")}  ${chunk.join(" ").padEnd(47)}  ${e(asc)}\n`;
    }
    box.hidden = false;
    box.innerHTML = `<div class="cn-hexhead">${e(p.dir === "out" ? "to" : "from")} ${e(p.remote)} · ${e(p.proto.toUpperCase())} · ${p.len} bytes${p.len > bytes.length ? ` (first ${bytes.length} shown; save the pcap for all)` : ""}${p.info ? " · " + e(p.info) : ""}<button class="q-btn" id="cn-hexclose">Close</button></div><pre>${rows}</pre>`;
    el("cn-hexclose").onclick = () => { C.sel = null; showHex(null); renderPackets(); };
  }

  // ---------- data ----------
  function addTrace(t, render) {
    if (t.seq && C.seen.has("t" + t.seq)) return;
    if (t.seq) C.seen.add("t" + t.seq);
    C.traces.push(t);
    if (C.traces.length > MAX_T) C.traces.splice(0, C.traces.length - MAX_T);
    if (render && C.open && tVisible(t)) {
      const out = el("cn-traces");
      if (out.querySelector(".cn-empty")) out.innerHTML = "";
      out.insertAdjacentHTML("beforeend", traceHTML(t, C.traces.length - 1));
      if (C.follow) out.scrollTop = out.scrollHeight;
    }
  }
  function addPacket(p, render) {
    if (p.seq && C.seen.has("p" + p.seq)) return;
    if (p.seq) C.seen.add("p" + p.seq);
    C.packets.push(p);
    if (C.packets.length > MAX_P) C.packets.splice(0, C.packets.length - MAX_P);
    if (C.status.recording) { C.status.packets = (C.status.packets || 0) + 1; C.status.bytes = (C.status.bytes || 0) + p.len; }
    if (render && C.open && pVisible(p)) {
      const out = el("cn-packets");
      if (out.querySelector(".cn-empty")) out.innerHTML = "";
      out.insertAdjacentHTML("beforeend", packetHTML(p, C.packets.length - 1));
      if (C.pfollow) out.scrollTop = out.scrollHeight;
      renderStatus();
    }
  }
  async function load() {
    try {
      const r = await fetch("/api/home/net", { headers: { "X-KorIoT": "1" } });
      if (!r.ok) throw new Error(r.statusText);
      const j = await r.json();
      (j.traces || []).forEach((t) => addTrace(t, false));
      (j.packets || []).forEach((p) => addPacket(p, false));
      C.traces.sort((a, b) => new Date(a.time) - new Date(b.time));
      C.status = j.status || C.status;
      C.loaded = true;
    } catch (err) {
      el("cn-recinfo").textContent = "the hub's log isn't reachable: " + err.message;
    }
    if (window.Home && window.Home.loadPlugins) window.Home.loadPlugins().catch(() => {});
    renderTraces(); renderPackets(); renderStatus();
  }
  async function post(path, body) {
    const r = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json", "X-KorIoT": "1" }, body: JSON.stringify(body || {}) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(j.error || r.statusText);
    return j;
  }

  // ---------- open / close ----------
  function open() {
    const c = el("console"); if (C.open) return;
    C.open = true; layout(); toolbar();
    // fill it first (briefly), then slide: rendering during the slide drops frames
    const go = () => { c.hidden = false; c.classList.add("hiding"); requestAnimationFrame(() => requestAnimationFrame(() => c.classList.remove("hiding"))); };
    Promise.race([load(), new Promise((r) => setTimeout(r, 120))]).then(go);
  }
  function close() {
    const c = el("console"); if (!C.open) return;
    C.open = false; c.classList.add("hiding"); toolbar();
    setTimeout(() => { if (!C.open) c.hidden = true; }, 230);
  }
  function toggle() { C.open ? close() : open(); }
  function toolbar() { document.querySelectorAll('[data-act="console"]').forEach((b) => b.classList.toggle("on", C.open)); }
  function layout() { el("cn-split").style.gridTemplateColumns = document.body.classList.contains("shell-phone") ? "" : `${C.split}fr 5px ${1 - C.split}fr`; }

  function wire() {
    el("cn-close").onclick = close;
    document.querySelectorAll('[data-act="console"]').forEach((b) => b.addEventListener("click", (ev) => { ev.preventDefault(); ev.stopPropagation(); toggle(); }));
    el("cn-layers").onclick = (ev) => {
      const b = ev.target.closest("[data-l]"); if (!b) return;
      C.layer = b.dataset.l;
      el("cn-layers").querySelectorAll("[data-l]").forEach((x) => x.setAttribute("aria-pressed", x === b));
      renderTraces();
    };
    el("cn-beats").onchange = (ev) => { C.beats = ev.target.checked; renderTraces(); renderPackets(); };
    el("cn-q").oninput = (ev) => { C.q = ev.target.value.trim().toLowerCase(); renderTraces(); };
    el("cn-pq").oninput = (ev) => { C.pq = ev.target.value.trim().toLowerCase(); renderPackets(); };
    el("cn-clear").onclick = () => { C.traces = []; renderTraces(); };
    el("cn-pclear").onclick = () => { C.packets = []; C.sel = null; showHex(null); renderPackets(); renderStatus(); post("/api/home/net/clear").catch(() => {}); };
    el("cn-traces").onclick = (ev) => {
      const row = ev.target.closest(".cn-t"); if (!row) return;
      const nx = row.nextElementSibling;
      if (nx && nx.classList.contains("cn-d")) { nx.remove(); row.classList.remove("open"); return; }
      row.classList.add("open");
      row.insertAdjacentHTML("afterend", `<div class="cn-d">${details(C.traces[+row.dataset.i]) || "<i>no details</i>"}</div>`);
    };
    el("cn-traces").onscroll = (ev) => { const o = ev.target; C.follow = o.scrollTop + o.clientHeight >= o.scrollHeight - 8; };
    el("cn-packets").onscroll = (ev) => { const o = ev.target; C.pfollow = o.scrollTop + o.clientHeight >= o.scrollHeight - 8; };
    el("cn-packets").onclick = (ev) => {
      const row = ev.target.closest(".cn-p"); if (!row) return;
      C.sel = C.packets[+row.dataset.i];
      el("cn-packets").querySelectorAll(".sel").forEach((x) => x.classList.remove("sel"));
      row.classList.add("sel"); showHex(C.sel);
    };
    el("cn-rec").onclick = async () => {
      try { C.status = await post("/api/home/net/record", { on: !C.status.recording }); } catch (err) { el("cn-recinfo").textContent = err.message; }
      renderStatus();
    };
    el("cn-save").onclick = async () => {
      const b = el("cn-save"); b.disabled = true;
      try {
        const r = await post("/api/desk/net/save-pcap", { recorded: !!(C.status.packets) });
        const name = r.path.split(/[\\/]/).pop();
        if (window.setStatus) window.setStatus(`Saved ${name} (${kb(r.bytes)}) to your Downloads folder`);
        C.saved = name;
        el("cn-recinfo").innerHTML = `saved ${e(name)} (${kb(r.bytes)}) to Downloads · <a href="#" id="cn-show">Show</a>`;
        el("cn-show").onclick = (ev) => { ev.preventDefault(); post("/api/open", { what: "downloads" }).catch(() => {}); };
      } catch (err) { el("cn-recinfo").textContent = "could not save: " + err.message; }
      b.disabled = false;
    };
    // drag the divider
    const div = el("cn-div");
    div.onpointerdown = (ev) => {
      div.setPointerCapture(ev.pointerId);
      const box = el("cn-split").getBoundingClientRect();
      div.onpointermove = (m) => { C.split = Math.min(0.8, Math.max(0.2, (m.clientX - box.left) / box.width)); layout(); };
      div.onpointerup = () => { div.onpointermove = null; try { localStorage.setItem("koriot.console.split", C.split); } catch { /* none */ } };
    };
    document.addEventListener("keydown", (ev) => {
      if (((ev.code === "Backquote" && ev.ctrlKey && ev.shiftKey) || ev.key === "F2") && !document.body.classList.contains("prof-member")) { ev.preventDefault(); toggle(); return; }
      if (ev.key === "Escape" && C.open && !document.querySelector(".sheet")) close();
    }, true);
    setInterval(() => { if (C.open && C.status.recording) renderStatus(); }, 1000);
  }

  window.KorConsole = {
    hubEvent(ev) { if (ev.type === "trace") addTrace(ev.data, true); else if (ev.type === "packet") addPacket(ev.data, true); },
    deskTrace(t) { addTrace(t, true); },
    open, close, toggle,
  };
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", wire); else wire();
})();
