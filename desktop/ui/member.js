"use strict";
// Family members, tenants and guests: their settings, and Capture Logs, which
// takes the place of the consoles. A capture records what the app did (calls
// to the hub, events, errors) and is saved in Downloads sealed to the home's
// hub: only that hub can open it (Home › Open a Family Log Capture… on the PC).
window.Member = (() => {
  const R = { on: false, started: 0, entries: [], es: null, timer: null };
  const dapi = (p, body, method) => api("/api/desk" + p, body, method);
  const MAX = 5000;

  function add(kind, data) {
    if (!R.on) return;
    R.entries.push({ t: Date.now(), kind, ...data });
    if (R.entries.length > MAX) R.entries.splice(0, R.entries.length - MAX);
  }

  // hooks: every API call, the status line, errors
  const origApi = window.api;
  window.api = async function (path, body, method) {
    const t0 = performance.now();
    try {
      const r = await origApi(path, body, method);
      if (!/\/logs\/seal|\/diag$/.test(path)) add("api", { method: method || (body === undefined ? "GET" : "POST"), path, ms: Math.round(performance.now() - t0), body: body && JSON.stringify(body).slice(0, 400) });
      return r;
    } catch (e) {
      add("api", { method: method || (body === undefined ? "GET" : "POST"), path, ms: Math.round(performance.now() - t0), error: String(e && e.message || e) });
      throw e;
    }
  };
  const origStatus = window.setStatus;
  window.setStatus = function (t) { add("status", { text: String(t) }); return origStatus.apply(this, arguments); };
  window.addEventListener("error", (e) => add("error", { text: e.message, where: `${e.filename || ""}:${e.lineno || ""}` }));
  window.addEventListener("unhandledrejection", (e) => add("error", { text: String(e.reason && e.reason.message || e.reason) }));

  const fmt = (ms) => { const s = Math.floor(ms / 1000); return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`; };
  function badge() {
    const b = $("#sb-logs"); if (!b) return;
    b.classList.toggle("rec", R.on);
    b.textContent = R.on ? `● ${I18n.t("Recording")} ${fmt(Date.now() - R.started)}` : I18n.t("Capture Logs");
  }

  function start() {
    R.on = true; R.started = Date.now(); R.entries = [];
    add("start", { ua: navigator.userAgent, screen: `${screen.width}x${screen.height}`, profile: S.profile, lang: I18n.lang });
    try {
      R.es = new EventSource("/api/home/events");
      R.es.onmessage = (m) => { try { const e = JSON.parse(m.data); add("event", { type: e.type, device: e.device_id, data: e.data }); } catch { /* not JSON */ } };
      R.es.onerror = () => add("error", { text: "lost the event stream from the hub" });
    } catch { /* no events */ }
    R.timer = setInterval(badge, 1000); badge();
    setStatus("Recording: use the app as usual, then stop");
  }

  async function stop() {
    R.on = false;
    if (R.es) R.es.close();
    clearInterval(R.timer); badge();
    let diag = null;
    try { diag = await dapi("/diag"); } catch (e) { diag = { error: e.message }; }
    const bundle = { app: "KorIoT", started: R.started, stopped: Date.now(), profile: S.profile, entries: R.entries, diag };
    const sealed = await dapi("/logs/seal", { data: JSON.stringify(bundle) });
    let where = "";
    if (window.KorAndroid && KorAndroid.saveDownload) where = KorAndroid.saveDownload(sealed.name, sealed.b64, "application/octet-stream");
    else {
      const a = document.createElement("a");
      a.href = "data:application/octet-stream;base64," + sealed.b64; a.download = sealed.name;
      document.body.appendChild(a); a.click(); a.remove(); where = "Downloads/" + sealed.name;
    }
    if (!where) throw new Error("the file couldn't be saved in Downloads");
    localDialog(sheet("report", "Log saved", `<p>${esc(I18n.t("Saved as"))} <b>${esc(where)}</b>.</p><p>${esc(I18n.t("Send it to the home's owner (WhatsApp works). It's sealed: only the home's hub can open it."))}</p>`,
      `<button class="btn primary" id="lg-ok">OK</button>`, "hform"), (d, close) => { $("#lg-ok", d).onclick = close; });
  }

  function capture() {
    if (R.on) return act(stop, "The log couldn't be saved.");
    localDialog(sheet("report", "Capture Logs", `<p>Records what this app does while you use it: what it asks the home's hub, what the hub answers, and any errors. Nothing from other apps.</p>
      <p>When you stop, the log is saved in Downloads, sealed so that only the home's hub can open it. Send it to the home's owner so they can see what went wrong.</p>`,
      `<button class="btn" id="lg-no">Cancel</button><button class="btn primary" id="lg-go">Start Recording</button>`, "hform"),
      (d, close) => { $("#lg-no", d).onclick = close; $("#lg-go", d).onclick = () => { close(); start(); }; });
  }

  async function settings() {
    let su = {}, hs = {};
    try { su = await dapi("/setup"); } catch { /* older */ }
    try { hs = await dapi("/hosting"); } catch { /* older */ }
    const s = su.setup || {};
    localDialog(sheet("app", "Settings", `<div class="form-grid">
        <label class="field"><span>Your name</span><input class="input" id="st-name" value="${esc(s.name || "")}" autocomplete="given-name" spellcheck="false"></label>
        <label class="field"><span>Language</span><select class="input" id="st-lang"><option value="es" ${I18n.lang === "es" ? "selected" : ""}>Español</option><option value="en" ${I18n.lang === "en" ? "selected" : ""}>English</option></select></label></div>
      <div class="group-title">Problems?</div>
      <p class="muted">Capture Logs records what the app does and saves it, sealed for the home's owner.</p>
      <div class="h-empty-btns"><button class="btn" id="st-logs">${R.on ? "Stop and Save the Log" : "Capture Logs…"}</button></div>
      <div class="group-title">This home</div>
      <p class="muted">You use ${esc(su.home || "this home")} with the devices its owner shares with you.</p>
      <p class="muted">${hs.running ? (hs.hosted && hs.hosted.length ? `This phone reaches ${hs.hosted.length} ${hs.hosted.length === 1 ? "device" : "devices"} near it for the home, and passes on the owner's orders to them.` : "This phone tells the home which devices are near it. If the owner adds one, this phone passes on the owner's orders to it.") : ""}${hs.running && !hs.connected ? " " + I18n.t("Not connected to the home right now.") : ""}</p>
      <div class="h-empty-btns"><button class="btn danger" id="st-leave">Leave This Home…</button></div>`,
      `<button class="btn" id="st-cancel">Cancel</button><button class="btn primary" id="st-save">Save</button>`, "hform"),
      (d, close) => {
        $("#st-cancel", d).onclick = close;
        $("#st-logs", d).onclick = () => { close(); capture(); };
        $("#st-leave", d).onclick = () => {
          if (!confirmInline($("#st-leave", d), I18n.t("Leave for Good"))) return;
          act(async () => { await dapi("/leave", {}); location.reload(); }, "Couldn't leave the home.");
        };
        $("#st-save", d).onclick = () => act(async () => {
          const name = $("#st-name", d).value.trim(), lang = $("#st-lang", d).value;
          await dapi("/setup", { lang, profile: "member", name }, "PUT");
          if (window.KorAndroid && KorAndroid.setUserName && name) KorAndroid.setUserName(name);
          close();
          if (lang !== I18n.lang) location.reload();
        }, "The settings couldn't be saved.");
      });
  }

  // the owner, on the PC: open a capture a family phone sent
  function openLog() {
    const inp = document.createElement("input");
    inp.type = "file"; inp.accept = ".korlog,application/octet-stream";
    inp.onchange = () => {
      const f = inp.files[0]; if (!f) return;
      const rd = new FileReader();
      rd.onload = () => act(async () => {
        const b64 = String(rd.result).replace(/^data:[^,]*,/, "");
        const r = await dapi("/logs/open", { name: f.name, b64 });
        const d = r.data || {};
        let who = r.person;
        try { const p = (await api("/api/home/people")).find((x) => x.id === r.person); if (p) who = p.name; } catch { /* keep the id */ }
        const saveZip = (name, z) => {
          const bin = atob(z), bytes = new Uint8Array(bin.length);
          for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
          const a = document.createElement("a");
          a.href = URL.createObjectURL(new Blob([bytes], { type: "application/zip" })); a.download = name;
          document.body.appendChild(a); a.click(); a.remove();
        };
        if (r.zip) { // a phone's verbose streams: three files in a zip
          localDialog(sheet("report", `Verbose logs from ${who || "a family phone"}`, `<p>${esc(new Date(r.time * 1000).toLocaleString())}: the phone's broker, internal and hub-link streams, as three files in a zip.</p><p class="muted">Saved as ${esc(r.saved)}</p>`,
            `<button class="btn" id="lo-ok">Done</button><button class="btn primary" id="lo-zip">Save the Zip…</button>`, "hform"), (dl, close) => {
            $("#lo-ok", dl).onclick = close;
            $("#lo-zip", dl).onclick = () => saveZip(r.zip_name || "verbose.zip", r.zip);
          });
          return;
        }
        const vz = d.verbose ? `<div class="sub-title">Verbose streams</div>${Object.entries(d.verbose).map(([k, v]) => `<details><summary>${esc({ broker: "Broker", process: "Internal", hub: "Hub link" }[k] || k)}</summary><pre class="log-pre">${esc(v)}</pre></details>`).join("")}` : "";
        const rows = (d.entries || []).slice(-400).map((e) => `<tr><td>${esc(new Date(e.t).toLocaleTimeString())}</td><td>${esc(e.kind)}</td><td>${esc(
          e.kind === "api" ? `${e.method} ${e.path}${e.error ? " → " + e.error : ` (${e.ms} ms)`}` : e.kind === "event" ? `${e.type} ${e.device || ""}` : e.text || e.ua || "")}</td></tr>`).join("");
        localDialog(sheet("report", `Log from ${who || "a family phone"}`, `<p class="muted">${esc(new Date((d.started || 0)).toLocaleString())} – ${esc(new Date((d.stopped || 0)).toLocaleTimeString())} · ${(d.entries || []).length} entries · KorIoT ${esc((d.diag && d.diag.version) || "?")} on ${esc((d.diag && d.diag.os) || "?")}<br>Saved as ${esc(r.saved)}</p>
          <div class="log-box"><table class="list"><thead><tr><th style="width:80px">Time</th><th style="width:60px">What</th><th>Detail</th></tr></thead><tbody>${rows}</tbody></table>
          ${d.diag && d.diag.log ? `<div class="sub-title">The phone's own log</div><pre class="log-pre">${esc(d.diag.log.join("\n"))}</pre>` : ""}${vz}</div>`,
          `<button class="btn primary" id="lo-ok">Done</button>`, "hform wide"), (dl, close) => { $("#lo-ok", dl).onclick = close; });
      }, "The log couldn't be opened.");
      rd.readAsDataURL(f);
    };
    inp.click();
  }

  return { capture, settings, openLog, get recording() { return R.on; } };
})();
