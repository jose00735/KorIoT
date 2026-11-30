// The verbose panel: three live streams of what this KorIoT does (the
// message bus, its own decisions, its link with the hub), turned off and
// on, downloaded as a zip of three files. Phones open it with Volume up,
// down, up within 2 seconds; the PC from Hubs › Verbose.
window.Verbose = (() => {
  const STREAMS = [
    ["broker", "Broker", "The message bus: connections, logins, subscriptions, and each message in and out (topic and size; never its content)."],
    ["process", "Internal", "What this app decides and does: hosting, direct control, Wi-Fi checks, permissions, requests waiting for the owner."],
    ["hub", "Hub link", "Requests between this device and its hub, their answers and timing, and the live event stream."],
  ];
  const V = { lines: { broker: [], process: [], hub: [] }, seq: 0, tab: "process", paused: false, timer: null, layer: null, enabled: true };
  const fmt = (t) => { const d = new Date(t); return d.toLocaleTimeString([], { hour12: false }) + "." + String(d.getMilliseconds()).padStart(3, "0"); };

  async function poll() {
    try {
      const r = await api(`/api/desk/verbose?since=${V.seq}`);
      V.enabled = r.enabled;
      for (const l of r.lines) {
        const a = V.lines[l.stream] || (V.lines[l.stream] = []);
        a.push(l);
        if (a.length > 1500) a.splice(0, a.length - 1500);
        if (l.seq > V.seq) V.seq = l.seq;
      }
      if (r.lines.length || !V.drawn) draw();
      head();
    } catch (e) { const s = V.layer && V.layer.querySelector("#vb-state"); if (s) s.textContent = cap(e.message); }
  }

  function head() {
    const L = V.layer; if (!L) return;
    $("#vb-rec", L).textContent = V.enabled ? "Recording: On" : "Recording: Off";
    $("#vb-rec", L).classList.toggle("primary", !V.enabled);
    $("#vb-pause", L).textContent = V.paused ? "Resume" : "Pause";
    $$("[data-vb]", L).forEach((b) => b.classList.toggle("on", b.dataset.vb === V.tab));
    const n = (V.lines[V.tab] || []).length;
    $("#vb-state", L).textContent = `${n} line${n === 1 ? "" : "s"}${V.enabled ? "" : " · not recording"}`;
  }

  function draw() {
    const L = V.layer; if (!L || V.paused) return;
    V.drawn = true;
    const box = $("#vb-list", L);
    const atEnd = box.scrollTop + box.clientHeight >= box.scrollHeight - 30;
    const ls = V.lines[V.tab] || [];
    box.innerHTML = ls.length ? ls.slice(-600).map((l) => `<div class="vb-l ${l.level}"><span class="vb-t">${fmt(l.time || l.t)}</span>${esc(l.text)}</div>`).join("")
      : `<p class="muted">Nothing yet.${V.enabled ? "" : " Recording is off."}</p>`;
    if (atEnd) box.scrollTop = box.scrollHeight;
    $("#vb-desc", L).textContent = STREAMS.find((s) => s[0] === V.tab)[2];
  }

  async function zip() {
    try {
      const r = await api("/api/desk/verbose/zip", {});
      if (window.KorAndroid && KorAndroid.saveDownload) {
        KorAndroid.saveDownload(r.name, r.b64);
        setStatus(r.sealed ? `Saved ${r.name} in Downloads (only your hub can open it)` : `Saved ${r.name} in Downloads`);
        return;
      }
      const bin = atob(r.b64), bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
      const a = document.createElement("a");
      a.href = URL.createObjectURL(new Blob([bytes], { type: "application/zip" }));
      a.download = r.name; document.body.appendChild(a); a.click(); a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
      setStatus(`Saved ${r.name}`);
    } catch (e) { showMessage("The verbose logs couldn't be saved.", e.message); }
  }

  async function setRecording(on) {
    try { const r = await api("/api/desk/verbose", { enabled: on }, "PUT"); V.enabled = r.enabled; head(); setStatus(on ? "Verbose recording on" : "Verbose recording off"); }
    catch (e) { showMessage("Couldn't change verbose recording.", e.message); }
  }

  function open(tab) {
    if (tab && V.lines[tab]) V.tab = tab;
    if (V.layer) { draw(); head(); return; }
    const L = document.createElement("div");
    L.className = "vb-layer";
    L.innerHTML = `<div class="vb-win" role="dialog" aria-label="Verbose">
      <div class="vb-top"><b>Verbose</b><div class="seg-ctl vb-tabs">${STREAMS.map(([id, name]) => `<button data-vb="${id}">${name}</button>`).join("")}</div>
        <span class="vb-sp"></span><button class="btn" id="vb-close">Close</button></div>
      <p class="muted small" id="vb-desc"></p>
      <div class="vb-list" id="vb-list"></div>
      <div class="vb-bot"><span class="muted small" id="vb-state"></span><span class="vb-sp"></span>
        <button class="btn" id="vb-rec"></button><button class="btn" id="vb-pause"></button><button class="btn" id="vb-clear">Clear</button><button class="btn primary" id="vb-zip">Download (.zip)</button></div></div>`;
    document.body.appendChild(L);
    V.layer = L; V.drawn = false;
    $$("[data-vb]", L).forEach((b) => (b.onclick = () => { V.tab = b.dataset.vb; V.paused = false; draw(); head(); }));
    $("#vb-close", L).onclick = close;
    $("#vb-pause", L).onclick = () => { V.paused = !V.paused; if (!V.paused) draw(); head(); };
    $("#vb-clear", L).onclick = () => api("/api/desk/verbose/clear", { stream: V.tab }).then(() => { V.lines[V.tab] = []; draw(); head(); });
    $("#vb-rec", L).onclick = () => setRecording(!V.enabled);
    $("#vb-zip", L).onclick = zip;
    L.addEventListener("keydown", (e) => { if (e.key === "Escape") close(); });
    head(); poll();
    V.timer = setInterval(poll, 1000);
  }

  function close() {
    clearInterval(V.timer); V.timer = null;
    if (V.layer) V.layer.remove();
    V.layer = null;
  }

  return { open, close, zip, setRecording, streams: STREAMS };
})();
// Android calls this after Volume up, down, up (MainActivity).
window.korVerbose = () => Verbose.open();
