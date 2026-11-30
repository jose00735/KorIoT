"use strict";
// People: who may use the home, their phones, permissions and time limits,
// invites by QR code, and the activity log. On the phone, opening this
// screen and saving changes asks for the fingerprint.
window.People = (() => {
  const P = { list: null, acts: [], okUntil: 0 };
  const ROLES = [["member", "Family member"], ["tenant", "Tenant"], ["guest", "Guest"], ["owner", "Owner"]];
  const roleName = (r) => (ROLES.find((x) => x[0] === r) || [r, r])[1];
  const phone = () => document.body.classList.contains("shell-phone");
  const hapi = (p, body, method) => api("/api/home" + p, body, method);
  const ago = (t) => { if (!t) return "never"; const s = Date.now() / 1000 - t; return s < 90 ? "just now" : s < 3600 ? Math.round(s / 60) + " min ago" : s < 86400 ? Math.round(s / 3600) + " h ago" : new Date(t * 1000).toLocaleDateString(); };

  // Fingerprint on the phone (good for 5 minutes); nothing to do on the PC.
  function gate(then) {
    if (!phone() || !window.KorAndroid || !KorAndroid.signWithFinger || Date.now() < P.okUntil) return then();
    const id = "g" + Math.random().toString(36).slice(2);
    const ch = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(24)))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
    const prev = window.korSigned;
    window.korSigned = (rid, sig, err) => {
      if (rid !== id) return prev && prev(rid, sig, err);
      window.korSigned = prev;
      if (sig) { P.okUntil = Date.now() + 5 * 60000; then(); }
      else setStatus(err ? "Fingerprint: " + err : "This needs your fingerprint");
    };
    KorAndroid.signWithFinger(id, ch);
  }

  async function load() {
    try { P.list = await hapi("/people"); } catch (e) { P.list = { error: e.message }; }
    try { P.acts = await hapi("/activity?n=60"); } catch { P.acts = []; }
  }

  function devName(id) { const d = Home.device(id); return d ? d.name : id; }
  function personName(id) { if (id === "owner") return "Owner"; const p = (P.list || []).find && P.list.find((x) => x.id === id); return p ? p.name : id; }

  async function render(el) {
    el.innerHTML = `<div class="h-head">${mavIcon("phone", 64)}<div><h1>People</h1><p>Who may use the home, with which phones, which devices and how long. Invite someone with a QR code: their phone joins this hub with its own key.</p></div>
      <div class="h-head-r"><button class="btn primary" id="pp-invite">Invite Someone…</button></div></div><p class="muted">Loading…</p>`;
    await load();
    const L = P.list;
    let h = el.firstElementChild.outerHTML;
    if (!L || L.error) {
      h += `<p class="t-err">${esc(cap((L && L.error) || "Couldn't load people"))}</p>`;
    } else if (!L.length) {
      h += `<div class="h-empty">${mavIcon("phone", 72)}<div><b>Only you so far</b><p>Invite family, tenants or guests. You choose which devices each person sees, whether their phone talks to the device directly or through this hub, the hours, and a daily or weekly time limit.</p></div></div>`;
    } else {
      h += `<table class="list"><thead><tr><th>Person</th><th>Phones</th><th>Can use</th><th style="width:250px"></th></tr></thead><tbody>
        ${L.map((p) => `<tr><td><b>${esc(p.name)}</b><br><span class="muted">${esc(roleName(p.role))}</span></td>
          <td>${p.phones.length ? p.phones.map((x) => `${esc(x.name)} <span class="muted small">· ${esc(ago(x.last_seen))}</span>`).join("<br>") : `<span class="muted">none</span>`}</td>
          <td>${p.role === "owner" ? "everything" : summary(p)}</td>
          <td class="row-btns">${p.role === "owner" ? "" : `<button class="btn" data-perm="${esc(p.id)}">Permissions…</button>`}
            <button class="btn" data-more="${esc(p.id)}">Add Phone…</button>
            <button class="btn" data-end="${esc(p.id)}" title="Signs their phones out: they need a new invite">End Sessions</button>
            <button class="btn" data-rm="${esc(p.id)}">Remove</button></td></tr>`).join("")}</tbody></table>`;
    }
    h += `<div class="sub-title">Recent activity</div>`;
    const acts = (P.acts || []).filter((e) => e.kind !== "result").slice(-40).reverse();
    const results = {}; (P.acts || []).forEach((e) => { if (e.kind === "result" && e.result) results[e.result.id] = e.result; });
    h += acts.length ? `<table class="list"><thead><tr><th style="width:120px">When</th><th>Who</th><th>Device</th><th>What</th><th>Result</th></tr></thead><tbody>
      ${acts.map((e) => { const o = e.order || {}; const r = results[o.id]; return `<tr><td>${esc(new Date(e.time * 1000).toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }))}</td>
        <td>${e.kind === "unreported" ? `<span class="muted">at the device</span>` : esc(personName(o.user))}</td><td>${esc(devName(e.device || o.device))}</td>
        <td>${e.kind === "unreported" ? esc(e.note || "") : esc(`${o.cap}.${o.action} ${o.params ? JSON.stringify(o.params) : ""}`)}</td>
        <td>${e.kind === "failed" ? `<span class="t-err">no answer</span>` : r ? (r.result === "ok" ? `ok${r.countdown_min ? ` · off in ${r.countdown_min} min` : ""}` : `<span class="t-err">${esc(r.result)}</span>`) : ""}</td></tr>`; }).join("")}</tbody></table>`
      : `<p class="muted">Every order from every phone appears here: who, what, when and how it went.</p>`;
    el.innerHTML = h;
    $("#pp-invite", el).onclick = () => gate(() => invite());
    $$("[data-perm]", el).forEach((b) => (b.onclick = () => gate(() => perms(P.list.find((p) => p.id === b.dataset.perm)))));
    $$("[data-more]", el).forEach((b) => (b.onclick = () => gate(() => invite(P.list.find((p) => p.id === b.dataset.more)))));
    $$("[data-end]", el).forEach((b) => (b.onclick = () => gate(() => act(async () => { await hapi(`/people/${b.dataset.end}/end-sessions`, {}); setStatus("Their phones were signed out"); render(el); }))));
    $$("[data-rm]", el).forEach((b) => (b.onclick = () => { if (!confirmInline(b, "Remove for Good")) return; gate(() => act(async () => { await hapi(`/people/${b.dataset.rm}`, undefined, "DELETE"); render(el); })); }));
  }

  function summary(p) {
    const g = (p.grants || [])[0];
    if (!g || (!(g.devices || []).length && !(g.rooms || []).length)) return `<span class="muted">nothing yet</span>`;
    const what = (g.devices || []).map(devName).concat(g.rooms || []).join(", ");
    const parts = [esc(what)];
    if (g.hours && g.hours.from) parts.push(`${esc(g.hours.from)}–${esc(g.hours.to)}`);
    if (g.quota && g.quota.minutes) parts.push(`${fmtMin(g.quota.minutes)} a ${g.quota.per === "week" ? "week" : "day"}`);
    const relay = { ask: "through the hub if you allow each time", deny: "never through the hub" }[g.relay] || "through the hub";
    parts.push(g.direct ? `directly on the Wi-Fi, else ${relay}` : relay);
    return parts.join(" · ");
  }
  const fmtMin = (m) => m >= 60 ? `${Math.floor(m / 60)} h${m % 60 ? " " + (m % 60) + " min" : ""}` : `${m} min`;

  function invite(person) {
    localDialog(sheet("phone", person ? `Add a phone for ${person.name}` : "Invite someone",
      `<div id="iv-form">${person ? `<p>Scan the code with the new phone's camera (or the KorIoT app) to add it to ${esc(person.name)}'s phones.</p>` : `<p>They scan the code with their phone's camera; KorIoT opens and joins this hub. The code works once, for 30 minutes.</p>
        <div class="form-grid"><label class="field"><span>Name</span><input class="input" id="iv-name" placeholder="Ana" spellcheck="false"></label>
        <label class="field"><span>Role</span><select class="input" id="iv-role">${ROLES.map(([v, l]) => `<option value="${v}">${l}</option>`).join("")}</select></label></div>`}</div>
       <div id="iv-out"></div>`,
      `<button class="btn" id="iv-close">Close</button><button class="btn primary" id="iv-go">Make Code</button>`, "hform"),
      (d, close) => {
        $("#iv-close", d).onclick = () => { close(); Home.go("people"); };
        $("#iv-go", d).onclick = () => act(async () => {
          const r = await hapi("/people/invite", person ? { person: person.id } : { name: $("#iv-name", d).value, role: $("#iv-role", d).value });
          $("#iv-go", d).hidden = true;
          $("#iv-out", d).innerHTML = `<div class="qr-box"><img src="${r.qr}" alt="Invite QR code" width="220" height="220"></div>
            ${r.addr_missing ? `<p class="t-err">This hub isn't offered on the home network yet: turn on Hubs › Let Phones Connect first, then make a new code.</p>` : ""}
            <p class="muted small">Or send the link: <input class="input" readonly value="${esc(r.link)}" style="width:100%" onclick="this.select()"></p>
            <p class="muted small">Valid until ${esc(new Date(r.expires * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }))}, once.</p>`;
        }, "The invite couldn't be made.");
        const n = $("#iv-name", d); if (n) n.focus();
      });
  }

  function perms(p) {
    const g = (p.grants && p.grants[0]) || {};
    const devs = (Home.devices ? Home.devices() : []);
    const on = new Set(g.devices || []);
    const q = g.quota || {};
    localDialog(sheet("phone", `${p.name}: permissions`,
      `<div class="form-grid"><label class="field"><span>Role</span><select class="input" id="pm-role">${ROLES.map(([v, l]) => `<option value="${v}" ${p.role === v ? "selected" : ""}>${l}</option>`).join("")}</select></label></div>
       <div class="sub-title">Devices ${esc(p.name)} can use</div>
       <div class="pm-devs">${devs.length ? devs.map((d) => `<label><input type="checkbox" value="${esc(d.id)}" ${on.has(d.id) ? "checked" : ""}> ${esc(d.name)} <span class="muted small">${esc(d.room || "")}</span></label>`).join("") : `<p class="muted">No devices yet.</p>`}</div>
       <div class="sub-title">What they can do</div>
       <div class="radio-list"><label><input type="radio" name="pm-allow" value="switch" ${!(g.allow || []).includes("*") ? "checked" : ""}><span>Switch on and off</span></label>
         <label><input type="radio" name="pm-allow" value="all" ${(g.allow || []).includes("*") ? "checked" : ""}><span>Everything the device offers (brightness, colour, timers…)</span></label></div>
       <div class="sub-title">On the device's Wi-Fi</div>
       <div class="radio-list"><label><input type="checkbox" id="pm-direct" ${g.direct ? "checked" : ""}><span>Their phone controls the devices itself when it's on their Wi-Fi (fastest, works with the hub off). The hub sends that phone the devices' keys, so removing them later means re-pairing those devices. Devices with a time limit always go through the hub. Leave off for tenants and guests.</span></label></div>
       <div class="sub-title">Through the hub or another phone</div>
       <p class="muted small">When their phone isn't on the device's Wi-Fi, the hub (or a family phone near the device) can pass their orders on.</p>
       <div class="radio-list">${[["allow", "Always allow"], ["ask", "Ask me each time (you get a request to allow or deny; it expires after 2 minutes)"], ["deny", "Never: only directly, on the device's Wi-Fi"]].map(([v, l]) =>
         `<label><input type="radio" name="pm-relay" value="${v}" ${(g.relay || "allow") === v ? "checked" : ""}><span>${l}</span></label>`).join("")}</div>
       <div class="sub-title">When</div>
       <div class="form-grid"><label class="field"><span>From</span><input class="input" type="time" id="pm-from" value="${esc((g.hours && g.hours.from) || "")}"></label>
         <label class="field"><span>Until</span><input class="input" type="time" id="pm-to" value="${esc((g.hours && g.hours.to) || "")}"></label></div>
       <div class="sub-title">Time limit</div>
       <div class="form-grid"><label class="field"><span>Limit</span><select class="input" id="pm-per"><option value="">No limit</option><option value="day" ${q.per === "day" ? "selected" : ""}>Per day</option><option value="week" ${q.per === "week" ? "selected" : ""}>Per week</option></select></label>
         <label class="field"><span>Hours</span><input class="input" type="number" min="0.25" step="0.25" id="pm-h" value="${q.minutes ? q.minutes / 60 : ""}" placeholder="3"></label>
         <label class="field"><span>Counted</span><select class="input" id="pm-shared"><option value="0">For ${esc(p.name)} alone</option><option value="1" ${q.shared ? "selected" : ""}>Shared by everyone on the device</option></select></label></div>
       <p class="muted small">When ${esc(p.name)} turns a limited device on, KorIoT also sets the device's own timer to the time left, so it switches off on time even if the hub is off.</p>`,
      `<button class="btn" id="pm-cancel">Cancel</button><button class="btn primary" id="pm-save">Save</button>`, "hform wide"),
      (d, close) => {
        $("#pm-cancel", d).onclick = close;
        $("#pm-save", d).onclick = () => gate(() => act(async () => {
          const devices = $$(".pm-devs input:checked", d).map((x) => x.value);
          const allow = $('input[name="pm-allow"]:checked', d).value === "all" ? ["*"] : ["switch.*", "countdown.*"];
          const grant = { devices, allow, direct: $("#pm-direct", d).checked, relay: $('input[name="pm-relay"]:checked', d).value };
          if (grant.relay === "deny" && !grant.direct) {
            if (!confirmInline($("#pm-save", d), "Save Anyway")) { setStatus("With Never and no direct control they can't use these devices at all"); return; }
          }
          const f = $("#pm-from", d).value, t = $("#pm-to", d).value;
          if (f && t) grant.hours = { from: f, to: t };
          const per = $("#pm-per", d).value, hrs = parseFloat($("#pm-h", d).value);
          if (per && hrs > 0) grant.quota = { per, minutes: Math.round(hrs * 60), shared: $("#pm-shared", d).value === "1", warn: [10, 2] };
          await hapi(`/people/${p.id}`, { role: $("#pm-role", d).value, grants: devices.length ? [grant] : [] }, "PUT");
          close(); setStatus(`Saved ${p.name}'s permissions`); Home.go("people");
        }, "The permissions couldn't be saved."));
      });
  }

  // A koriot://join link (scanned with the camera, or pasted on the Hubs page).
  function join(link) {
    localDialog(sheet("phone", "Join a home", `<p>Join the home that sent this invite? This phone will use the devices its owner shares with you.</p>`,
      `<button class="btn" id="jn-no">Not Now</button><button class="btn primary" id="jn-go">Join</button>`, "hform"),
      (d, close) => {
        $("#jn-no", d).onclick = close;
        $("#jn-go", d).onclick = () => act(async () => {
          const k = window.KorAndroid;
          const r = await api("/api/desk/hubs/join", { link, phone: k && k.deviceName ? k.deviceName() : "", peer_key: k && k.peerKey ? k.peerKey() : "" });
          close(); setStatus(`Joined ${r.name}`); setTimeout(() => location.reload(), 600);
        }, "Couldn't join.");
      });
  }
  window.korJoinLink = join;

  // ---- orders waiting for the owner (relay mode "Ask me each time") ----
  const AP = { queue: [], open: null };
  function what(a) {
    const p = a.params || {};
    if (a.capability === "switch" && a.action === "set") return `turn ${p.on ? "on" : "off"} ${a.device_name}`;
    if (a.capability === "switch" && a.action === "toggle") return `switch ${a.device_name} on or off`;
    return `${a.capability}.${a.action}${Object.keys(p).length ? " " + JSON.stringify(p) : ""} on ${a.device_name}`;
  }
  function approval(a) {
    if (!a || !a.id) return;
    if (a.status !== "waiting") { // answered (here or on another screen) or expired
      AP.queue = AP.queue.filter((x) => x.id !== a.id);
      if (AP.open && AP.open.id === a.id) AP.open.close(); else badge();
      return;
    }
    if (AP.queue.some((x) => x.id === a.id) || (AP.open && AP.open.id === a.id)) return;
    AP.queue.push(a);
    nextApproval();
    badge();
  }
  // Shown on its own layer, above any open sheet and in any section, so a
  // request never waits behind another dialog.
  function nextApproval() {
    if (AP.open) return;
    AP.queue = AP.queue.filter((x) => x.expires > Date.now() / 1000);
    badge();
    if (!AP.queue.length) return;
    const a = AP.queue.shift();
    const left = () => Math.max(0, Math.round(a.expires - Date.now() / 1000));
    const layer = document.createElement("div");
    layer.className = "ap-layer";
    layer.innerHTML = sheet("phone", `${a.name} asks to ${what(a)}`,
      `<p><b>${esc(a.name)}</b>${a.phone ? ` (${esc(a.phone)})` : ""} asked the hub to do it for them: their phone isn't controlling that device itself. Their permission says to ask you each time.</p>
       <p class="muted small" id="ap-left"></p>${AP.queue.length ? `<p class="muted small">${AP.queue.length} more waiting.</p>` : ""}`,
      `<button class="btn" id="ap-no">Deny</button><button class="btn primary" id="ap-yes">Allow</button>`, "hform");
    document.body.appendChild(layer);
    const close = () => { clearInterval(iv); layer.remove(); if (AP.open && AP.open.id === a.id) AP.open = null; nextApproval(); };
    AP.open = { id: a.id, close };
    badge();
    const tick = () => { const n = left(); const el = $("#ap-left", layer); if (el) el.textContent = n ? `Expires in ${n} s.` : "Expired."; return n; };
    tick();
    const iv = setInterval(() => { if (!tick()) close(); }, 1000);
    const answer = (allow) => act(async () => {
      $("#ap-yes", layer).disabled = $("#ap-no", layer).disabled = true;
      try {
        const r = await hapi(`/approvals/${a.id}`, { allow });
        setStatus(allow ? (r.result ? `${a.device_name}: ${r.result}` : `Allowed: ${a.name} could ${what(a)}`) : `Denied ${a.name}'s request`);
      } finally { close(); }
    }, "The answer couldn't be sent.");
    $("#ap-yes", layer).onclick = () => answer(true);
    $("#ap-no", layer).onclick = () => answer(false);
    $("#ap-yes", layer).focus();
  }
  // the status bar says how many requests wait (clicking shows the next one)
  function badge() {
    let b = document.getElementById("ap-badge");
    const n = AP.queue.length + (AP.open ? 1 : 0);
    if (!n) { if (b) b.remove(); return; }
    if (!b) {
      b = document.createElement("button");
      b.id = "ap-badge"; b.className = "ap-badge";
      b.onclick = () => nextApproval();
      const bar = document.querySelector(".status-right");
      if (bar) bar.prepend(b); else document.body.appendChild(b);
    }
    b.textContent = n === 1 ? "1 request waiting" : `${n} requests waiting`;
  }
  async function loadApprovals() {
    try { (await hapi("/approvals")).forEach(approval); } catch { /* older hub, or not the owner */ }
  }

  return { render, gate, join, approval, loadApprovals };
})();
