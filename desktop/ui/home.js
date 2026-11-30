"use strict";
// KorIoT Home: devices, energy, automations and hubs, in the same Mavericks
// window as the Lab. Talks to /api/home/* (the active hub: this PC or the
// Raspberry Pi, proxied by the PC app) and /api/desk/* (PC-only: hubs, pairing).

const Home = (() => {
  const H = {
    st: null, tab: "devices", room: "all", energyDev: "all", range: "24h", energy: null, breakdown: [],
    hubs: null, es: null, offline: "", sheetDev: null, loading: false,
  };
  const ALL_TABS = [["devices", "Devices", "grid"], ["energy", "Energy", "bolt"], ["rules", "Automations", "clock"], ["people", "People", "phone"], ["hubs", "Hubs", "hub"]];
  // a family phone (signed in with a person's token) sees only its devices and energy
  const member = () => !!(H.st && H.st.me && H.st.me.role !== "owner");
  const tabList = () => member() ? ALL_TABS.filter(([id]) => id !== "hubs" && id !== "people") : ALL_TABS;
  const PI_STAGES = ["pi-card", "pi-connect", "pi-install", "pi-pair"];
  const KIND_ICON = { outlet: ["outlet", "outletOn"], light: ["light", "lightOn"], speaker: ["speaker", "speakerOn"] };
  const DAYS = ["S", "M", "T", "W", "T", "F", "S"];
  const DAY_NAMES = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

  const hapi = (p, body, method) => api("/api/home" + p, body, method);
  // sheets with form layout (the Lab's sheets keep pre-wrapped text)
  const hsheet = (ic, title, body, footer, wide) => sheet(ic, title, body, footer, "hform" + (wide ? " wide" : ""));
  const dapi = (p, body, method) => api("/api/desk" + p, body, method);
  const devs = () => (H.st && H.st.devices) || [];
  const dev = (id) => devs().find((d) => d.id === id);
  const has = (d, c) => (d.capabilities || []).includes(c);
  const val = (d, c, f) => d.state && d.state[c] ? d.state[c][f] : undefined;
  const isOn = (d) => !!val(d, "switch", "on");
  const watts = (d) => val(d, "power_meter", "watts");
  const fmtW = (w) => w === undefined || w === null ? "" : w === 0 ? "0 W" : w >= 1000 ? `${(w / 1000).toFixed(2)} kW` : `${w >= 100 ? Math.round(w) : (+w).toFixed(1)} W`;
  const money = (x, cur) => {
    try { return new Intl.NumberFormat(undefined, { style: "currency", currency: cur || "COP", maximumFractionDigits: cur === "COP" ? 0 : 2 }).format(x); }
    catch { return `${Math.round(x)} ${cur || ""}`; }
  };
  const hubName = () => (H.st && H.st.hub && H.st.hub.name) || "This PC";
  const activeHub = () => (H.hubs && H.hubs.hubs || []).find((h) => h.active);

  // ---------------- data ----------------
  async function boot() {
    await reload();
    plugins().catch(() => {});
    await loadHubs();
    connect();
    setInterval(() => { if (S.section === "home" && H.tab === "hubs") loadHubs(); }, 15000);
    setInterval(() => { if (S.section === "home" && H.tab === "energy") loadEnergy(); }, 60000);
    setInterval(() => { if (H.offline) reload(); }, 10000);
  }

  async function reload() {
    try {
      H.st = await hapi("/state");
      H.offline = "";
      document.body.classList.toggle("member", member());
      if (!member() && (!H.nearbyAt || Date.now() - H.nearbyAt > 60000)) { H.nearbyAt = Date.now(); loadNearby(); }
      if (member() && S.profile !== "member") setProfile("member");
    } catch (e) {
      H.offline = e.message;
    }
    if (S.section === "home") { tree(); tabs(); page(); toolbar(); }
  }

  async function loadHubs() {
    try { H.hubs = await dapi("/hubs"); } catch { /* keep the last list */ }
    try { H.share = await dapi("/hubs/share"); } catch { /* older build */ }
    try { H.bus = member() ? null : await hapi("/bus"); } catch { H.bus = null; }
    if (S.section === "home") { tree(); toolbar(); if (H.tab === "hubs") renderHubs(); }
  }

  function connect() {
    if (H.es) H.es.close();
    H.es = new EventSource("/api/home/events");
    H.es.onmessage = (m) => onEvent(JSON.parse(m.data));
    H.es.onerror = () => { if (S.section === "home") setStatus(`Reconnecting to ${hubName()}…`); };
    H.es.onopen = () => {
      if (S.section === "home") setStatus("Ready");
      if (H.offline) reload();
      if (!member() && window.People) People.loadApprovals(); // requests that came while this screen was away
    };
  }

  function onEvent(e) {
    if (!H.st) return;
    switch (e.type) {
      case "device.state": {
        const i = H.st.devices.findIndex((d) => d.id === e.device_id);
        if (i >= 0) H.st.devices[i] = e.data; else H.st.devices.push(e.data);
        if (S.section !== "home") return;
        if (H.tab === "devices") updateTile(e.data);
        if (H.sheetDev === e.device_id) updateDeviceSheet();
        tree(); toolbar();
        return;
      }
      case "config": case "hub.role": return reload();
      case "people": // joined, left, or permissions changed: members see their new devices now
        reload();
        return;
      case "approval": { // an order waiting for the owner, or the answer to the one who asked
        const a = e.data || {};
        if (!member()) { if (window.People) People.approval(a); return; }
        if (a.status === "allowed") setStatus(a.result ? `${a.device_name}: ${a.result}` : `Allowed: ${a.device_name} done`);
        else if (a.status === "denied") showMessage(`${a.device_name}: not allowed this time`, "The owner didn't allow it.");
        else if (a.status === "expired") showMessage(`${a.device_name}: no answer`, "The owner didn't answer in 2 minutes. Try again, or use it from its own Wi-Fi.");
        return;
      }
      case "trace":
      case "packet":
        if (window.KorConsole) window.KorConsole.hubEvent(e);
        return;
      case "alert":
        hapi("/state").then((st) => { H.st.alerts = st.alerts; if (S.section === "home" && H.tab === "devices") renderDevices(); });
        if (e.data && e.data.title) setStatus(`${e.data.title}: ${e.data.detail}`);
        return;
    }
  }

  function onLabEvent(e) {
    if (S.section !== "home") return;
    if (e.t === "stage" && PI_STAGES.includes(e.stage)) {
      if (H.tab === "hubs") renderPiSteps();
      if (e.status === "done" && e.stage === "pi-pair") { loadHubs(); reconnectAfterSwitch(); }
    }
  }

  function reconnectAfterSwitch() { connect(); reload(); }

  // Back to the app (phone woke up, window shown again): the stream may have
  // been cut while away, so reconnect it and show what the hub has now.
  let lastResume = 0;
  function resume() {
    const now = Date.now();
    if (now - lastResume < 3000) return;
    lastResume = now;
    if (!H.es || H.es.readyState === 2) connect();
    reload();
  }
  window.korResume = resume;
  document.addEventListener("visibilitychange", () => { if (document.visibilityState === "visible") resume(); });

  // ---------------- chrome: toolbar, sidebar, tabs ----------------
  function toolbar() {
    const ah = activeHub();
    const name = ah ? ah.name : "This PC";
    const online = ah ? ah.online : true;
    const l = $("#tb-hub-l"); if (l) l.textContent = name;
    const pill = $("#mb-hub");
    if (pill) {
      pill.className = "vm-status home-only " + (H.offline || !online ? "down" : "on");
      $("#hub-pill-text").textContent = H.offline ? `Hub: ${name} (not answering)` : `Hub: ${name}`;
    }
  }

  function tree() {
    const f = ($("#lib-filter").value || "").toLowerCase();
    const show = (t) => !f || t.toLowerCase().includes(f);
    const head = (key, label) => `<li><button class="side-head" data-head="${key}">${esc(label)}<span class="tog">${S.closedHeads[key] ? "Show" : "Hide"}</span></button></li>`;
    const node = (key, label, ic, extra = "", sel = false) => `<li><button class="node ${sel ? "sel" : ""}" data-hnode="${esc(key)}">${icon(ic)}<span class="name">${esc(label)}</span>${extra}</button></li>`;
    const count = (n) => `<span class="count">${n}</span>`;
    let h = head("h-home", (H.st && H.st.home && H.st.home.name) || "Home");
    if (!S.closedHeads["h-home"]) {
      h += node("room:all", "All Devices", "grid", count(devs().length), H.tab === "devices" && H.room === "all");
      const rooms = (H.st && H.st.rooms) || [];
      for (const r of rooms) {
        const n = devs().filter((d) => d.room === r).length;
        if (show(r)) h += node("room:" + r, r, "room", n ? count(n) : "", H.tab === "devices" && H.room === r);
      }
      const unassigned = devs().filter((d) => !d.room).length;
      if (unassigned) h += node("room:", "No Room", "room", count(unassigned), H.tab === "devices" && H.room === "");
    }
    h += head("h-energy", "Energy");
    if (!S.closedHeads["h-energy"]) {
      if (!member()) h += node("energy:all", "Whole Home", "bolt", "", H.tab === "energy" && H.energyDev === "all");
      for (const d of devs().filter((x) => has(x, "power_meter"))) if (show(d.name)) h += node("energy:" + d.id, d.name, "bolt", "", H.tab === "energy" && H.energyDev === d.id);
    }
    if (!member()) h += head("h-hubs", "Hubs");
    if (!member() && !S.closedHeads["h-hubs"]) {
      const hubs = (H.hubs && H.hubs.hubs) || [{ id: "local", name: "This PC", active: true, online: true, local: true }];
      for (const x of hubs) {
        const st = x.active ? (x.online ? "on" : "down") : x.online ? "booting" : "";
        h += node("hub:" + x.id, x.name, x.local ? "home" : "hub", `<span class="state-dot ${st}" title="${x.active ? "controls the home" : x.online ? "standby" : "offline"}"></span>`, H.tab === "hubs");
      }
      if (S.profile === "pc") h += node("hub:add", "Add Raspberry Pi…", "plus");
    }
    $("#tree").innerHTML = h;
  }

  $("#tree").addEventListener("click", (ev) => {
    const n = ev.target.closest("[data-hnode]");
    if (!n) return;
    const k = n.dataset.hnode;
    if (k.startsWith("room:")) { H.room = k.slice(5) || ""; if (k === "room:all") H.room = "all"; select("devices"); }
    else if (k.startsWith("energy:")) { H.energyDev = k.slice(7); select("energy"); }
    else if (k === "hub:add") { select("hubs"); setTimeout(() => { const el = $("#pi-host"); if (el) { el.scrollIntoView({ block: "center" }); el.focus(); } }, 50); }
    else if (k.startsWith("hub:")) select("hubs");
  });

  function tabs() {
    if (!tabList().some(([id]) => id === H.tab)) H.tab = "devices";
    $("#tabs").innerHTML = tabList().map(([id, label, ic]) => `<button class="tab" role="tab" aria-selected="${H.tab === id}" data-act="h:tab:${id}">${icon(ic)}<span class="tl-txt">${label}</span></button>`).join("");
    const t = { devices: H.room === "all" ? "All Devices" : H.room || "No Room", energy: "Energy", rules: "Automations", people: "People", hubs: "Hubs" }[H.tab];
    $("#wtitle").textContent = `${(H.st && H.st.home && H.st.home.name) || "Home"} — ${t}`;
  }

  function select(tab) {
    if (tab === "people" && window.People && H.tab !== "people") return People.gate(() => { H.tab = "people"; show(); });
    H.tab = tab;
    show();
    if (tab === "energy") loadEnergy();
    if (tab === "hubs") loadHubs();
  }

  function show() { tree(); tabs(); page(); toolbar(); }

  function page() {
    $$(".page").forEach((p) => (p.hidden = p.id !== "page-h-" + H.tab));
    ({ devices: renderDevices, energy: renderEnergy, rules: renderRules, hubs: renderHubs,
       people: () => window.People && People.render($("#page-h-people")) })[H.tab]();
  }

  // ---------------- actions ----------------
  // toolbar and menu actions ("h:…"); `act` stays the app's error-reporting wrapper
  function onAction(name) {
    if (name.startsWith("tab:")) return select(name.slice(4));
    if (name.startsWith("vendor:")) return vendorSheet(name.slice(7));
    if (name === "vendors") return vendorChooser();
    switch (name) {
      case "add": return addDeviceSheet();
      case "scan": return scanSheet();
      case "rule": return ruleSheet();
      case "settings": return member() ? window.Member && Member.settings() : homeSettingsSheet();
      case "logs": return window.Member && Member.capture();
      case "open-log": return window.Member && Member.openLog();
    }
  }

  async function command(id, capability, action, params, viaHub) {
    const restore = () => { const d = dev(id); if (d) { updateTile(d); if (H.sheetDev === id) updateDeviceSheet(); } };
    try {
      const r = await hapi("/command", { device_id: id, capability, action, params, ...(viaHub ? { via: "hub" } : {}) });
      if (r && r.away) { restore(); return awaySheet(id, capability, action, params, r); }
      if (r && r.pending) { restore(); setStatus(member() ? "Waiting for the owner to allow it…" : "Waiting for approval…"); return; }
      if (r && r.route === "direct") {
        const d = dev(id);
        if (d && r.state) { for (const [k, v] of Object.entries(r.state)) d.state[k] = Object.assign(d.state[k] || {}, v); updateTile(d); if (H.sheetDev === id) updateDeviceSheet(); }
        setStatus("Done directly on the device's Wi-Fi");
      }
    } catch (e) { restore(); showMessage("The device did not take the command.", e.message); }
  }

  // ---------------- devices ----------------
  function offlineBanner() {
    if (!H.offline) return "";
    const ah = activeHub();
    const remote = ah && !ah.local;
    if (member()) // a family member's phone only waits for the home's hub
      return `<div class="notice h-offline">${icon("alert", "status-ic s-failed")}<div><b>The home's hub is not answering.</b><br>${esc(cap(H.offline))}
        <br><span class="muted">The devices come back here when the hub answers again.</span></div></div>`;
    return `<div class="notice h-offline">${icon("alert", "status-ic s-failed")}<div><b>${esc(remote ? ah.name : "The hub")} is not answering.</b><br>${esc(cap(H.offline))}
      ${remote ? `<br><span class="muted">This PC keeps a copy of the home, so it can control the devices until the Pi is back.</span>` : ""}</div>
      ${remote ? `<button class="btn" id="use-local">Use This PC Until It's Back</button>` : ""}</div>`;
  }

  function renderDevices() {
    const el = $("#page-h-devices");
    if (!H.st) { el.innerHTML = offlineBanner() || `<p class="muted">Connecting to the hub…</p>`; bindOffline(el); return; }
    const all = devs();
    const list = H.room === "all" ? all : all.filter((d) => (d.room || "") === H.room);
    const on = all.filter(isOn).length;
    const now = all.reduce((s, d) => s + (watts(d) || 0), 0);
    const alerts = (H.st.alerts || []).slice(0, 4);
    let h = offlineBanner();
    h += `<div class="h-head">${mavIcon("home", 64)}<div><h1>${esc(H.room === "all" ? H.st.home.name || "Home" : H.room || "No Room")}</h1>
      <p>${plural(list.length, "device")}${H.room === "all" ? ` · ${on} on` : ""}${now ? ` · ${fmtW(now)} now` : ""} · hub: ${esc(hubName())}</p></div></div>`;
    if (alerts.length) {
      h += `<div class="h-alerts">${alerts.map((a) => `<div class="h-alert ${esc(a.severity)}">${icon(a.severity === "info" ? "check" : "alert", "status-ic")}<div><b>${esc(a.title)}</b><span>${esc(a.detail)}</span></div></div>`).join("")}
        <button class="btn" id="dismiss-alerts">Dismiss</button></div>`;
    }
    if (!all.length) {
      h += member() ? `<div class="h-empty">${mavIcon("outlet", 72)}<div><b>Nothing shared with you yet</b>
        <p>The home's owner chooses which devices you can use. They appear here as soon as they are shared with you.</p></div></div>`
        : `<div class="h-empty">${mavIcon("outlet", 72)}<div><b>No devices yet</b>
        <p>Add a Tuya device with its local key, bring in every device from your app account, or scan your Wi-Fi to find them.</p>
        <div class="h-empty-btns"><button class="btn primary" data-act="h:add">Add Device…</button><button class="btn" data-act="h:scan">Scan the Network…</button><button class="btn" data-act="h:vendors">Import from an App Account…</button></div></div></div>`;
    } else if (!list.length) {
      h += `<p class="muted">No devices in this room yet.</p>`;
    } else {
      const rooms = H.room === "all" ? [...new Set(list.map((d) => d.room || ""))] : [H.room];
      for (const r of rooms) {
        if (H.room === "all") h += `<div class="group-title">${esc(r || "No Room")}</div>`;
        h += `<div class="tiles">${list.filter((d) => (d.room || "") === r).map(tileHTML).join("")}</div>`;
      }
    }
    el.innerHTML = h;
    bindOffline(el);
    const dm = $("#dismiss-alerts", el); if (dm) dm.onclick = () => act(() => hapi("/alerts/dismiss", {}));
    bindTiles(el);
  }

  function bindOffline(el) {
    const b = $("#use-local", el);
    if (b) b.onclick = () => act(async () => { await dapi("/hubs/activate", { id: "local" }); await loadHubs(); reconnectAfterSwitch(); });
  }


  function statusLine(d) {
    if (d.meta && d.meta.error) return `<span class="${/^looking for it/i.test(d.meta.error) ? "muted" : "t-err"}">${esc(cap(d.meta.error))}</span>`;
    if (!d.online) return "Connecting…";
    const parts = [];
    if (has(d, "switch")) parts.push(isOn(d) ? "On" : "Off");
    if (has(d, "brightness") && isOn(d) && val(d, "brightness", "level") !== undefined) parts.push(`${Math.round(val(d, "brightness", "level"))}%`);
    if (has(d, "volume") && isOn(d) && val(d, "volume", "level") !== undefined) parts.push(val(d, "volume", "muted") ? "muted" : `volume ${Math.round(val(d, "volume", "level"))}`);
    if (d.kind === "speaker" && isOn(d) && val(d, "light_effect", "effect")) parts.push(`${val(d, "light_effect", "effect")} lights`);
    const cd = val(d, "countdown", "seconds");
    if (cd > 0) parts.push(`timer ${fmtDur(cd)}`);
    return esc(parts.join(" · "));
  }
  const fmtDur = (s) => s >= 3600 ? `${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min` : s >= 60 ? `${Math.round(s / 60)} min` : `${Math.round(s)} s`;

  function kindIcon(d, size) {
    const pair = KIND_ICON[d.kind];
    return mavIcon(pair ? pair[isOn(d) ? 1 : 0] : "device", size);
  }

  function tileHTML(d) {
    const w = watts(d);
    const route = d.meta && d.meta.route ? d.meta.route : "";
    const sw = has(d, "switch") ? `<button class="tm-switch ${isOn(d) ? "on" : ""}" data-toggle="${esc(d.id)}" role="switch" aria-checked="${isOn(d)}" aria-label="${esc(d.name)} power" ${d.online || d.kind === "speaker" ? "" : "disabled"}><span class="tm-off">OFF</span><span class="tm-on">ON</span><span class="tm-knob"></span></button>` : "";
    return `<div class="tile ${isOn(d) ? "on" : ""} ${d.online ? "" : "offline"}" data-dev="${esc(d.id)}" tabindex="0" role="button" aria-label="${esc(d.name)} details">
      <div class="t-top">${kindIcon(d, 46)}${sw}</div>
      <div class="t-name">${esc(d.name)}</div>
      <div class="t-sub" data-f="status">${statusLine(d)}</div>
      <div class="t-foot"><span class="t-watts" data-f="watts">${has(d, "power_meter") ? esc(fmtW(w || 0)) : ""}</span>
        <span class="chips">${d.demo ? '<span class="chip demo" title="Simulated device">Demo</span>' : ""}${route ? `<span class="chip" title="${esc(wifiOf(d) ? "Seen on the Wi-Fi " + wifiOf(d) : "How the hub reaches it")}">${esc(route === "host" ? "via " + hostName(d.meta.host) : route === "local" && wifiOf(d) ? wifiOf(d) : { local: "home Wi-Fi", ble: "Bluetooth", cloud: "cloud" }[route] || route)}</span>` : ""}</span></div></div>`;
  }

  function updateTile(d) {
    const t = $(`.tile[data-dev="${CSS.escape(d.id)}"]`);
    if (!t) return renderDevices();
    const tmp = document.createElement("div");
    tmp.innerHTML = tileHTML(d);
    t.replaceWith(tmp.firstElementChild);
    bindTiles($("#page-h-devices"));
    // header totals
    const head = $(".h-head p", $("#page-h-devices"));
    if (head) {
      const all = devs(); const list = H.room === "all" ? all : all.filter((x) => (x.room || "") === H.room);
      const now = all.reduce((s, x) => s + (watts(x) || 0), 0);
      head.textContent = `${plural(list.length, "device")}${H.room === "all" ? ` · ${all.filter(isOn).length} on` : ""}${now ? ` · ${fmtW(now)} now` : ""} · hub: ${hubName()}`;
    }
  }

  function bindTiles(el) {
    $$("[data-toggle]", el).forEach((b) => (b.onclick = (ev) => {
      ev.stopPropagation();
      const d = dev(b.dataset.toggle);
      b.classList.toggle("on"); // instant feedback; the device's answer re-renders it
      command(d.id, "switch", "set", { on: !isOn(d) });
    }));
    $$(".tile[data-dev]", el).forEach((t) => {
      t.onclick = () => deviceSheet(t.dataset.dev);
      t.onkeydown = (ev) => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); deviceSheet(t.dataset.dev); } };
    });
  }

  const lightMode = (d) => ({ white: "white light", colour: "colour", scene: "scene", music: "music" }[val(d, "brightness", "mode")] || "");

  // ---------------- device sheet ----------------
  // the Wi-Fi a device was last seen on (by the hub or a phone)
  const netName = (n) => n.ssid || (n.subnet ? `network ${n.subnet}` : "");
  const wifiOf = (d) => { const n = (d.networks || [])[0]; return n ? netName(n) : ""; };
  function netLine(d) {
    const ns = (d.networks || []).filter(netName);
    if (!ns.length) return "";
    const by = (n) => n.by === "hub" ? hubName() : hostName(n.by);
    return `<br>Seen on Wi-Fi: ${ns.slice(0, 3).map((n) => `<b>${esc(netName(n))}</b> <span class="small">(${esc(ago(n.at))}, by ${esc(by(n))})</span>`).join(", ")}`;
  }
  const ago = (t) => { const m = Math.round((Date.now() / 1000 - t) / 60); return m < 1 ? "just now" : m < 60 ? `${m} min ago` : m < 1440 ? `${Math.round(m / 60)} h ago` : `${Math.round(m / 1440)} d ago`; };

  // The device isn't on this phone's Wi-Fi (or didn't answer on it): say so
  // at once and ask before sending the order through the hub.
  function awaySheet(id, capability, action, params, r) {
    const d = dev(id) || { name: r.device_name };
    // one phrase per text node, so the Spanish translator finds each
    const when = r.seen_at ? ` <span class="muted">${esc(ago(r.seen_at))}</span>` : "";
    const seen = r.seen_on ? `<span>It was last seen on the Wi-Fi</span> <b>${esc(r.seen_on)}</b>${when}.` : "";
    const where = r.reason === "no_answer"
      ? `<span>It didn't answer on</span> <b>${esc(r.here)}</b>. ${r.seen_on && r.seen_on !== r.here ? seen : ""}`
      : `${seen || `<span>It isn't on the network this phone is on.</span>`} <span>This phone is on</span> <b>${esc(r.here)}</b>.`;
    const how = { allow: ["The hub (or a family phone near it) can pass your order on.", "Send Through the Hub"],
      ask: ["The owner allows each order passed on for you: they get a request.", "Ask the Owner"],
      deny: ["The owner lets you use it only on its own Wi-Fi.", ""] }[r.relay || "allow"];
    localDialog(sheet("phone", `${d.name} isn't on this Wi-Fi`, `<p>${where}</p><p>${esc(how[0])}</p>`,
      `${how[1] ? `<button class="btn" id="aw-no">Cancel</button><button class="btn primary" id="aw-go">${esc(how[1])}</button>` : `<button class="btn primary" id="aw-no">OK</button>`}`, "hform"),
      (dl, close) => {
        $("#aw-no", dl).onclick = close;
        const go = $("#aw-go", dl);
        if (go) go.onclick = () => { close(); command(id, capability, action, params, true); };
      });
  }

  function deviceSheet(id) {
    const d = dev(id);
    if (!d) return;
    if (!pluginsCache && (has(d, "light_effect") || has(d, "sound_effect"))) return plugins().then(() => deviceSheet(id), () => { pluginsCache = []; deviceSheet(id); });
    H.sheetDev = id;
    const rooms = H.st.rooms || [];
    const ctrl = [];
    if (has(d, "switch")) ctrl.push(`<div class="ds-row"><span>Power</span><button class="tm-switch ${isOn(d) ? "on" : ""}" id="ds-switch" role="switch" aria-checked="${isOn(d)}" aria-label="Power"><span class="tm-off">OFF</span><span class="tm-on">ON</span><span class="tm-knob"></span></button></div>`);
    if (has(d, "brightness")) ctrl.push(`<label class="ds-row"><span>Brightness</span><input type="range" min="1" max="100" id="ds-bright" value="${Math.round(val(d, "brightness", "level") || 50)}"><b data-f="bright">${Math.round(val(d, "brightness", "level") || 0)}%</b></label>`);
    if (has(d, "color_temp")) ctrl.push(`<label class="ds-row"><span>White</span><input type="range" min="2700" max="6500" step="100" id="ds-ct" class="ct" value="${Math.round(val(d, "color_temp", "kelvin") || 4000)}"><b data-f="ct">${Math.round(val(d, "color_temp", "kelvin") || 0)} K</b></label>`);
    if (has(d, "color")) ctrl.push(`<div class="ds-row"><span>Colour</span><div class="swatches">${[0, 30, 55, 120, 190, 230, 280, 320].map((hue) => `<button class="sw" data-h="${hue}" style="background:hsl(${hue} 90% 55%)" aria-label="Hue ${hue}"></button>`).join("")}</div></div>
      <label class="ds-row"><span></span><input type="range" min="0" max="359" id="ds-hue" class="hue" value="${Math.round(val(d, "color", "h") || 0)}"></label>`);
    if (d.kind === "speaker") ctrl.push(speakerRows(d));
    if (has(d, "light_effect") && d.kind !== "speaker") {
      const p = (pluginsCache || []).find((x) => x.id === d.plugin);
      const spec = p && (p.capabilities || []).find((c) => c.type === "light_effect");
      const fx = (spec && spec.effects) || [];
      const cur = val(d, "brightness", "mode") === "scene" ? val(d, "light_effect", "effect") : "";
      if (fx.length) ctrl.push(`<div class="ds-row"><span>Scene</span><select class="input" id="ds-fx"><option value="">None</option>${fx.map((f) => `<option ${f === cur ? "selected" : ""}>${esc(f)}</option>`).join("")}${cur === "custom" ? `<option selected value="custom">Custom (set in the app)</option>` : ""}</select><b class="muted" data-f="mode">${lightMode(d)}</b></div>`);
    }
    if (has(d, "child_lock")) ctrl.push(`<div class="ds-row"><span>Child lock</span><button class="tm-switch ${val(d, "child_lock", "on") ? "on" : ""}" id="ds-lock" role="switch" aria-checked="${!!val(d, "child_lock", "on")}" aria-label="Child lock"><span class="tm-off">OFF</span><span class="tm-on">ON</span><span class="tm-knob"></span></button><b class="muted">the device's own button does nothing</b></div>`);
    if (has(d, "power_on_state")) ctrl.push(`<div class="ds-row"><span>After a power cut</span><select class="input" id="ds-pon">${[["off", "Stay off"], ["on", "Turn on"], ["last", "As it was"]].map(([k, l]) => `<option value="${k}" ${val(d, "power_on_state", "state") === k ? "selected" : ""}>${l}</option>`).join("")}</select><b></b></div>`);
    if (has(d, "indicator")) ctrl.push(`<div class="ds-row"><span>Status light</span><select class="input" id="ds-ind">${[["relay", "Shows on/off"], ["position", "Night light"], ["off", "Off"]].map(([k, l]) => `<option value="${k}" ${val(d, "indicator", "mode") === k ? "selected" : ""}>${l}</option>`).join("")}</select><b></b></div>`);
    if (has(d, "countdown")) ctrl.push(`<div class="ds-row"><span>Timer</span><select class="input" id="ds-cd">${[[0, "Off"], [300, "5 min"], [900, "15 min"], [1800, "30 min"], [3600, "1 hour"], [7200, "2 hours"]].map(([s, l]) => `<option value="${s}">${l}</option>`).join("")}</select><b data-f="cd">${val(d, "countdown", "seconds") > 0 ? "turns " + (isOn(d) ? "off" : "on") + " in " + fmtDur(val(d, "countdown", "seconds")) : ""}</b></div>`);
    const meter = has(d, "power_meter") ? `<div class="ds-meter"><div><span>Power</span><b data-f="w">${fmtW(watts(d) || 0)}</b></div><div><span>Voltage</span><b data-f="v">${val(d, "power_meter", "volts") ? val(d, "power_meter", "volts").toFixed(1) + " V" : "—"}</b></div><div><span>Current</span><b data-f="a">${val(d, "power_meter", "amps") !== undefined ? val(d, "power_meter", "amps").toFixed(3) + " A" : "—"}</b></div></div>
      <div class="ds-chart" id="ds-chart"><span class="muted">Loading the last 24 hours…</span></div>` : "";
    const body = `<div class="ds">${meter}${ctrl.join("")}
      ${member() ? "" : `<div class="group-title">Device</div>
      <div class="form-grid">
        <label class="field"><span>Name</span><input class="input" id="ds-name" value="${esc(d.name)}"></label>
        <label class="field"><span>Room</span><select class="input" id="ds-room"><option value="">No room</option>${rooms.map((r) => `<option ${r === d.room ? "selected" : ""}>${esc(r)}</option>`).join("")}</select></label>
        ${(H.nearby || []).length || (d.meta && d.meta.host) ? `<label class="field wide"><span>Reached by</span><select class="input" id="ds-host"><option value="">${esc(hubName())} (the hub)</option>${hostOptions(d.meta && d.meta.host)}${d.meta && d.meta.host && !(H.nearby || []).some((n) => n.host === d.meta.host) ? `<option value="${esc(d.meta.host)}" selected>${esc(hostName(d.meta.host))}</option>` : ""}</select></label>` : ""}
      </div>`}
      <p class="muted ds-info">${esc(pluginName(d.plugin))}${d.meta && d.meta.route ? ` · ${d.meta.route === "host" ? `reached by ${esc(hostName(d.meta.host))}` : `reached over ${esc({ local: "your home Wi-Fi", ble: "Bluetooth", cloud: "the vendor cloud" }[d.meta.route] || d.meta.route)}`}` : ""}${d.demo ? " · simulated" : ""}${netLine(d)}<br><span data-f="err" class="${d.meta && /^looking for it/i.test(d.meta.error || "") ? "muted" : "t-err"}">${d.meta && d.meta.error ? esc(cap(d.meta.error)) : ""}</span></p></div>`;
    localDialog(hsheet(KIND_ICON[d.kind] ? KIND_ICON[d.kind][isOn(d) ? 1 : 0] : "device", d.name, body, `${member() ? "" : `<button class="btn danger left" id="ds-remove">Remove…</button>`}<button class="btn" id="ds-close">Done</button>`, true),
      (dl, close) => {
        const done = () => { H.sheetDev = null; close(); };
        $("#ds-close", dl).onclick = async () => {
          if (!$("#ds-name", dl)) return done();
          const name = $("#ds-name", dl).value.trim(); const room = $("#ds-room", dl).value;
          if (name && (name !== d.name || room !== (d.room || ""))) await act(() => hapi("/devices/" + encodeURIComponent(id), { name, room }, "PATCH"), "The device could not be renamed.");
          const hs = $("#ds-host", dl);
          if (hs && hs.value !== ((d.meta && d.meta.host) || "")) await act(() => hapi("/devices/" + encodeURIComponent(id), { host: hs.value }, "PATCH"), "Couldn't change who reaches the device.");
          done();
        };
        if ($("#ds-remove", dl)) $("#ds-remove", dl).onclick = () => {
          if (!confirmInline($("#ds-remove", dl), "Remove for Good")) return;
          act(async () => { await hapi("/devices/" + encodeURIComponent(id), undefined, "DELETE"); done(); }, "The device could not be removed.");
        };
        const sw = $("#ds-switch", dl); if (sw) sw.onclick = () => { sw.classList.toggle("on"); command(id, "switch", "set", { on: !isOn(dev(id)) }); };
        const br = $("#ds-bright", dl); if (br) br.onchange = () => command(id, "brightness", "set", { level: +br.value });
        const ct = $("#ds-ct", dl); if (ct) ct.onchange = () => command(id, "color_temp", "set", { kelvin: +ct.value });
        const hue = $("#ds-hue", dl); if (hue) hue.onchange = () => command(id, "color", "set", { h: +hue.value, s: 100, v: Math.max(20, val(dev(id), "brightness", "level") || 100) });
        $$(".sw", dl).forEach((b) => (b.onclick = () => { if (hue) hue.value = b.dataset.h; command(id, "color", "set", { h: +b.dataset.h, s: 100, v: 100 }); }));
        const fx = $("#ds-fx", dl); if (fx) fx.onchange = () => {
          if (fx.value && fx.value !== "custom") command(id, "light_effect", "set", { effect: fx.value });
          else if (!fx.value) command(id, "color_temp", "set", { kelvin: val(dev(id), "color_temp", "kelvin") || 4000 });
        };
        const cd = $("#ds-cd", dl); if (cd) cd.onchange = () => command(id, "countdown", "set", { seconds: +cd.value });
        if (d.kind === "speaker") bindSpeaker(dl, id);
        const lk = $("#ds-lock", dl); if (lk) lk.onclick = () => { lk.classList.toggle("on"); command(id, "child_lock", "set", { on: !val(dev(id), "child_lock", "on") }); };
        const pon = $("#ds-pon", dl); if (pon) pon.onchange = () => command(id, "power_on_state", "set", { state: pon.value });
        const ind = $("#ds-ind", dl); if (ind) ind.onchange = () => command(id, "indicator", "set", { mode: ind.value });
        if (has(d, "power_meter")) hapi(`/energy/${encodeURIComponent(id)}?range=24h&buckets=96`).then((e) => {
          const c = $("#ds-chart", dl); if (c) { c.innerHTML = (e.points.length > 1 ? chartSVG(e.points, e.from, e.to, 520, 120, false) : `<p class="muted">The chart fills in as the hub records a reading every minute.</p>`) + `<div class="ds-sum">${e.kwh.toFixed(3)} kWh in 24 h · ${money(e.cost, e.currency)} · peak ${fmtW(e.peak_w)}</div>`; bindChart(c, e.points); }
        }).catch(() => { const c = $("#ds-chart", dl); if (c) c.innerHTML = ""; });
      });
  }

  function updateDeviceSheet() {
    const d = dev(H.sheetDev); const dl = $("#dialog");
    if (!d || !dl) return;
    const set = (f, t) => { const x = $(`[data-f="${f}"]`, dl); if (x) x.textContent = t; };
    const sw = $("#ds-switch", dl); if (sw) { sw.classList.toggle("on", isOn(d)); sw.setAttribute("aria-checked", isOn(d)); }
    set("w", fmtW(watts(d) || 0));
    if (val(d, "power_meter", "volts")) set("v", val(d, "power_meter", "volts").toFixed(1) + " V");
    if (val(d, "power_meter", "amps") !== undefined) set("a", val(d, "power_meter", "amps").toFixed(3) + " A");
    if (val(d, "brightness", "level") !== undefined) set("bright", Math.round(val(d, "brightness", "level")) + "%");
    if (val(d, "color_temp", "kelvin") !== undefined) set("ct", Math.round(val(d, "color_temp", "kelvin")) + " K");
    const lk = $("#ds-lock", dl); if (lk) lk.classList.toggle("on", !!val(d, "child_lock", "on"));
    if (d.kind === "speaker") updateSpeaker(dl, d);
    const pon = $("#ds-pon", dl); if (pon && document.activeElement !== pon && val(d, "power_on_state", "state")) pon.value = val(d, "power_on_state", "state");
    const ind = $("#ds-ind", dl); if (ind && document.activeElement !== ind && val(d, "indicator", "mode")) ind.value = val(d, "indicator", "mode");
    set("mode", lightMode(d));
    const fx = $("#ds-fx", dl);
    if (fx && document.activeElement !== fx) fx.value = val(d, "brightness", "mode") === "scene" && [...fx.options].some((o) => o.value === val(d, "light_effect", "effect")) ? val(d, "light_effect", "effect") : "";
    const cd = val(d, "countdown", "seconds");
    set("cd", cd > 0 ? `turns ${isOn(d) ? "off" : "on"} in ${fmtDur(cd)}` : "");
    set("err", d.meta && d.meta.error ? cap(d.meta.error) : "");
  }

  // ---------------- phones that reach devices for the hub ----------------
  // A family member's phone (or yours) near a device reaches it for the hub:
  // it reports what it sees (Wi-Fi and Bluetooth) and carries out orders.
  async function loadNearby() {
    if (member()) return (H.nearby = []);
    try { H.nearby = await hapi("/nearby"); } catch { H.nearby = H.nearby || []; }
    return H.nearby;
  }
  function hostName(id) {
    const n = (H.nearby || []).find((x) => x.host === id);
    if (!n) return "a family phone";
    return n.person ? `${n.person}'s phone` : n.name || "a family phone";
  }
  const hostOptions = (sel) => (H.nearby || []).map((n) => `<option value="${esc(n.host)}" ${sel === n.host ? "selected" : ""}>${esc(hostName(n.host))}</option>`).join("");

  // ---------------- speakers (Samsung Sound Tower) ----------------
  const MEDIA_IC = {
    prev: `<svg viewBox="0 0 20 12" width="22" height="13" aria-hidden="true"><path d="M2 1v10M10 1 3 6l7 5zM18 1l-7 5 7 5z" fill="currentColor" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"/></svg>`,
    play: `<svg viewBox="0 0 20 12" width="22" height="13" aria-hidden="true"><path d="M3 1l7 5-7 5z" fill="currentColor"/><path d="M13 1.5v9M17 1.5v9" stroke="currentColor" stroke-width="2.2"/></svg>`,
    next: `<svg viewBox="0 0 20 12" width="22" height="13" aria-hidden="true"><path d="M18 1v10M10 1l7 5-7 5zM2 1l7 5-7 5z" fill="currentColor" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round"/></svg>`,
  };
  const specOf = (d, cap) => { const p = (pluginsCache || []).find((x) => x.id === d.plugin); return p && (p.capabilities || []).find((c) => c.type === cap); };
  function speakerRows(d) {
    const vmax = Math.round(val(d, "volume", "max") || 50), vol = Math.round(val(d, "volume", "level") || 0);
    const lights = (specOf(d, "light_effect") || {}).effects || [];
    const fx = (specOf(d, "sound_effect") || {}).effects || [];
    const sw = (idName, on, label) => `<button class="tm-switch ${on ? "on" : ""}" id="${idName}" role="switch" aria-checked="${!!on}" aria-label="${label}"><span class="tm-off">OFF</span><span class="tm-on">ON</span><span class="tm-knob"></span></button>`;
    return `${has(d, "media") ? `<div class="ds-row"><span>Music</span><div class="media-btns">
        <button class="btn" data-key="previous" aria-label="Previous">${MEDIA_IC.prev}</button>
        <button class="btn" data-key="play_pause" aria-label="Play or pause">${MEDIA_IC.play}</button>
        <button class="btn" data-key="next" aria-label="Next">${MEDIA_IC.next}</button></div></div>` : ""}
      ${has(d, "volume") ? `<label class="ds-row"><span>Volume</span><input type="range" min="0" max="${vmax}" id="ds-vol" value="${vol}"><b data-f="vol">${vol}</b></label>
        <div class="ds-row"><span>Mute</span>${sw("ds-mute", val(d, "volume", "muted"), "Mute")}</div>` : ""}
      ${has(d, "equalizer") ? `<div class="ds-row"><span>Bass boost</span>${sw("ds-bass", val(d, "equalizer", "bass"), "Bass boost")}</div>` : ""}
      ${lights.length ? `<div class="ds-row"><span>Lights</span><select class="input" id="ds-lights">${lights.map((l) => `<option ${l === val(d, "light_effect", "effect") ? "selected" : ""}>${esc(l)}</option>`).join("")}<option value="Colour" ${val(d, "light_effect", "effect") === "Colour" ? "selected" : ""}>One colour</option></select><b></b></div>` : ""}
      ${fx.length ? `<div class="ds-row"><span>DJ effect</span><select class="input" id="ds-dj"><option value="Off">Off</option>${fx.map((f) => `<option ${f === val(d, "sound_effect", "effect") ? "selected" : ""}>${esc(f)}</option>`).join("")}</select><b></b></div>` : ""}
      <p class="muted small">KorIoT can switch the speaker off; it turns on with its own button or with the TV, and KorIoT connects as soon as it's on.</p>`;
  }
  function bindSpeaker(dl, id) {
    $$("[data-key]", dl).forEach((b) => (b.onclick = () => command(id, "media", "send", { key: b.dataset.key })));
    const vol = $("#ds-vol", dl); if (vol) { vol.oninput = () => { const b = $('[data-f="vol"]', dl); if (b) b.textContent = vol.value; }; vol.onchange = () => command(id, "volume", "set", { level: +vol.value }); }
    const mute = $("#ds-mute", dl); if (mute) mute.onclick = () => { mute.classList.toggle("on"); command(id, "volume", "mute", { muted: !val(dev(id), "volume", "muted") }); };
    const bass = $("#ds-bass", dl); if (bass) bass.onclick = () => { bass.classList.toggle("on"); command(id, "equalizer", "set_bass", { bass: !val(dev(id), "equalizer", "bass") }); };
    const li = $("#ds-lights", dl); if (li) li.onchange = () => command(id, "light_effect", "set", { effect: li.value });
    const dj = $("#ds-dj", dl); if (dj) dj.onchange = () => command(id, "sound_effect", "set", { effect: dj.value });
  }
  function updateSpeaker(dl, d) {
    const vol = $("#ds-vol", dl), v = val(d, "volume", "level");
    if (vol && document.activeElement !== vol && v !== undefined) { vol.value = Math.round(v); const b = $('[data-f="vol"]', dl); if (b) b.textContent = Math.round(v); }
    const mute = $("#ds-mute", dl); if (mute) mute.classList.toggle("on", !!val(d, "volume", "muted"));
    const bass = $("#ds-bass", dl); if (bass) bass.classList.toggle("on", !!val(d, "equalizer", "bass"));
    const li = $("#ds-lights", dl), e = val(d, "light_effect", "effect");
    if (li && document.activeElement !== li && e && [...li.options].some((o) => o.value === e)) li.value = e;
  }

  function confirmInline(btn, label) {
    if (btn.dataset.armed) return true;
    btn.dataset.armed = "1"; btn.textContent = label; btn.classList.add("armed");
    setTimeout(() => { if (btn.isConnected) { delete btn.dataset.armed; btn.textContent = "Remove…"; btn.classList.remove("armed"); } }, 4000);
    return false;
  }

  let pluginsCache = null;
  async function plugins() { if (!pluginsCache) pluginsCache = await hapi("/plugins"); return pluginsCache; }
  const pluginName = (id) => { const p = (pluginsCache || []).find((x) => x.id === id); return p ? p.name : id; };

  // ---------------- add device / scan ----------------
  async function addDeviceSheet(prefill = {}) {
    let ps;
    try { ps = await plugins(); } catch (e) { return showMessage("The hub did not answer.", e.message); }
    await loadNearby();
    const rooms = (H.st && H.st.rooms) || [];
    const real = ps.filter((p) => p.driver !== "sim");
    const brands = (p) => p.driver === "sim" || !(p.vendors || []).length ? "" : ` — ${p.vendors.join(", ")}`;
    const opt = (p) => `<option value="${esc(p.id)}" ${prefill.plugin === p.id ? "selected" : ""}>${esc(p.name + brands(p))}</option>`;
    const body = `<p>Wi-Fi devices need their address and local key; Bluetooth devices are chosen from the ones this phone or PC is paired with.</p><div id="ad-bt-found"></div>
      <div class="form-grid">
        <label class="field"><span>Name</span><input class="input" id="ad-name" value="${esc(prefill.name || "")}" placeholder="Living room lamp"></label>
        <label class="field"><span>Room</span><select class="input" id="ad-room"><option value="">No room</option>${rooms.map((r) => `<option>${esc(r)}</option>`).join("")}<option value="__new">New room…</option></select></label>
        <label class="field wide"><span>Type</span><select class="input" id="ad-plugin">${real.map(opt).join("")}</select></label>
        ${(H.nearby || []).length ? `<label class="field wide"><span>Reached by</span><select class="input" id="ad-host"><option value="">${esc(hubName())} (the hub)</option>${hostOptions(prefill.host)}</select></label>` : ""}
      </div>
      <div class="form-grid" id="ad-conn"></div>
      <p class="muted" id="ad-help"></p>`;
    localDialog(hsheet("device", "Add a Device", body, `<button class="btn" id="ad-cancel">Cancel</button><button class="btn primary" id="ad-ok">Add</button>`),
      (dl, close) => {
        const conn = () => {
          const p = ps.find((x) => x.id === $("#ad-plugin", dl).value) || {};
          if (p.driver === "sim") {
            $("#ad-conn", dl).innerHTML = p.kind === "outlet" ? `<label class="field"><span>Simulated load (W)</span><input class="input" id="ad-load" type="number" min="1" max="3500" value="60"></label>` : "";
            $("#ad-help", dl).textContent = "Simulated devices are marked Demo.";
          } else if (p.driver === "tuya-local") {
            $("#ad-conn", dl).innerHTML = `<label class="field"><span>IP address</span><input class="input" id="ad-ip" value="${esc(prefill.ip || "")}" placeholder="192.168.1.50"></label>
              <label class="field"><span>Protocol</span><select class="input" id="ad-ver">${["3.3", "3.4", "3.5"].map((v) => `<option ${v === (prefill.version || "3.3") ? "selected" : ""}>${v}</option>`).join("")}</select></label>
              <label class="field wide"><span>Device ID</span><input class="input" id="ad-rid" value="${esc(prefill.id || "")}" placeholder="bf1234567890abcdef" spellcheck="false"></label>
              <label class="field wide"><span>Local key (16 characters)</span><input class="input" id="ad-key" type="password" autocomplete="off" spellcheck="false" placeholder="from the vendor app's device list"></label>`;
            $("#ad-help", dl).textContent = "Scan the Network finds the IP, ID and protocol. The local key comes from the vendor's cloud: Accounts (VTA+, OZOM) brings in every device with its key. It stays on the hub.";
          } else if ((p.routes || {}).ble || p.driver === "samsung-spp") {
            const host = $("#ad-host", dl) ? $("#ad-host", dl).value : "";
            const nb = host && (H.nearby || []).find((n) => n.host === host);
            // Bluetooth: pick from what the hub's machine is paired with, compatible devices first
            $("#ad-conn", dl).innerHTML = `<label class="field wide"><span>Bluetooth device</span><select class="input" id="ad-bt"><option value="">Looking for paired devices…</option></select></label>
              <label class="field wide" id="ad-mac-f" hidden><span>Bluetooth address</span><input class="input" id="ad-mac" value="${esc(prefill.mac || "")}" placeholder="84:D3:52:1A:51:DF" spellcheck="false" autocomplete="off"></label>`;
            $("#ad-help", dl).textContent = host ? `The Bluetooth devices ${hostName(host)} is paired with. ${hostName(host)} keeps the device's link and passes on your orders.` : "Pair the device with this phone or PC in the system's Bluetooth settings first; it then appears in this list.";
            const sel = $("#ad-bt", dl), macF = $("#ad-mac-f", dl);
            const typed = () => { macF.hidden = sel.value !== "__type"; if (!macF.hidden) $("#ad-mac", dl).focus(); };
            sel.onchange = () => {
              typed();
              const o = sel.selectedOptions[0];
              if (o && o.dataset.plugin && o.dataset.plugin !== $("#ad-plugin", dl).value) { $("#ad-plugin", dl).value = o.dataset.plugin; }
              const n = $("#ad-name", dl); if (o && o.dataset.name && n && !n.value) n.value = o.dataset.name;
            };
            (nb ? Promise.resolve({ devices: nb.bt || [] }) : hapi("/bluetooth/paired")).then((r) => {
              const ds = r.devices || [];
              const opt = (x) => `<option value="${esc(x.mac)}" data-plugin="${esc(x.plugin || "")}" data-name="${esc(x.name || "")}" ${x.configured ? "disabled" : ""}>${esc(x.name || x.mac)} · ${esc(x.mac)}${x.configured ? " (already added)" : ""}</option>`;
              const ok = ds.filter((x) => x.plugin), other = ds.filter((x) => !x.plugin);
              sel.innerHTML = (ds.length ? "" : `<option value="">${esc(r.error ? cap(r.error) : "No paired Bluetooth devices")}</option>`) +
                (ok.length ? `<optgroup label="Works with KorIoT">${ok.map(opt).join("")}</optgroup>` : "") +
                (other.length ? `<optgroup label="Other paired devices">${other.map(opt).join("")}</optgroup>` : "") +
                `<option value="__type">Type the address…</option>`;
              const first = ok.find((x) => !x.configured);
              if (prefill.mac) sel.value = prefill.mac;
              else if (first) sel.value = first.mac;
              else if (!ds.length) sel.value = "__type";
              sel.onchange();
            }).catch(() => { sel.innerHTML = `<option value="__type">Type the address…</option>`; typed(); });
          } else {
            $("#ad-conn", dl).innerHTML = "";
            $("#ad-help", dl).textContent = "This device type has no connection settings yet.";
          }
        };
        $("#ad-plugin", dl).onchange = conn; conn();
        if ($("#ad-host", dl)) $("#ad-host", dl).onchange = conn;
        // paired Bluetooth devices that KorIoT can drive, offered right away
        if (!prefill.plugin) hapi("/bluetooth/paired").catch(() => ({ devices: [] })).then((r) => {
          const ok = (r.devices || []).filter((x) => x.plugin && !x.configured).map((x) => ({ ...x, host: "", by: hubName() }));
          for (const n of H.nearby || []) for (const x of n.bt || []) if (x.plugin) ok.push({ ...x, host: n.host, by: hostName(n.host) });
          const box = $("#ad-bt-found", dl); if (!box || !ok.length) return;
          box.innerHTML = `<div class="bt-found">${icon("check", "status-ic")}<span>Ready over Bluetooth: ${ok.map((x, i) => `<button class="btn" data-btf="${i}" title="Paired with ${esc(x.by)}">${esc(x.name || x.mac)}${x.host ? ` <span class="muted">· ${esc(x.by)}</span>` : ""}</button>`).join(" ")}</span></div>`;
          $$("[data-btf]", box).forEach((b) => (b.onclick = () => {
            const x = ok[+b.dataset.btf];
            $("#ad-plugin", dl).value = x.plugin; prefill.mac = x.mac;
            if ($("#ad-host", dl)) $("#ad-host", dl).value = x.host;
            conn();
            const n = $("#ad-name", dl); if (n && !n.value) n.value = x.name || "";
          }));
        });
        $("#ad-room", dl).onchange = (e) => {
          if (e.target.value !== "__new") return;
          // browser dialogs are avoided in the app window: swap the menu for a text field
          const f = document.createElement("input"); f.className = "input"; f.id = "ad-newroom"; f.placeholder = "Room name";
          e.target.replaceWith(f); f.focus();
        };
        $("#ad-cancel", dl).onclick = close;
        $("#ad-name", dl).focus();
        $("#ad-ok", dl).onclick = () => act(async () => {
          const plugin = $("#ad-plugin", dl).value; const p = ps.find((x) => x.id === plugin) || {};
          const roomEl = $("#ad-room", dl) || $("#ad-newroom", dl);
          const room = roomEl ? roomEl.value.trim() : "";
          const body = { name: $("#ad-name", dl).value.trim(), room: room === "__new" ? "" : room, plugin, options: {} };
          if (p.driver === "sim" && $("#ad-load", dl)) body.options.load_w = String($("#ad-load", dl).value || 60);
          if (p.driver === "tuya-local") {
            body.address = $("#ad-ip", dl).value.trim(); body.remote_id = $("#ad-rid", dl).value.trim();
            body.key = $("#ad-key", dl).value; body.version = $("#ad-ver", dl).value;
            if (body.key.length !== 16) throw new Error("the local key must be exactly 16 characters");
            if (!body.remote_id) throw new Error("enter the device ID");
          }
          if ($("#ad-bt", dl)) {
            const v = $("#ad-bt", dl).value;
            body.address = (v === "__type" || !v ? $("#ad-mac", dl).value : v).trim().toUpperCase();
            if (!/^([0-9A-F]{2}[:-]){5}[0-9A-F]{2}$/.test(body.address)) throw new Error("enter the speaker's Bluetooth address, like 84:D3:52:1A:51:DF");
          }
          if ($("#ad-host", dl) && $("#ad-host", dl).value) body.host = $("#ad-host", dl).value;
          if (room && room !== "__new" && !(H.st.rooms || []).includes(room)) await addRoom(room);
          await hapi("/devices", body);
          close(); H.room = "all"; select("devices");
        }, "The device could not be added.");
      });
  }

  async function addRoom(room) {
    const cfg = await hapi("/config");
    if (!cfg.rooms.includes(room)) { cfg.rooms.push(room); await hapi("/config", cfg, "PUT"); }
  }

  function scanSheet() {
    const ro = member(); // family phones scan their own Wi-Fi and add nothing
    localDialog(hsheet("hub", "Scan the Network", `<p>${ro ? "Tuya devices on the Wi-Fi this phone is on, listening for 8 seconds. To use one, ask the home's owner to add it and share it with you." : "Tuya devices announce themselves on your Wi-Fi every few seconds. The hub listens for 8 seconds."}</p><div class="sub-title">Wi-Fi</div><span class="aqua-progress wide indet" id="sc-bar"><span></span></span><div id="sc-res"></div><div id="sc-bt"></div><div id="sc-phones"></div>`, `<span class="left muted" id="sc-note">${ro ? "Listening on this phone…" : `Listening on ${esc(hubName())}…`}</span><button class="btn" id="sc-close">Close</button>`, true),
      (dl, close) => {
        $("#sc-close", dl).onclick = close;
        (ro ? dapi("/scan", {}) : hapi("/discover", {})).then((found) => {
          found = found || [];
          $("#sc-bar", dl).hidden = true;
          $("#sc-note", dl).textContent = `${plural(found.length, "device")} found`;
          $("#sc-res", dl).innerHTML = found.length ? `<table class="list"><thead><tr><th>IP address</th><th>Device ID</th><th>Protocol</th><th></th></tr></thead><tbody>
            ${found.map((f, i) => `<tr><td>${esc(f.ip)}</td><td><code>${esc(f.gwId)}</code></td><td>${esc(f.version || "?")}</td><td>${ro ? "" : f.configured ? `<span class="muted">Added</span>` : `<button class="btn" data-add="${i}">Add…</button>`}</td></tr>`).join("")}</tbody></table>`
            : `<p class="muted">No Tuya devices answered. Check that they are powered and on the same Wi-Fi as ${esc(hubName())}. Devices with newer firmware may only announce themselves on some networks.</p>`;
          $$("[data-add]", dl).forEach((b) => (b.onclick = () => {
            const f = found[+b.dataset.add]; close();
            addDeviceSheet({ ip: f.ip, id: f.gwId, version: ["3.3", "3.4", "3.5"].includes(f.version) ? f.version : "3.3", plugin: "tuya-outlet-metering" });
          }));
        }).catch((e) => { $("#sc-bar", dl).hidden = true; $("#sc-res", dl).innerHTML = `<p class="t-err">${esc(cap(e.message))}</p>`; });
        if (!ro) scanMore(dl, close);
      });
  }

  // Bluetooth devices paired with the hub's machine, and what the family's
  // phones see near them (each can be added, reached by that phone).
  function scanMore(dl, close) {
    const btRow = (x, i, host) => `<tr><td><b>${esc(x.name || "(no name)")}</b>${x.connected ? ` <span class="chip">connected</span>` : ""}<br><code>${esc(x.mac)}</code></td><td>${x.plugin ? esc(x.plugin_name || x.plugin) : `<span class="muted">not supported yet</span>`}</td>
      <td>${x.configured ? `<span class="muted">Added</span>` : x.plugin ? `<button class="btn" data-bta="${esc(host)}|${i}">Add…</button>` : ""}</td></tr>`;
    const lists = {};
    hapi("/bluetooth/paired").then((r) => {
      const ds = r.devices || []; lists[""] = ds;
      const box = $("#sc-bt", dl); if (!box) return;
      box.innerHTML = `<div class="sub-title">Bluetooth · paired with ${esc(hubName())}</div>` + (ds.length
        ? `<table class="list"><thead><tr><th>Device</th><th>KorIoT</th><th style="width:90px"></th></tr></thead><tbody>${ds.map((x, i) => btRow(x, i, "")).join("")}</tbody></table>`
        : `<p class="muted">${esc(r.error ? cap(r.error) : "No paired Bluetooth devices.")}</p>`);
      bind();
    }).catch(() => {});
    loadNearby().then((ns) => {
      const box = $("#sc-phones", dl); if (!box || !ns.length) return;
      box.innerHTML = ns.map((n) => {
        lists[n.host] = n.bt || [];
        const wifi = (n.wifi || []).filter((f) => !f.configured);
        return `<div class="sub-title">Near ${esc(hostName(n.host))} <span class="muted small">· ${esc(new Date((n.seen || n.time) * 1000).toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }))}</span></div>
          ${(n.bt || []).length ? `<table class="list"><tbody>${n.bt.map((x, i) => btRow(x, i, n.host)).join("")}</tbody></table>` : ""}
          ${wifi.length ? `<table class="list"><tbody>${wifi.map((f, i) => `<tr><td>${esc(f.ip)}</td><td><code>${esc(f.gwId)}</code></td><td><button class="btn" data-wfa="${esc(n.host)}|${i}">Add…</button></td></tr>`).join("")}</tbody></table>` : ""}
          ${!(n.bt || []).length && !wifi.length ? `<p class="muted">Nothing new near it.</p>` : ""}`;
      }).join("");
      $$("[data-wfa]", box).forEach((b) => (b.onclick = () => {
        const [host, i] = b.dataset.wfa.split("|"); const f = ns.find((n) => n.host === host).wifi.filter((x) => !x.configured)[+i];
        close(); addDeviceSheet({ ip: f.ip, id: f.gwId, version: ["3.3", "3.4", "3.5"].includes(f.version) ? f.version : "3.3", plugin: "tuya-outlet-metering", host });
      }));
      bind();
    });
    function bind() {
      $$("[data-bta]", dl).forEach((b) => (b.onclick = () => {
        const [host, i] = b.dataset.bta.split("|"); const x = (lists[host] || [])[+i]; if (!x) return;
        close(); addDeviceSheet({ plugin: x.plugin, mac: x.mac, name: x.name, host });
      }));
    }
  }

  // ---------------- vendor accounts ----------------
  // Sign in to a vendor cloud (as its app does) and bring in the account's
  // devices with their local keys. The password is used once, never saved.
  async function vendorChooser() {
    let vs;
    try { vs = await dapi("/vendors"); } catch (e) { return showMessage("This needs the KorIoT app on your PC.", e.message); }
    if (vs.length === 1) return vendorSheet(vs[0].id);
    localDialog(hsheet("cloud", "App Accounts", `<p>Sign in with the account you use in a vendor's app, and KorIoT brings in its devices with their local keys.</p>
      <table class="list"><tbody>${vs.map((v) => `<tr><td><b>${esc(v.name)}</b><br><span class="muted">${v.signed_in ? "signed in" + (v.email ? " as " + esc(v.email) : "") : v.ready ? "ready to sign in" : "needs the app's keys first"}</span></td>
        <td style="width:120px;text-align:right"><button class="btn" data-pick="${esc(v.id)}">Open…</button></td></tr>`).join("")}</tbody></table>`,
      `<button class="btn" id="vc-close">Close</button>`), (dl, close) => {
      $("#vc-close", dl).onclick = close;
      $$("[data-pick]", dl).forEach((b) => (b.onclick = () => { close(); vendorSheet(b.dataset.pick); }));
    });
  }

  async function vendorSheet(id) {
    let vs;
    try { vs = await dapi("/vendors"); } catch (e) { return showMessage("This needs the KorIoT app on your PC.", e.message); }
    const v = vs.find((x) => x.id === id);
    if (!v) return;
    const rooms = (H.st && H.st.rooms) || [];
    let list = null;
    localDialog(hsheet("cloud", `${v.name} Account`, `<div id="vs-body"></div>`,
      `<span class="left muted" id="vs-note"></span><span id="vs-btns"></span><button class="btn" id="vs-close">Close</button>`, true),
      (dl, close) => {
        $("#vs-close", dl).onclick = close;
        const body = $("#vs-body", dl), btns = $("#vs-btns", dl), note = $("#vs-note", dl);
        const busy = (on, text) => { note.textContent = text || ""; $$("button", dl).forEach((b) => { if (b.id !== "vs-close") b.disabled = on; }); };
        const err = (e) => { busy(false); const p = $("#vs-err", dl); if (p) p.textContent = cap(e.message); else note.textContent = cap(e.message); };

        const keysStep = () => {
          if (v.no_lab) { // a phone running the home: the PC hub has the keys
            btns.innerHTML = v.from_pc ? `<button class="btn primary" id="vs-read">Get the Keys from ${esc(v.from_pc)}</button>` : "";
            body.innerHTML = v.from_pc
              ? `<p>KorIoT signs in to ${esc(v.name)}'s cloud the same way the ${esc(v.name)} app does, with the app's own keys. KorIoT on your PC (<b>${esc(v.from_pc)}</b>) keeps them; this phone copies them from it.</p>
                 <p class="muted">If the PC doesn't have them yet, open KorIoT on the PC, choose Action › Import from ${esc(v.name)}… and follow the steps there once.</p><p class="t-err" id="vs-err"></p>`
              : `<p>KorIoT signs in to ${esc(v.name)}'s cloud with the ${esc(v.name)} app's own keys, which KorIoT on your PC keeps.</p>
                 <p>Pair this phone with KorIoT on your PC in <b>Hubs</b>, then come back: the phone copies the keys from the PC.</p><p class="t-err" id="vs-err"></p>`;
            const rd = $("#vs-read", dl);
            if (rd) rd.onclick = () => {
              busy(true, `Getting ${v.name}'s keys from ${v.from_pc}…`);
              dapi(`/vendors/${id}/keys`, {}).then(() => { v.ready = true; busy(false); signInStep(); }).catch(err);
            };
            return;
          }
          btns.innerHTML = `<button class="btn primary" id="vs-read" ${v.can_read ? "" : "disabled"}>Read Keys from ${esc(v.name)}</button>`;
          body.innerHTML = `<p>KorIoT signs in to ${esc(v.name)}'s cloud the same way the ${esc(v.name)} app does. To do that it needs the app's own keys, read once from the app in the Lab's emulator. They stay on this PC.</p>
            <ol class="steps-list"><li>In the Lab, start the emulator.${v.can_read ? ` <span class="val s-done">${icon("check", "status-ic")}running</span>` : ""}</li>
            <li>Open ${esc(v.name)} there. It doesn't matter whether you're signed in.</li><li>Click <b>Read Keys from ${esc(v.name)}</b>. It takes about 15 seconds.</li></ol>
            <p class="t-err" id="vs-err"></p>`;
          $("#vs-read", dl).onclick = () => {
            busy(true, `Reading ${v.name}'s keys with Frida…`);
            dapi(`/vendors/${id}/keys`, {}).then(() => { v.ready = true; busy(false); signInStep(); }).catch(err);
          };
          if (!v.can_read) note.textContent = "Start the Lab's emulator first.";
        };

        const signInStep = () => {
          btns.innerHTML = `<button class="btn primary" id="vs-go">Sign In</button>`;
          const ew = v.kind === "ewelink";
          body.innerHTML = `<p>Sign in with the account you use in the ${esc(v.name)} app. KorIoT lists your devices with their local keys, so the hub can control them directly on your Wi-Fi. Your password is only used for this sign-in and isn't saved.</p>
            ${ew ? `<p class="muted">eWeLink keeps one session per app, so signing in here can sign the eWeLink app on your phone out. To keep both, create a second eWeLink account, share your devices with it from the phone app, and sign in here with that one.</p>` : ""}
            <div class="form-grid">
              <label class="field wide"><span>${ew ? "Email, or phone number starting with +" : "Email"}</span><input class="input" id="vs-email" type="${ew ? "text" : "email"}" value="${esc(v.email || "")}" autocomplete="username" spellcheck="false"></label>
              <label class="field"><span>Password</span><input class="input" id="vs-pw" type="password" autocomplete="current-password"></label>
              <label class="field"><span>Country code</span><input class="input" id="vs-cc" value="${esc(v.country || "57")}" inputmode="numeric" placeholder="57"></label>
            </div><p class="t-err" id="vs-err"></p>`;
          const go = () => {
            busy(true, `Signing in to ${v.name}…`);
            const tz = (() => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone; } catch { return ""; } })();
            dapi(`/vendors/${id}/signin`, { email: $("#vs-email", dl).value, password: $("#vs-pw", dl).value, country: $("#vs-cc", dl).value, tz })
              .then((devs) => { v.signed_in = true; v.email = $("#vs-email", dl).value.trim(); list = devs; busy(false); listStep(); })
              .catch(err);
          };
          $("#vs-go", dl).onclick = go;
          $("#vs-pw", dl).onkeydown = (e) => { if (e.key === "Enter") go(); };
          ($("#vs-email", dl).value ? $("#vs-pw", dl) : $("#vs-email", dl)).focus();
        };

        const listStep = () => {
          btns.innerHTML = `<button class="btn" id="vs-out">Sign Out</button><button class="btn" id="vs-again">Refresh</button>`;
          note.textContent = `${v.email ? v.email + " · " : ""}${plural(list.length, "device")}`;
          body.innerHTML = list.length ? `<p>Add your devices to Home. The hub finds each one's address on your Wi-Fi by itself. If a key changes (for example after re-pairing in ${esc(v.name)}), come back and click <b>Update Key</b>.</p>
            <table class="list"><thead><tr><th>Name</th><th>Type</th><th style="width:130px">Room</th><th style="width:140px"></th></tr></thead><tbody>
            ${list.map((d, i) => `<tr><td><b>${esc(d.name || d.remote_id)}</b><br><span class="muted">${esc(d.home || "")}${d.online === false ? " · offline in the cloud" : ""}</span></td>
              <td>${d.gateway ? `<span class="muted">behind a gateway (Bluetooth/Zigbee): not supported yet</span>` : d.plugin ? esc(d.plugin_name) : `<select class="input" data-type="${i}"><option value="">Choose…</option>${(pluginsCache || []).filter((p) => v.kind === "ewelink" ? String(p.driver).startsWith("ewelink") : p.driver === "tuya-local").map((p) => `<option value="${esc(p.id)}">${esc(p.name)}</option>`).join("")}</select>`}</td>
              <td>${d.in_home || d.gateway ? "" : `<select class="input" data-room="${i}"><option value="">No room</option>${rooms.map((r) => `<option>${esc(r)}</option>`).join("")}</select>`}</td>
              <td>${d.gateway ? "" : d.in_home ? (d.key_changed ? `<button class="btn" data-add="${i}">Update Key</button>` : `<span class="val s-done">${icon("check", "status-ic")}In Home</span>`)
                : `<button class="btn primary" data-add="${i}">Add to Home</button>`}</td></tr>`).join("")}</tbody></table>`
            : `<p class="muted">This account has no devices.</p>`;
          $$("[data-add]", dl).forEach((b) => (b.onclick = () => {
            const i = +b.dataset.add, d = list[i];
            const plugin = d.plugin || ($(`[data-type="${i}"]`, dl) || {}).value || "";
            if (!d.in_home && !plugin) { note.textContent = `Choose what kind of device ${d.name} is first.`; return; }
            const room = $(`[data-room="${i}"]`, dl);
            b.disabled = true;
            act(async () => {
              const update = !!d.in_home;
              const r = await dapi(`/vendors/${id}/add`, { remote_id: d.remote_id, name: d.name, room: room ? room.value : "", plugin });
              d.in_home = r.id; d.key_changed = false;
              setStatus(update ? `Updated ${d.name}'s key` : `Added ${d.name}: the hub is looking for it on your Wi-Fi`);
              reload(); listStep();
            }, "The device could not be added.").finally(() => { b.disabled = false; });
          }));
          $("#vs-again", dl).onclick = () => { busy(true, "Listing devices…"); dapi(`/vendors/${id}/devices`).then((d) => { list = d; busy(false); listStep(); }).catch((e) => { busy(false); if (/sign in/i.test(e.message)) { v.signed_in = false; signInStep(); } err(e); }); };
          $("#vs-out", dl).onclick = () => dapi(`/vendors/${id}/signout`, {}).then(() => { v.signed_in = false; list = null; note.textContent = ""; signInStep(); });
        };

        plugins().catch(() => {});
        if (!v.ready) keysStep();
        else if (v.signed_in) { busy(true, "Listing devices…"); dapi(`/vendors/${id}/devices`).then((d) => { list = d; busy(false); listStep(); }).catch((e) => { busy(false); signInStep(); err(e); }); }
        else signInStep();
      });
  }

  // ---------------- energy ----------------
  async function loadEnergy() {
    if (member() && (H.energyDev === "all" || !dev(H.energyDev))) { // members see their own meters only
      const m = devs().find((d) => has(d, "power_meter"));
      if (!m) { H.energy = null; return; }
      H.energyDev = m.id;
    }
    try {
      H.energy = await hapi(`/energy/${encodeURIComponent(H.energyDev)}?range=${H.range}&buckets=${H.range === "24h" ? 96 : H.range === "7d" ? 84 : 90}`);
      H.insights = await hapi(`/energy/${encodeURIComponent(H.energyDev)}/insights`).catch(() => null);
      if (H.energyDev === "all") {
        const meters = devs().filter((d) => has(d, "power_meter"));
        H.breakdown = await Promise.all(meters.map((d) => hapi(`/energy/${encodeURIComponent(d.id)}?range=${H.range}&buckets=1`).then((e) => ({ d, e })).catch(() => null)));
        H.breakdown = H.breakdown.filter(Boolean).sort((a, b) => b.e.kwh - a.e.kwh);
      }
    } catch (e) { H.energy = { error: e.message }; }
    if (S.section === "home" && H.tab === "energy") renderEnergy();
  }

  function renderEnergy() {
    const el = $("#page-h-energy");
    const meters = devs().filter((d) => has(d, "power_meter"));
    const e = H.energy;
    if (member() && H.energyDev === "all") { const m = meters[0]; if (m) H.energyDev = m.id; }
    const name = H.energyDev === "all" ? "Whole Home" : (dev(H.energyDev) || {}).name || H.energyDev;
    let h = offlineBanner() + `<div class="h-head">${mavIcon("energy", 64)}<div><h1>${esc(name)}</h1><p>${member() ? "Energy recorded by the home's hub, one reading per minute." : `Energy recorded by ${esc(hubName())}, one reading per minute.`}</p></div>
      <div class="h-head-r"><select class="input" id="en-dev">${member() ? "" : `<option value="all">Whole Home</option>`}${meters.map((d) => `<option value="${esc(d.id)}" ${H.energyDev === d.id ? "selected" : ""}>${esc(d.name)}</option>`).join("")}</select>
      <div class="seg-ctl txt" role="radiogroup" aria-label="Range">${[["24h", "24 Hours"], ["7d", "7 Days"], ["30d", "30 Days"]].map(([k, l]) => `<button class="${H.range === k ? "on" : ""}" role="radio" aria-checked="${H.range === k}" data-range="${k}">${l}</button>`).join("")}</div></div></div>`;
    if (!meters.length) {
      h += `<div class="h-empty">${mavIcon("energy", 72)}<div><b>No device measures power yet</b><p>Outlets with power metering appear here with their consumption, cost and peaks.</p><div class="h-empty-btns admin-only"><button class="btn" data-act="h:add">Add Device…</button></div></div></div>`;
    } else if (!e) {
      h += `<p class="muted">Loading…</p>`;
    } else if (e.error) {
      h += `<p class="t-err">${esc(cap(e.error))}</p>`;
    } else {
      const peak = e.peak_at ? new Date(e.peak_at * 1000).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" }) : "";
      h += `<div class="cards">
        <div class="card"><span>Energy</span><b>${e.kwh.toFixed(e.kwh < 10 ? 3 : 1)}<small> kWh</small></b></div>
        <div class="card"><span>Cost</span><b>${money(e.cost, e.currency)}</b><em>at ${money(H.st.home.tariff, e.currency)}/kWh</em></div>
        <div class="card"><span>Average</span><b>${fmtW(e.avg_w)}</b></div>
        <div class="card"><span>Peak</span><b>${fmtW(e.peak_w)}</b><em>${esc(peak)}</em></div></div>
        <div class="chart-box" id="en-chart">${e.points.length > 1 ? chartSVG(e.points, e.from, e.to, Math.max(560, ($("#page-h-energy").clientWidth || 900) - 60), 240, true) : `<p class="muted">${e.points.length ? "The chart fills in as the hub records a reading every minute." : "No readings in this range yet: the hub records one per minute while it runs."}</p>`}</div>`;
      if (H.energyDev === "all" && H.breakdown.length) {
        const total = H.breakdown.reduce((s, x) => s + x.e.kwh, 0) || 1;
        h += `<div class="group-title">By device</div><table class="list"><thead><tr><th>Device</th><th style="width:40%">Share</th><th style="width:110px">Energy</th><th style="width:110px">Cost</th></tr></thead><tbody>
          ${H.breakdown.map(({ d, e: x }) => `<tr><td>${esc(d.name)}</td><td><span class="share"><span style="width:${Math.round(x.kwh / total * 100)}%"></span></span></td><td>${x.kwh.toFixed(3)} kWh</td><td>${money(x.cost, x.currency)}</td></tr>`).join("")}</tbody></table>`;
      }
    }
    if (meters.length && H.insights && H.insights.hours_known) h += insightsHTML(H.insights, Math.max(560, ($("#page-h-energy").clientWidth || 900) - 60));
    el.innerHTML = h;
    bindOffline(el);
    bindInsights(el, H.insights, name);
    const sel = $("#en-dev", el); if (sel) sel.onchange = () => { H.energyDev = sel.value; H.energy = null; H.insights = null; tree(); loadEnergy(); renderEnergy(); };
    $$("[data-range]", el).forEach((b) => (b.onclick = () => { H.range = b.dataset.range; H.energy = null; renderEnergy(); loadEnergy(); }));
    const c = $("#en-chart", el); if (c && e && e.points) bindChart(c, e.points);
  }

  // ---------------- energy insights: totals, forecasts, patterns ----------------
  const DOW = ["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"];
  const kwh = (v, d) => `${(+v || 0).toFixed(d == null ? (v < 10 ? 2 : 1) : d)}<small> kWh</small>`;
  const pct = (v) => `${v > 0 ? "+" : ""}${Math.round(v)}%`;
  const hh = (h) => `${String(h).padStart(2, "0")}:00`;
  const dayLabel = (iso) => new Date(iso + "T12:00:00").toLocaleDateString([], { weekday: "short", month: "short", day: "numeric" });

  // Bars: past days (solid) and forecast days (light, with a likely range).
  function barsSVG(items, W, Hh, unit) {
    const padL = 46, padR = 8, padT = 10, padB = 24, iw = W - padL - padR, ih = Hh - padT - padB;
    const max = niceMax(Math.max(0.1, ...items.map((d) => d.high || d.v)));
    const bw = iw / Math.max(1, items.length), y = (v) => padT + ih - v / max * ih;
    let g = "";
    for (let i = 0; i <= 4; i++) { const v = max / 4 * i, yy = y(v).toFixed(1); g += `<line x1="${padL}" x2="${W - padR}" y1="${yy}" y2="${yy}" class="gl"/><text x="${padL - 6}" y="${(+yy + 4).toFixed(1)}" class="ax" text-anchor="end">${+v.toFixed(v < 10 ? 1 : 0)}</text>`; }
    const every = Math.ceil(items.length / 8);
    items.forEach((d, i) => {
      const x = padL + i * bw, w = Math.max(1, bw - 2), cls = d.f ? "bar-f" : d.hot ? "bar-hot" : "bar";
      const top = y(d.v);
      g += `<rect class="${cls}" x="${(x + 1).toFixed(1)}" y="${top.toFixed(1)}" width="${w.toFixed(1)}" height="${Math.max(0, y(0) - top).toFixed(1)}" rx="${Math.min(4, w / 2).toFixed(1)}" data-tip="${esc(d.tip)}"/>`;
      if (d.f && d.high != null) { const cx = (x + 1 + w / 2).toFixed(1); g += `<line class="whisk" x1="${cx}" x2="${cx}" y1="${y(d.high).toFixed(1)}" y2="${y(d.low).toFixed(1)}"/>`; }
      if (i % every === 0) g += `<text x="${(x + bw / 2).toFixed(1)}" y="${Hh - 8}" class="ax" text-anchor="middle">${esc(d.label)}</text>`;
      g += `<rect class="hit" x="${x.toFixed(1)}" y="${padT}" width="${bw.toFixed(1)}" height="${ih}" data-tip="${esc(d.tip)}"/>`;
    });
    return `<svg class="chart bars" viewBox="0 0 ${W} ${Hh}" width="${W}" height="${Hh}" role="img" aria-label="${esc(unit)}">${g}</svg><div class="ch-tip" hidden></div>`;
  }

  function heatHTML(ins) {
    let max = 0; ins.heatmap.forEach((r) => r.forEach((v) => { max = Math.max(max, v); }));
    const col = (v) => { const t = max ? v / max : 0; const a = [234, 242, 253], b = [31, 95, 191]; return `rgb(${a.map((x, i) => Math.round(x + (b[i] - x) * t)).join(",")})`; };
    let h = `<div class="heat"><div class="heat-row heat-hd"><span></span>${[...Array(24)].map((_, i) => `<span>${i % 3 ? "" : i}</span>`).join("")}</div>`;
    ins.heatmap.forEach((r, d) => { h += `<div class="heat-row"><span>${DOW[d]}</span>${r.map((v, i) => `<i style="background:${col(v)}" data-tip="${DOW[d]} ${hh(i)}: ${v.toFixed(2)} kWh on average"></i>`).join("")}</div>`; });
    return h + `<div class="heat-legend"><span>0</span><span class="ramp"></span><span>${max.toFixed(2)} kWh per hour</span></div></div>`;
  }

  function insightsHTML(ins, W) {
    const cur = ins.currency, src = ins.source === "device" ? "the meter's own memory" : `what ${hubName()} recorded`;
    const since = new Date(ins.first_hour * 1000).toLocaleDateString([], { month: "long", day: "numeric", year: "numeric" });
    let h = `<div class="group-title">Insights <span class="muted">· from ${esc(src)}, ${plural(ins.days, "day")} since ${esc(since)} <button class="btn small" id="in-csv">Export CSV…</button></span></div>`;
    const me = ins.month_end, n30 = ins.next_30d_total;
    h += `<div class="cards">
      <div class="card"><span>Today</span><b>${kwh(ins.Today.kwh)}</b><em>${money(ins.Today.cost, cur)}</em></div>
      <div class="card"><span>Yesterday</span><b>${kwh(ins.Yesterday.kwh)}</b><em>${money(ins.Yesterday.cost, cur)}</em></div>
      <div class="card"><span>This month so far</span><b>${kwh(ins.ThisMonth.kwh, 1)}</b><em>${money(ins.ThisMonth.cost, cur)} · last month ${ins.LastMonth.kwh.toFixed(0)} kWh</em></div>
      ${me && me.kwh ? `<div class="card hl"><span>Month-end estimate</span><b>${kwh(me.kwh, 0)}</b><em>${money(me.cost, cur)} (likely ${money(me.cost_low, cur)}–${money(me.cost_high, cur)})</em></div>` : ""}
      ${n30 && n30.kwh ? `<div class="card"><span>Next 30 days</span><b>${kwh(n30.kwh, 0)}</b><em>${money(n30.cost, cur)} (${n30.low.toFixed(0)}–${n30.high.toFixed(0)} kWh)</em></div>` : ""}</div>`;
    // days: last 45 + 14 forecast
    const past = ins.daily.slice(-45).map((d) => {
      const hot = ins.anomalies.some((a) => a.kind === "day" && a.when === d.date && a.pct > 0);
      return { v: d.kwh, label: new Date(d.date + "T12:00:00").toLocaleDateString([], { month: "short", day: "numeric" }), hot,
        tip: `${dayLabel(d.date)}: ${d.kwh.toFixed(2)} kWh · ${money(d.kwh * ins.tariff, cur)}${d.expected ? ` (usual ${d.expected.toFixed(1)})` : ""}${d.hours < 24 ? ` · ${d.hours} h of data` : ""}` };
    });
    const fut = ins.next_30d.slice(0, 14).map((d) => ({ v: d.kwh, low: d.low, high: d.high, f: true,
      label: new Date(d.date + "T12:00:00").toLocaleDateString([], { month: "short", day: "numeric" }),
      tip: `${dayLabel(d.date)} (forecast): ${d.kwh.toFixed(1)} kWh, likely ${d.low.toFixed(1)}–${d.high.toFixed(1)}` }));
    h += `<div class="sub-title">Daily energy <span class="muted">· last 45 days, then the forecast (light) with its likely range</span></div>
      <div class="chart-box" data-tips>${barsSVG(past.concat(fut), W, 220, "kWh per day")}</div>`;
    if (ins.next_24h.length) {
      const nh = ins.next_24h.map((x) => { const d = new Date(x.t * 1000); return { v: x.kwh, low: x.low, high: x.high, f: true, label: d.toLocaleTimeString([], { hour: "2-digit" }),
        tip: `${d.toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" })}: ${(x.kwh * 1000).toFixed(0)} W on average expected (${(x.low * 1000).toFixed(0)}–${(x.high * 1000).toFixed(0)})` }; });
      h += `<div class="sub-title">Next 24 hours <span class="muted">· expected kWh per hour</span></div><div class="chart-box" data-tips>${barsSVG(nh, W, 160, "kWh per hour")}</div>`;
    }
    h += `<div class="sub-title">Your usual week <span class="muted">· average kWh in each hour, last 6 weeks</span></div><div class="chart-box" data-tips>${heatHTML(ins)}</div>`;
    const facts = [];
    facts.push(["Always-on load", ins.base_load_w > 0 ? `${fmtW(ins.base_load_w)} · ${money(ins.base_load_month_cost, cur)} a month` : "none: the circuit goes fully idle at times"]);
    facts.push(["Average power", `${fmtW(ins.avg_w)} over the last 14 days`]);
    if (ins.peak_hours.length) facts.push(["Busiest hours", ins.peak_hours.map(hh).join(", ")]);
    if (ins.trend_pct) facts.push(["Trend", `${pct(ins.trend_pct)} in the last 4 weeks vs the 4 before`]);
    if (ins.weekend_pct) facts.push(["Weekends", `${pct(ins.weekend_pct)} per day vs weekdays`]);
    if (ins.max_day && ins.max_day.kwh) facts.push(["Biggest day", `${dayLabel(ins.max_day.date)}: ${ins.max_day.kwh.toFixed(1)} kWh`]);
    if (ins.max_hour && ins.max_hour.kwh) facts.push(["Biggest hour (30 days)", `${esc(ins.max_hour.when)}: ${ins.max_hour.kwh.toFixed(2)} kWh`]);
    h += `<div class="sub-title">Facts</div><table class="list kv"><tbody>${facts.map(([k, v]) => `<tr><td>${esc(k)}</td><td>${v}</td></tr>`).join("")}</tbody></table>`;
    const v = ins.voltage;
    if (v) {
      const low = v.low_pct > 5;
      h += `<div class="sub-title">Supply voltage <span class="muted">· ${plural(v.minutes, "minute")} of readings, nominal ${v.nominal} V</span></div>
        <div class="cards"><div class="card ${low ? "warn" : ""}"><span>Average</span><b>${v.avg.toFixed(1)}<small> V</small></b><em>${(v.avg / v.nominal * 100 - 100).toFixed(1)}% from nominal</em></div>
        <div class="card"><span>Lowest</span><b>${v.min.toFixed(1)}<small> V</small></b><em>${esc(new Date(v.min_at * 1000).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" }))}</em></div>
        <div class="card"><span>Highest</span><b>${v.max.toFixed(1)}<small> V</small></b></div>
        <div class="card"><span>Below ${Math.round(v.nominal * 0.9)} V</span><b>${v.low_pct.toFixed(0)}<small>% of the time</small></b></div>
        ${v.drop_per_amp ? `<div class="card"><span>Voltage drop</span><b>${v.drop_per_amp.toFixed(2)}<small> V per A</small></b><em>≈${(v.drop_per_amp).toFixed(2)} Ω between the meter and the supply</em></div>` : ""}
        ${v.power_factor ? `<div class="card"><span>Power factor</span><b>${v.power_factor.toFixed(2)}</b></div>` : ""}</div>
        ${low ? `<p class="note">The voltage spends ${v.low_pct.toFixed(0)}% of the time more than 10% below ${v.nominal} V. Appliances like compressors and motors run hotter and less efficiently at low voltage. ${v.drop_per_amp > 0.2 ? `It falls about ${v.drop_per_amp.toFixed(2)} V for every amp drawn, which points to undersized or loose wiring between the meter and the supply, or a weak supply line.` : ""}</p>` : ""}`;
    }
    if (ins.signatures.length) {
      h += `<div class="sub-title">What switches on <span class="muted">· steps of 150 W or more in the last 14 days, grouped by size</span></div>
        <table class="list"><thead><tr><th>Size</th><th>Times</th><th>Runs for</th><th>Energy</th><th>Last</th></tr></thead><tbody>
        ${ins.signatures.slice(0, 8).map((x) => `<tr><td><b>${fmtW(x.watts)}</b></td><td>${x.count}</td><td>${x.avg_minutes.toFixed(0)} min</td><td>${x.kwh.toFixed(2)} kWh · ${money(x.kwh * ins.tariff, cur)}</td><td>${esc(new Date(x.last_at * 1000).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" }))}</td></tr>`).join("")}</tbody></table>`;
    }
    if (ins.anomalies.length) {
      h += `<div class="sub-title">Unusual</div><table class="list"><thead><tr><th>When</th><th>Used</th><th>Usual</th><th></th></tr></thead><tbody>
        ${ins.anomalies.map((a) => `<tr><td>${esc(a.kind === "day" ? dayLabel(a.when) : a.when)}</td><td>${a.kwh.toFixed(2)} kWh</td><td>${a.expected.toFixed(2)} kWh</td><td class="${a.pct > 0 ? "t-err" : ""}">${pct(a.pct)}</td></tr>`).join("")}</tbody></table>`;
    }
    if (ins.monthly.length) {
      h += `<div class="sub-title">By month</div><table class="list"><thead><tr><th>Month</th><th>Energy</th><th>Cost</th><th>Per day</th></tr></thead><tbody>
        ${ins.monthly.slice().reverse().map((m) => `<tr><td>${esc(new Date(m.month + "-15T12:00:00").toLocaleDateString([], { month: "long", year: "numeric" }))}${m.days < 28 ? ` <span class="muted">(${m.days} days)</span>` : ""}</td><td>${m.kwh.toFixed(1)} kWh</td><td>${money(m.cost, cur)}</td><td>${(m.kwh / m.days).toFixed(1)} kWh</td></tr>`).join("")}</tbody></table>`;
    }
    if (ins.notes.length) h += `<p class="muted">${ins.notes.map(esc).join(" ")}</p>`;
    return h;
  }

  function bindInsights(el, ins, name) {
    $$("[data-tips]", el).forEach((box) => {
      const tip = $(".ch-tip", box) || box.appendChild(Object.assign(document.createElement("div"), { className: "ch-tip", hidden: true }));
      box.onmousemove = (ev) => {
        const t = ev.target.closest("[data-tip]");
        if (!t) { tip.hidden = true; return; }
        const r = box.getBoundingClientRect();
        tip.textContent = t.dataset.tip; tip.hidden = false;
        tip.style.left = Math.min(r.width - 220, Math.max(0, ev.clientX - r.left + 12)) + "px"; tip.style.top = (ev.clientY - r.top - 36) + "px";
      };
      box.onmouseleave = () => { tip.hidden = true; };
    });
    const b = $("#in-csv", el);
    if (b && ins) b.onclick = () => {
      const rows = [["date", "kwh", "cost", "usual_kwh", "hours_with_data"]].concat(ins.daily.map((d) => [d.date, d.kwh, Math.round(d.kwh * ins.tariff), d.expected || "", d.hours]))
        .concat(ins.next_30d.map((d) => [d.date + " (forecast)", d.kwh, Math.round(d.kwh * ins.tariff), "", ""]));
      const a = document.createElement("a");
      a.href = URL.createObjectURL(new Blob([rows.map((r) => r.join(",")).join("\n")], { type: "text/csv" }));
      a.download = `koriot-energy-${String(name).replace(/[^\w-]+/g, "-").toLowerCase()}.csv`;
      a.click(); setTimeout(() => URL.revokeObjectURL(a.href), 5000);
    };
  }

  // Line chart of watts over time: one series, 2px line, recessive grid, crosshair tooltip.
  function chartSVG(pts, from, to, W, Hh, axes) {
    const padL = axes ? 52 : 6, padR = 10, padT = 10, padB = axes ? 26 : 6;
    const iw = W - padL - padR, ih = Hh - padT - padB;
    const maxW = Math.max(1, ...pts.map((p) => p.w));
    const nice = niceMax(maxW);
    const x = (t) => padL + (t - from) / (to - from) * iw;
    const y = (w) => padT + ih - w / nice * ih;
    const line = pts.map((p, i) => `${i ? "L" : "M"}${x(p.t).toFixed(1)},${y(p.w).toFixed(1)}`).join("");
    const area = pts.length ? `${line}L${x(pts[pts.length - 1].t).toFixed(1)},${y(0)}L${x(pts[0].t).toFixed(1)},${y(0)}Z` : "";
    let grid = "";
    if (axes) {
      for (let i = 0; i <= 4; i++) {
        const v = nice / 4 * i, yy = y(v).toFixed(1);
        grid += `<line x1="${padL}" x2="${W - padR}" y1="${yy}" y2="${yy}" class="gl"/><text x="${padL - 6}" y="${(+yy + 4).toFixed(1)}" class="ax" text-anchor="end">${fmtW(v)}</text>`;
      }
      const span = to - from, step = span <= 86400 ? 6 * 3600 : span <= 7 * 86400 ? 86400 : 5 * 86400;
      const first = Math.ceil(from / step) * step;
      for (let t = first; t < to; t += step) {
        const d = new Date(t * 1000);
        const lab = span <= 86400 ? d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) : d.toLocaleDateString([], { month: "short", day: "numeric" });
        grid += `<text x="${x(t).toFixed(1)}" y="${Hh - 8}" class="ax" text-anchor="middle">${esc(lab)}</text>`;
      }
    }
    return `<svg class="chart" viewBox="0 0 ${W} ${Hh}" width="${W}" height="${Hh}" role="img" aria-label="Power over time, peak ${fmtW(maxW)}" data-from="${from}" data-to="${to}" data-pl="${padL}" data-iw="${iw}" data-max="${nice}" data-pt="${padT}" data-ih="${ih}">
      <defs><linearGradient id="ch-fill" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#3b8ff0" stop-opacity=".28"/><stop offset="1" stop-color="#3b8ff0" stop-opacity=".02"/></linearGradient></defs>
      ${grid}<path d="${area}" fill="url(#ch-fill)"/><path d="${line}" fill="none" stroke="#2f7fe0" stroke-width="2" stroke-linejoin="round"/>
      <line class="xh" y1="${padT}" y2="${padT + ih}" style="display:none"/><circle class="xd" r="4" style="display:none"/></svg><div class="ch-tip" hidden></div>`;
  }
  function niceMax(v) { const p = Math.pow(10, Math.floor(Math.log10(v))); for (const m of [1, 2, 2.5, 5, 10]) if (m * p >= v) return m * p; return 10 * p; }

  function bindChart(box, pts) {
    const svg = $("svg.chart", box); if (!svg || !pts.length) return;
    const tip = $(".ch-tip", box), xh = $(".xh", svg), xd = $(".xd", svg);
    const from = +svg.dataset.from, to = +svg.dataset.to, pl = +svg.dataset.pl, iw = +svg.dataset.iw, max = +svg.dataset.max, pt = +svg.dataset.pt, ih = +svg.dataset.ih;
    svg.onmousemove = (ev) => {
      const r = svg.getBoundingClientRect(); const sx = (ev.clientX - r.left) * (svg.viewBox.baseVal.width / r.width);
      const t = from + (sx - pl) / iw * (to - from);
      let best = pts[0]; for (const p of pts) if (Math.abs(p.t - t) < Math.abs(best.t - t)) best = p;
      const px = pl + (best.t - from) / (to - from) * iw, py = pt + ih - best.w / max * ih;
      xh.setAttribute("x1", px); xh.setAttribute("x2", px); xh.style.display = "";
      xd.setAttribute("cx", px); xd.setAttribute("cy", py); xd.style.display = "";
      tip.hidden = false;
      tip.innerHTML = `<b>${esc(fmtW(best.w))}</b><span>${esc(new Date(best.t * 1000).toLocaleString([], { weekday: "short", hour: "2-digit", minute: "2-digit" }))}${best.max > best.w ? ` · peak ${esc(fmtW(best.max))}` : ""}</span>`;
      const k = r.width / svg.viewBox.baseVal.width;
      tip.style.left = Math.min(r.width - 150, Math.max(0, px * k - 70)) + "px"; tip.style.top = Math.max(0, py * k - 52) + "px";
    };
    svg.onmouseleave = () => { tip.hidden = true; xh.style.display = "none"; xd.style.display = "none"; };
  }

  // ---------------- automations ----------------
  function ruleText(r) {
    if (r.kind === "max_on") return `Turns off after ${r.minutes} min on`;
    const days = !r.days || !r.days.length || r.days.length === 7 ? "every day" : r.days.length === 5 && [1, 2, 3, 4, 5].every((x) => r.days.includes(x)) ? "weekdays" : r.days.map((x) => DAY_NAMES[x]).join(", ");
    return `${{ on: "Turn on", off: "Turn off", toggle: "Toggle" }[r.action] || "Turn on"} at ${r.at}, ${days}`;
  }

  function renderRules() {
    const el = $("#page-h-rules");
    const rules = (H.st && H.st.rules) || [];
    let h = offlineBanner() + `<div class="h-head">${mavIcon("rules", 64)}<div><h1>Automations</h1><p>${member() ? `Run by the home's hub, ${esc(hubName())}.` : `Run by ${esc(hubName())}, even when this window is closed${activeHub() && !activeHub().local ? "" : " (while this PC is on)"}. Max on-time is also written into the device's own timer when it has one.`}</p></div>
      ${member() ? "" : `<div class="h-head-r"><button class="btn primary" data-act="h:rule">New Rule…</button></div>`}</div>`;
    const ro = member();
    if (ro) h += `<p class="muted">The home's owner sets these up; they are shown here so you know what happens to your devices.</p>`;
    if (!rules.length) h += ro ? `<div class="h-empty">${mavIcon("rules", 72)}<div><b>No automations for your devices</b><p>When the home's owner schedules one of your devices, it appears here.</p></div></div>`
      : `<div class="h-empty">${mavIcon("rules", 72)}<div><b>No automations yet</b><p>Schedules turn devices on or off at a time of day. Max on-time turns an outlet off if it stays on too long: an iron, a heater, a charger.</p><div class="h-empty-btns"><button class="btn" data-act="h:rule">New Rule…</button></div></div></div>`;
    else h += `<table class="list rules"><thead><tr><th style="width:60px">On</th><th>Name</th><th>Device</th><th>What it does</th>${ro ? "" : `<th style="width:90px"></th>`}</tr></thead><tbody>
      ${rules.map((r) => `<tr><td>${ro ? (r.enabled ? icon("check", "status-ic") : "—") : `<input type="checkbox" data-en="${esc(r.id)}" ${r.enabled ? "checked" : ""} aria-label="Enable ${esc(r.name)}">`}</td><td>${esc(r.name)}</td><td>${esc((dev(r.device_id) || {}).name || r.device_id)}</td><td>${esc(ruleText(r))}</td>
        ${ro ? "" : `<td><button class="btn" data-edit="${esc(r.id)}">Edit…</button></td>`}</tr>`).join("")}</tbody></table>`;
    el.innerHTML = h;
    bindOffline(el);
    $$("[data-en]", el).forEach((c) => (c.onchange = () => { const r = rules.find((x) => x.id === c.dataset.en); act(() => hapi("/rules", { ...r, enabled: c.checked }), "The rule could not be saved."); }));
    $$("[data-edit]", el).forEach((b) => (b.onclick = () => ruleSheet(rules.find((x) => x.id === b.dataset.edit))));
  }

  function ruleSheet(r) {
    const sw = devs().filter((d) => has(d, "switch"));
    if (!sw.length) return showMessage("Add a device first.", "Automations switch devices on and off; there is nothing to automate yet.");
    r = r || { name: "", enabled: true, kind: "schedule", device_id: sw[0].id, at: "18:30", days: [], action: "on", minutes: 60 };
    const body = `<div class="form-grid">
      <label class="field wide"><span>Name</span><input class="input" id="rl-name" value="${esc(r.name)}" placeholder="Porch light at dusk"></label>
      <label class="field"><span>Device</span><select class="input" id="rl-dev">${sw.map((d) => `<option value="${esc(d.id)}" ${d.id === r.device_id ? "selected" : ""}>${esc(d.name)}</option>`).join("")}</select></label>
      <div class="field"><span>Kind</span><div class="seg-ctl txt" role="radiogroup"><button data-kind="schedule" class="${r.kind === "schedule" ? "on" : ""}">Schedule</button><button data-kind="max_on" class="${r.kind === "max_on" ? "on" : ""}">Max On-Time</button></div></div>
    </div>
    <div class="form-grid" id="rl-sched" ${r.kind === "schedule" ? "" : "hidden"}>
      <label class="field"><span>Time</span><input class="input" type="time" id="rl-at" value="${esc(r.at || "18:30")}"></label>
      <label class="field"><span>Action</span><select class="input" id="rl-act">${[["on", "Turn on"], ["off", "Turn off"], ["toggle", "Toggle"]].map(([k, l]) => `<option value="${k}" ${r.action === k ? "selected" : ""}>${l}</option>`).join("")}</select></label>
      <div class="field wide"><span>Days (none = every day)</span><div class="days">${DAYS.map((d, i) => `<label class="day"><input type="checkbox" data-day="${i}" ${(r.days || []).includes(i) ? "checked" : ""}><span title="${DAY_NAMES[i]}">${d}</span></label>`).join("")}</div></div>
    </div>
    <div class="form-grid" id="rl-max" ${r.kind === "max_on" ? "" : "hidden"}>
      <label class="field"><span>Turn off after (minutes)</span><input class="input" type="number" min="1" max="1440" id="rl-min" value="${r.minutes || 60}"></label>
      <p class="muted wide">If the device has its own timer, the limit is also written into it each time it turns on, so it holds even if the hub is off.</p>
    </div>`;
    localDialog(hsheet("rules", r.id ? "Edit Automation" : "New Automation", body, `${r.id ? '<button class="btn danger left" id="rl-del">Delete…</button>' : ""}<button class="btn" id="rl-cancel">Cancel</button><button class="btn primary" id="rl-ok">Save</button>`),
      (dl, close) => {
        let kind = r.kind;
        $$("[data-kind]", dl).forEach((b) => (b.onclick = () => { kind = b.dataset.kind; $$("[data-kind]", dl).forEach((x) => x.classList.toggle("on", x === b)); $("#rl-sched", dl).hidden = kind !== "schedule"; $("#rl-max", dl).hidden = kind !== "max_on"; }));
        $("#rl-cancel", dl).onclick = close;
        const del = $("#rl-del", dl);
        if (del) del.onclick = () => { if (!confirmInline(del, "Delete for Good")) return; act(async () => { await hapi("/rules/" + encodeURIComponent(r.id), undefined, "DELETE"); close(); }, "The rule could not be deleted."); };
        $("#rl-ok", dl).onclick = () => act(async () => {
          const devName = (dev($("#rl-dev", dl).value) || {}).name || "";
          const out = { id: r.id || "", enabled: r.enabled !== false, kind, device_id: $("#rl-dev", dl).value,
            name: $("#rl-name", dl).value.trim() || (kind === "max_on" ? `${devName} limit` : `${devName} at ${$("#rl-at", dl).value}`) };
          if (kind === "schedule") { out.at = $("#rl-at", dl).value; out.action = $("#rl-act", dl).value; out.days = $$("[data-day]", dl).filter((c) => c.checked).map((c) => +c.dataset.day); }
          else out.minutes = Math.max(1, +$("#rl-min", dl).value || 60);
          await hapi("/rules", out); close();
          if (H.tab !== "rules") select("rules");
        }, "The rule could not be saved.");
        $("#rl-name", dl).focus();
      });
  }

  // ---------------- hubs & Raspberry Pi ----------------
  function renderHubs() {
    const el = $("#page-h-hubs");
    const hb = H.hubs;
    let h = `<div class="h-head">${mavIcon("hub", 64)}<div><h1>Hubs</h1><p>${document.body.classList.contains("shell-phone") ? "One hub controls the devices and runs the automations. Pair this phone with your PC: it works through the PC while it's on, keeps a copy of the home, and runs it by itself when the PC is off." : "One hub controls the devices and runs the automations. This PC can be the hub, or a Raspberry Pi left on at home; this PC then keeps a copy of the home so it can take over."}</p></div></div>`;
    if (!hb) { el.innerHTML = h + `<p class="muted">Loading…</p>`; return; }
    h += `<table class="list hubs"><thead><tr><th style="width:44px"></th><th>Hub</th><th>Status</th><th style="width:90px">Devices</th><th style="width:300px"></th></tr></thead><tbody>
      ${hb.hubs.map((x) => `<tr><td>${mavIcon(x.local ? "host" : "board", 32)}</td>
        <td><b>${esc(x.name)}</b><br><span class="muted">${x.local ? (document.body.classList.contains("shell-phone") ? "this phone" : "this computer") : esc(x.addr)}${x.info ? ` · KorIoT ${esc(x.info.version)} · ${esc(x.info.platform)}` : ""}${x.info && x.info.net && netName(x.info.net) ? ` · on ${esc(x.info.net.wired ? "wired " + netName(x.info.net) : netName(x.info.net))}` : ""}</span></td>
        <td>${x.standing_in ? `<span class="val s-waiting">${icon("alert", "status-ic")}Running the home while the main hub is away</span>` : x.active ? `<span class="val s-done">${icon("check", "status-ic")}Controls the home</span>` : x.online ? `<span class="val">Standby</span>` : `<span class="val s-failed">${icon("x", "status-ic")}Not answering</span>`}${!x.online && x.error ? `<br><span class="muted small">${esc(cap(x.error))}</span>` : ""}</td>
        <td>${x.online ? x.devices : "—"}</td>
        <td class="row-btns">${x.active ? "" : `<button class="btn" data-activate="${esc(x.id)}" ${x.online ? "" : "disabled"}>Make Active</button>`}
          ${!x.local ? `<button class="btn" data-push="${esc(x.id)}" ${x.online ? "" : "disabled"} title="Replace its home with this PC's copy">Send This PC's Home</button>` : ""}
          ${!x.local && !x.active ? `<button class="btn" data-forget="${esc(x.id)}">Forget</button>` : ""}</td></tr>`).join("")}
      </tbody></table>`;
    const phone = document.body.classList.contains("shell-phone");
    // diagnostics: the verbose streams (phones also open them with Volume up, down, up)
    h += `<div class="group-title">Diagnostics</div>
      <p class="muted">Verbose records in detail what this ${phone ? "phone" : "PC"} does: the message bus, its own decisions and its link with the hub. Open a stream to watch it live, or download all three as a zip.</p>
      <div class="menu vb-menu"><button class="btn menu-btn" aria-haspopup="true">Verbose ${icon("caret", "caret-ic")}</button>
        <div class="menu-pop" role="menu">${Verbose.streams.map(([id, name]) => `<button role="menuitem" data-act="verbose:${id}">${name}…</button>`).join("")}
          <hr><button role="menuitem" data-act="verbose:on">Turn Recording On</button><button role="menuitem" data-act="verbose:off">Turn Recording Off</button>
          <hr><button role="menuitem" data-act="verbose:zip">Download All (.zip)</button></div></div>`;
    if (!phone) {
      const sh = H.share || {};
      h += `<div class="group-title">Let phones use this PC's hub</div>
        <p class="muted">Phones with KorIoT pair with this hub and work through it while this PC is on. Each phone keeps a copy of the home and takes over by itself when this PC is off, then hands the home back when it returns.</p>
        ${sh.on ? `<div class="pair-row"><input class="input" id="share-link" readonly value="${esc(sh.link)}" aria-label="Pairing link for phones"><button class="btn" id="share-copy">Copy Link</button><button class="btn" id="share-off">Stop</button></div>
          <p class="muted small">Send the link to the phone (WhatsApp to yourself works), then in KorIoT on the phone open Hubs and paste it under “Pair with your PC”. Anyone with this link can control the home: share it only with your own phones.</p>`
          : `<button class="btn primary" id="share-on">Let Phones Connect</button>`}`;
    }
    // Raspberry Pi setup
    const pi = hb.pi || {};
    if (!phone) h += `<div class="group-title">Set up a Raspberry Pi as the hub</div>
      <div class="pi-box">${mavIcon("board", 56)}<div class="pi-main">
        <p>A Raspberry Pi Zero 2 W left plugged in at home keeps automations and energy history running when this PC is off. This PC prepares it over your Wi-Fi: no screen or keyboard on the Pi.</p>
        ${pi.bundled ? "" : `<div class="notice">${icon("alert", "status-ic")}<div>This build of KorIoT doesn't include the Pi's hub program (it's added to release builds). Install a release of KorIoT to set up a Pi.</div></div>`}
        <div class="form-grid pi-form">
          <label class="field"><span>Pi name or IP address</span><input class="input" id="pi-host" value="${esc(pi.host || "")}" placeholder="koriot-hub.local" spellcheck="false"></label>
          <label class="field"><span>User on the Pi</span><input class="input" id="pi-user" value="${esc(pi.user || "")}" placeholder="koriot" spellcheck="false"></label>
        </div>
        <ol class="pi-steps" id="pi-steps"></ol>
        <div class="pi-btns"><button class="btn primary" id="pi-run" ${pi.bundled ? "" : "disabled"}>Set Up Raspberry Pi</button><button class="btn" data-act="terminal">Show Output</button></div>
      </div></div>`;
    h += phone ? `<div class="group-title">Pair with your PC</div>
      <p class="muted">On the PC open Hubs › <b>Let Phones Connect</b>, send yourself the link and paste it here. This phone then works through the PC, and runs the home by itself whenever the PC is off. Invited to someone else's home? Scan their QR code with the camera, or paste the <code>koriot://join</code> link here.</p>`
      : `<div class="group-title">Pair with a hub set up by hand</div>
      <p class="muted">On the other machine run <code>korhub pair</code> and paste the link it prints (it starts with <code>koriot://pair?</code>).</p>`;
    h += `<div class="pair-row"><input class="input" id="pair-link" placeholder="${phone ? "koriot://pair?… or koriot://join?…" : "koriot://pair?hub=…"}" spellcheck="false" aria-label="Pairing link"><button class="btn" id="pair-go">${phone ? "Pair or Join" : "Pair"}</button>
      ${phone && window.KorAndroid && KorAndroid.scanInvite ? `<button class="btn primary" id="scan-inv">Scan an Invite</button>` : ""}</div>`;
    // remote access (Settings › Remote access)
    const rem = (H.st && H.st.remote) || { mode: "own", cloud_fallback: false };
    h += `<div class="group-title">Remote access</div>
      <div class="radio-list">
        <label><input type="radio" name="ra" value="own" ${rem.mode !== "vendor" ? "checked" : ""}><span><b>Own setup</b> (recommended): away from home, your phone reaches the hub at home through your broker. Vendor accounts and device keys stay on the hub.</span></label>
        <label><input type="radio" name="ra" value="vendor" ${rem.mode === "vendor" ? "checked" : ""}><span><b>Vendor clouds</b>: away from home, commands go to each brand's cloud, as the original apps do. Works with no hub running.</span></label>
        <label class="sub"><input type="checkbox" id="ra-fb" ${rem.cloud_fallback ? "checked" : ""} ${rem.mode === "vendor" ? "disabled" : ""}><span>Fall back to vendor clouds when my hub is offline</span></label>
      </div>
      <p class="muted">At home the hub always talks to devices directly. Vendor cloud routes arrive with the first plugins captured from vendor apps; until then every device uses its home Wi-Fi route.</p>`;
    if (!phone && !member()) h += relaysHTML();
    el.innerHTML = h;
    if (!phone && !member()) bindRelays(el);
    if (!phone) renderPiSteps();
    $$("[data-activate]", el).forEach((b) => (b.onclick = () => act(async () => { await dapi("/hubs/activate", { id: b.dataset.activate }); await loadHubs(); reconnectAfterSwitch(); }, "The hub could not be switched.")));
    $$("[data-push]", el).forEach((b) => (b.onclick = () => {
      if (!confirmInline(b, "Replace Its Home")) return;
      act(async () => { await dapi("/hubs/push", { id: b.dataset.push }); setStatus("Sent this PC's home"); loadHubs(); }, "The home could not be sent.");
    }));
    $$("[data-forget]", el).forEach((b) => (b.onclick = () => { if (!confirmInline(b, "Forget for Good")) return; act(async () => { await dapi("/hubs/forget", { id: b.dataset.forget }); loadHubs(); }); }));
    const savePi = () => dapi("/pi", { host: $("#pi-host", el).value, user: $("#pi-user", el).value });
    if (!phone) $("#pi-host", el).onchange = () => act(savePi);
    if (!phone) $("#pi-user", el).onchange = () => act(savePi);
    if (!phone) $("#pi-run", el).onclick = () => act(async () => {
      if (!$("#pi-host", el).value.trim() || !$("#pi-user", el).value.trim()) throw new Error("enter the Pi's name (or IP address) and its user first");
      await savePi();
      await api("/api/run", { stages: PI_STAGES });
    }, "The Raspberry Pi setup could not start.");
    const shOn = $("#share-on", el), shOff = $("#share-off", el), shCopy = $("#share-copy", el);
    if (shOn) shOn.onclick = () => act(async () => { H.share = await dapi("/hubs/share", { on: true }); renderHubs(); }, "This hub could not be offered on the network.");
    if (shOff) shOff.onclick = () => localDialog(hsheet("hub", "Stop letting phones connect?",
      `<p>Your phones and your family's phones lose this hub until you turn it on again:</p>
       <ul class="plain"><li>Your phone stops working through this PC (it runs the home by itself).</li>
       <li>Family members can't use their devices, and the phones that reach devices for the home stop passing on your orders.</li>
       <li>The message bus and its relays stop.</li></ul>
       <p class="muted">Nobody is removed: turning it on again brings everyone back.</p>`,
      `<button class="btn" id="so-no">Keep Them Connected</button><button class="btn primary danger" id="so-yes">Stop</button>`), (d, close) => {
      $("#so-no", d).onclick = close;
      $("#so-yes", d).onclick = () => act(async () => { close(); H.share = await dapi("/hubs/share", { on: false }); renderHubs(); });
      $("#so-no", d).focus();
    });
    if (shCopy) shCopy.onclick = () => { const i = $("#share-link", el); i.select(); navigator.clipboard ? navigator.clipboard.writeText(i.value) : document.execCommand("copy"); setStatus("Pairing link copied"); };
    $("#pair-go", el).onclick = () => {
      const link = $("#pair-link", el).value.trim();
      if (link.startsWith("koriot://join") && window.People) { $("#pair-link", el).value = ""; return People.join(link); }
      act(async () => { await dapi("/hubs/pair", { link }); $("#pair-link", el).value = ""; await loadHubs(); }, "The hub could not be paired.");
    };
    const si = $("#scan-inv", el); if (si) si.onclick = () => KorAndroid.scanInvite();
    $$('input[name="ra"]', el).forEach((r) => (r.onchange = () => saveRemote(el)));
    $("#ra-fb", el).onchange = () => saveRemote(el);
  }

  // Relays: free MQTT brokers on the internet that carry the home's bus
  // (sealed with the home's key) so phones away from home stay in touch.
  function relaysHTML() {
    const b = H.bus || {};
    const st = b.state || { relays: [] };
    let h = `<div class="group-title">Relays for phones away from home</div>
      <p class="muted">Phones at home use this hub's message bus directly. Away from home (and family phones in other houses) they reach it through a relay: a small MQTT broker on the internet. EMQX Serverless is free; an Oracle Always Free VM with Mosquitto works too. Everything that goes through a relay is sealed: the relay can't read it.</p>
      <div class="pi-btns"><button class="btn primary" id="rl-guide">Set Up a Relay Step by Step…</button></div>`;
    if (!b.running) return h + `<p class="muted">Turn on <b>Let Phones Connect</b> above to start the bus.</p>`;
    h += `<p class="muted small">Bus on port ${esc(st.port)} · ${st.clients} ${st.clients === 1 ? "phone" : "phones"} connected · home key ${esc(st.site_kid || "")}</p>`;
    const fam = (r) => !r.api ? `<span class="t-err">not shared</span><br><span class="muted small">add the relay's API key so each family phone gets its own login</span>`
      : r.api.error ? `<span class="t-err">${esc(cap(r.api.error))}</span>`
      : r.api.ok ? `${icon("check", "status-ic")} own login per phone${r.api.phones ? ` · ${r.api.phones}` : ""}`
      : `<span class="muted">checking the API key…</span>`;
    h += st.relays.length ? `<table class="list"><thead><tr><th>Relay</th><th>Hub login</th><th style="width:110px">Status</th><th>Family phones</th><th style="width:170px"></th></tr></thead><tbody>
      ${st.relays.map((r, i) => `<tr><td>${esc(r.addr)}</td><td>${esc(r.user || "")}</td><td>${r.connected ? `<span class="state-dot on"></span> connected` : `<span class="state-dot off"></span> not connected`}</td>
        <td>${fam(r)}</td>
        <td class="row-btns"><button class="btn" data-rl-api="${i}">API Key…</button><button class="btn" data-rl-rm="${i}">Remove</button></td></tr>`).join("")}</tbody></table>
      <p class="muted small">The hub's login stays on the hub. With the relay's API key, KorIoT makes a login for each family phone that can only use that phone's own topics, and deletes it when you remove the person or end the phone's sessions.</p>` : "";
    h += `<div class="form-grid relay-form"><label class="field"><span>Address</span><input class="input" id="rl-addr" placeholder="tls://xxxxxx.ala.eu-central-1.emqxsl.com:8883" spellcheck="false"></label>
        <label class="field"><span>User</span><input class="input" id="rl-user" spellcheck="false" autocomplete="off"></label>
        <label class="field"><span>Password</span><input class="input" id="rl-pass" type="password" autocomplete="new-password"></label></div>
      <div class="pi-btns"><button class="btn" id="rl-add">Add Relay</button></div>`;
    return h;
  }

  function bindRelays(el) {
    const g = $("#rl-guide", el); if (g) g.onclick = () => window.RelayGuide && RelayGuide.open();
    const cur = () => ((H.bus && H.bus.state && H.bus.state.relays) || []).map((r) => ({ addr: r.addr, user: r.user || "", ...(r.api ? { api: { url: r.api.url, app_id: r.api.app_id } } : {}) }));
    const save = (rs) => act(async () => { const st = await hapi("/bus/relays", rs, "PUT"); H.bus = { running: true, state: st }; renderHubs(); }, "The relays couldn't be saved.");
    const add = $("#rl-add", el);
    if (add) add.onclick = () => {
      const addr = $("#rl-addr", el).value.trim();
      if (!addr) return $("#rl-addr", el).focus();
      save([...cur(), { addr, user: $("#rl-user", el).value.trim(), pass: $("#rl-pass", el).value }]);
    };
    $$("[data-rl-rm]", el).forEach((b) => (b.onclick = () => { if (!confirmInline(b, "Remove It")) return; const rs = cur(); rs.splice(+b.dataset.rlRm, 1); save(rs); }));
    $$("[data-rl-api]", el).forEach((b) => (b.onclick = () => relayAPI(+b.dataset.rlApi, cur, save)));
  }

  // A relay's management API key: the hub makes and deletes family phones' logins with it.
  function relayAPI(i, cur, save) {
    const rs = cur(), r = rs[i], a = r.api || {};
    localDialog(sheet("cloud", `API key for ${r.addr.replace(/^tls:\/\//, "")}`,
      `<p>With the relay's API key the hub gives each family phone its own login, allowed only that phone's topics, and deletes it when the phone leaves. The first time, it also gives its own login (<code>${esc(r.user || "")}</code>) a new password that only the hub knows.</p>
       <p class="muted small">EMQX: the deployment's Overview › API key section (Deployment API Key / + New API Key). The secret is shown only once.</p>
       <div class="form-grid"><label class="field wide"><span>API endpoint</span><input class="input" id="ra-url" value="${esc(a.url || "")}" placeholder="https://xxxx.ala.eu-central-1.emqxsl.com:8443/api/v5" spellcheck="false" autocomplete="off"></label>
       <label class="field"><span>App ID</span><input class="input" id="ra-id" value="${esc(a.app_id || "")}" spellcheck="false" autocomplete="off"></label>
       <label class="field"><span>App Secret</span><input class="input" id="ra-sec" type="password" placeholder="${a.app_id ? "unchanged" : ""}" autocomplete="new-password"></label></div>`,
      `${r.api ? `<button class="btn left" id="ra-rm">Remove Key</button>` : ""}<button class="btn" id="ra-cancel">Cancel</button><button class="btn primary" id="ra-save">Save</button>`, "hform wide"),
      (d, close) => {
        $("#ra-cancel", d).onclick = close;
        const rm = $("#ra-rm", d);
        if (rm) rm.onclick = () => { if (!confirmInline(rm, "Remove It")) return; delete rs[i].api; close(); save(rs); };
        $("#ra-save", d).onclick = () => {
          const url = $("#ra-url", d).value.trim(), id = $("#ra-id", d).value.trim(), sec = $("#ra-sec", d).value;
          if (!url) return $("#ra-url", d).focus();
          if (!id) return $("#ra-id", d).focus();
          if (!sec && !(a.app_id === id && a.url)) return $("#ra-sec", d).focus();
          rs[i].api = { url, app_id: id, secret: sec };
          close(); save(rs);
          setTimeout(() => window.Home && Home.go("hubs"), 3000); // the hub checks the key in the background
        };
        setTimeout(() => $("#ra-url", d).focus(), 50);
      });
  }

  async function saveRemote(el) {
    const mode = $('input[name="ra"]:checked', el).value;
    $("#ra-fb", el).disabled = mode === "vendor";
    await act(async () => { const cfg = await hapi("/config"); cfg.remote = { mode, cloud_fallback: mode === "own" && $("#ra-fb", el).checked }; await hapi("/config", cfg, "PUT"); }, "The setting could not be saved.");
  }

  function renderPiSteps() {
    const ol = $("#pi-steps"); if (!ol || !S.snap) return;
    const st = S.snap.stages.filter((s) => PI_STAGES.includes(s.id));
    ol.innerHTML = st.map((s, i) => `<li class="pi-step ${s.status}">${mavIcon(STAGE_ICON[s.id], 28)}<div><b>${i + 1}. ${esc(s.title)}</b><span>${esc(s.status === "failed" && s.error ? cap(s.error) : s.status === "running" && s.label ? s.label : s.summary)}</span></div>
      <span class="val s-${s.status}">${STATUS_ICON[s.status] ? icon(STATUS_ICON[s.status], "status-ic") : ""}${STATUS_TEXT[s.status]}</span>
      <button class="btn" data-pistage="${s.id}" ${s.status === "running" || s.status === "waiting" ? "disabled" : ""}>${s.status === "done" ? "Run Again" : "Run"}</button></li>`).join("");
    $$("[data-pistage]", ol).forEach((b) => (b.onclick = () => act(async () => {
      const el = $("#page-h-hubs");
      await dapi("/pi", { host: $("#pi-host", el).value, user: $("#pi-user", el).value });
      await api("/api/run", { stages: [b.dataset.pistage], force: true });
    }, "The step could not run.")));
    const run = $("#pi-run"); if (run) run.disabled = !(H.hubs && H.hubs.pi && H.hubs.pi.bundled) || st.some((s) => s.status === "running" || s.status === "waiting");
  }

  // ---------------- home settings ----------------
  async function homeSettingsSheet() {
    let cfg;
    try { cfg = await hapi("/config"); } catch (e) { return showMessage("The hub did not answer.", e.message); }
    const body = `<div class="form-grid">
      <label class="field wide"><span>Home name</span><input class="input" id="hs-name" value="${esc(cfg.home.name)}"></label>
      <label class="field"><span>Electricity price per kWh</span><input class="input" type="number" min="0" step="any" id="hs-tariff" value="${cfg.home.tariff}"></label>
      <label class="field"><span>Currency</span><input class="input" id="hs-cur" value="${esc(cfg.home.currency)}" maxlength="3" style="text-transform:uppercase"></label>
      <label class="field wide"><span>Rooms (one per line)</span><textarea class="input" id="hs-rooms" rows="5">${esc((cfg.rooms || []).join("\n"))}</textarea></label></div>
      <p class="muted">Saved on ${esc(hubName())}.</p>`;
    localDialog(hsheet("home", "Home Settings", body, `<button class="btn" id="hs-cancel">Cancel</button><button class="btn primary" id="hs-ok">Save</button>`),
      (dl, close) => {
        $("#hs-cancel", dl).onclick = close;
        $("#hs-ok", dl).onclick = () => act(async () => {
          cfg.home.name = $("#hs-name", dl).value.trim() || "Home";
          cfg.home.tariff = Math.max(0, +$("#hs-tariff", dl).value || 0);
          cfg.home.currency = ($("#hs-cur", dl).value.trim() || "COP").toUpperCase();
          cfg.rooms = [...new Set($("#hs-rooms", dl).value.split("\n").map((x) => x.trim()).filter(Boolean))];
          await hapi("/config", cfg, "PUT"); close();
        }, "The settings could not be saved.");
      });
  }

  const pluginOf = (id) => (pluginsCache || []).find((x) => x.id === id);
  return { boot, show, tree, tabs, page, toolbar, act: onAction, onLabEvent, reload,
    device: dev, devices: devs, go: select, member, plugin: pluginOf, loadPlugins: plugins, hubName: () => hubName() };
})();
window.Home = Home;
window.confirmInline = (b, l) => { if (b.dataset.armed) return true; b.dataset.armed = "1"; const t = b.textContent; b.textContent = l; b.classList.add("armed");
  setTimeout(() => { if (b.isConnected) { delete b.dataset.armed; b.textContent = t; b.classList.remove("armed"); } }, 4000); return false; };
