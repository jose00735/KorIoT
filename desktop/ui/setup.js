"use strict";
// The Setup Assistant: the first start, in the style of the Mac's. It decides
// what this app is for — the PC hub (everything, the Lab included), a phone
// hub (everything but the Lab), or a family member's phone (only what the
// home shares, in Spanish by default) — and stores it with PUT /api/desk/setup.
window.SetupAssistant = (() => {
  const A = { lang: "en", langTouched: false, profile: "pc", name: "", home: "", share: true, joined: null, step: 0, path: [] };
  const dapi = (p, body, method) => api("/api/desk" + p, body, method);
  const T = (s) => I18n.t(s);
  const phone = () => document.body.classList.contains("shell-phone");

  const STEPS = {
    welcome: {
      icon: "home", title: "Welcome", sub: "Choose your language.",
      body: () => `<ul class="sa-list" role="listbox" aria-label="${T("Language")}">${[["en", "English"], ["es", "Español"]].map(([k, l]) =>
        `<li role="option" tabindex="0" data-lang="${k}" aria-selected="${A.lang === k}" class="${A.lang === k ? "sel" : ""}">${l}</li>`).join("")}</ul>`,
      bind: (el) => $$("[data-lang]", el).forEach((li) => (li.onclick = li.onkeydown = (e) => {
        if (e.type === "keydown" && e.key !== "Enter" && e.key !== " ") return;
        A.lang = li.dataset.lang; A.langTouched = true; I18n.set(A.lang); render();
      })),
      next: () => (A.locked ? "member-name" : phone() ? "role" : "pc-home"),
    },
    role: {
      icon: "phone", title: "How will you use KorIoT?", sub: "A phone that joins a home it was invited to stays a family member's phone.",
      body: () => `<ul class="sa-cards">
        <li tabindex="0" data-role="hub" class="${A.profile === "hub" ? "sel" : ""}">${mavIcon("home", 48)}<div><b>${T("Run my home")}</b><span>${T("This phone controls your devices, on its own or together with your PC.")}</span></div></li>
        <li tabindex="0" data-role="member" class="${A.profile === "member" ? "sel" : ""}">${mavIcon("phone", 48)}<div><b>${T("Join a home I was invited to")}</b><span>${T("Use the devices a family member or landlord shares with you.")}</span></div></li></ul>`,
      bind: (el) => $$("[data-role]", el).forEach((li) => (li.onclick = () => {
        A.profile = li.dataset.role;
        if (A.profile === "member" && !A.langTouched && A.lang !== "es") { A.lang = "es"; I18n.set("es"); }
        render();
      })),
      ready: () => A.profile === "hub" || A.profile === "member",
      next: () => (A.profile === "member" ? "member-name" : "hub-home"),
    },
    "pc-home": {
      icon: "home", title: "This PC runs your home", sub: "It controls your devices, keeps the energy history and runs the automations. People, hubs and the Lab are managed from here too.",
      body: () => names(),
      bind: bindNames,
      ready: () => A.name.trim() && A.home.trim(),
      next: () => "pc-phones",
    },
    "pc-phones": {
      icon: "phone", title: "Phones and family", sub: "Your phone can work through this PC and stand in when it's off. Family members join with a QR code you make in People.",
      body: () => `<label class="sa-check"><input type="checkbox" id="sa-share" ${A.share ? "checked" : ""}> <span>${T("Let phones connect to this PC's hub")}</span></label>
        <p class="sa-note">${T("You can turn it off in Hubs at any time.")}</p>`,
      bind: (el) => { $("#sa-share", el).onchange = (e) => (A.share = e.target.checked); },
      next: async () => { if (A.share) await dapi("/hubs/share", { on: true }).catch(() => {}); return "done"; },
    },
    "hub-home": {
      icon: "home", title: "This phone runs your home", sub: "It controls your devices and keeps the energy history. Everything but the Lab, which lives on the PC.",
      body: () => names(),
      bind: bindNames,
      ready: () => A.name.trim() && A.home.trim(),
      next: () => "hub-pair",
    },
    "hub-pair": {
      icon: "hub", title: "Pair with your PC", sub: "Optional. On the PC open Hubs › Let Phones Connect, send yourself the link and paste it here. Skip if this phone runs the home alone.",
      body: () => `<input class="input sa-input" id="sa-pair" placeholder="koriot://pair?…" spellcheck="false" autocomplete="off"><p class="sa-note" id="sa-err"></p>`,
      next: async (el) => {
        const link = $("#sa-pair", el).value.trim();
        if (link) {
          const r = await dapi("/hubs/pair", { link });
          await dapi("/hubs/activate", { id: r.id }); // work through the PC from now on
        }
        return "done";
      },
      nextLabel: (el) => (el && $("#sa-pair", el) && $("#sa-pair", el).value.trim() ? "Pair" : "Skip"),
    },
    "member-name": {
      icon: "app", title: "What's your name?", sub: "The home's owner sees it next to what you do.",
      body: () => `<input class="input sa-input" id="sa-name" value="${esc(A.name)}" placeholder="${T("Your name")}" autocomplete="given-name" spellcheck="false">`,
      bind: (el) => { const n = $("#sa-name", el); n.oninput = () => { A.name = n.value; foot(); }; setTimeout(() => n.focus(), 50); },
      ready: () => A.name.trim(),
      next: () => "member-join",
    },
    "member-join": {
      icon: "phone", title: "Scan the invite", sub: "Ask the home's owner for an invite: they make a QR code in People. Scan it, or paste the link they sent you.",
      body: () => `${window.KorAndroid && KorAndroid.scanInvite ? `<button class="btn primary sa-big" id="sa-scan">${T("Scan the QR Code")}</button>` : ""}
        <input class="input sa-input" id="sa-link" placeholder="koriot://join?…" spellcheck="false" autocomplete="off"><p class="sa-note" id="sa-err"></p>`,
      bind: (el) => {
        const l = $("#sa-link", el);
        l.oninput = () => foot();
        const sc = $("#sa-scan", el); if (sc) sc.onclick = () => KorAndroid.scanInvite();
        window.korJoinLink = (link) => { l.value = link; foot(); go(); };
      },
      ready: (el) => el && $("#sa-link", el) && $("#sa-link", el).value.trim().startsWith("koriot://join"),
      next: async (el) => {
        const k = window.KorAndroid;
        A.joined = await dapi("/hubs/join", { link: $("#sa-link", el).value.trim(), phone: k && k.deviceName ? k.deviceName() : "", peer_key: k && k.peerKey ? k.peerKey() : "" });
        return "done";
      },
      nextLabel: () => "Join",
    },
    done: {
      icon: "home", title: "You're all set", sub: "",
      body: () => A.profile === "member"
        ? `<p class="sa-lead">${T("You're in")} <b>${esc((A.joined && (A.joined.home || A.joined.name)) || T("the home"))}</b>.</p><p class="sa-note">${T("Your devices appear as soon as the owner shares them with you.")}</p>`
        : `<p class="sa-lead"><b>${esc(A.home)}</b> ${T("is ready.")}</p><p class="sa-note">${T(A.profile === "pc" ? "Add your devices with Add Device, Scan or your app accounts." : "Add your devices with Add Device or Scan.")}</p>`,
      next: async () => {
        await dapi("/setup" + (A.profile !== "member" ? "?home=" + encodeURIComponent(A.home.trim()) : ""), { lang: A.lang, profile: A.profile, name: A.name.trim() }, "PUT");
        if (window.KorAndroid && KorAndroid.setUserName && A.name.trim()) KorAndroid.setUserName(A.name.trim());
        location.reload();
        return null;
      },
      nextLabel: () => "Start Using KorIoT",
      noBack: true,
    },
  };

  function names() {
    return `<div class="sa-form"><label class="field"><span>${T("Your name")}</span><input class="input" id="sa-name" value="${esc(A.name)}" autocomplete="given-name" spellcheck="false"></label>
      <label class="field"><span>${T("Your home's name")}</span><input class="input" id="sa-home" value="${esc(A.home)}" placeholder="${T("Home")}" spellcheck="false"></label></div>`;
  }
  function bindNames(el) {
    const n = $("#sa-name", el), h = $("#sa-home", el);
    n.oninput = () => { A.name = n.value; foot(); };
    h.oninput = () => { A.home = h.value; foot(); };
    setTimeout(() => (A.name ? h : n).focus(), 50);
  }

  let root = null;
  const cur = () => STEPS[A.path[A.path.length - 1]];

  function render() {
    const s = cur();
    const body = $(".sa-body", root);
    body.innerHTML = `<div class="sa-icon">${mavIcon(s.icon, 72)}</div><h1>${T(s.title)}</h1>${s.sub ? `<p class="sa-sub">${T(s.sub)}</p>` : ""}<div class="sa-content">${s.body()}</div>`;
    body.classList.remove("in"); void body.offsetWidth; body.classList.add("in");
    if (s.bind) s.bind(body);
    foot();
  }
  function foot() {
    const s = cur(), body = $(".sa-body", root);
    $("#sa-back", root).hidden = A.path.length < 2 || !!s.noBack;
    $("#sa-back", root).textContent = T("Back");
    const nx = $("#sa-next", root);
    nx.textContent = T(s.nextLabel ? s.nextLabel(body) : "Continue");
    nx.disabled = s.ready ? !s.ready(body) : false;
  }
  async function go() {
    const s = cur(), body = $(".sa-body", root), nx = $("#sa-next", root);
    if (nx.disabled) return;
    nx.disabled = true;
    try {
      const n = await s.next(body);
      if (n) { A.path.push(n); render(); }
    } catch (e) {
      const er = $("#sa-err", body);
      if (er) { er.textContent = cap(e.message); er.classList.add("t-err"); } else showMessage(T("Something went wrong."), e.message);
      foot();
    }
  }

  function show(su) {
    const s = su.setup || {};
    A.lang = s.lang || (/^es/i.test(navigator.language || "") ? "es" : "en");
    A.name = s.name || (window.KorAndroid && KorAndroid.userName ? KorAndroid.userName() : "") || "";
    A.home = su.home && su.home !== "Home" ? su.home : "";
    A.locked = !!su.member_locked; // a family member's phone: only joining homes with an invite
    A.profile = phone() ? (su.member || A.locked ? "member" : "") : "pc";
    I18n.set(A.lang);
    A.path = ["welcome"];
    root = document.createElement("div");
    root.className = "sa-layer";
    root.innerHTML = `<div class="sa-win" role="dialog" aria-modal="true" aria-label="KorIoT Setup">
      <div class="sa-body"></div>
      <div class="sa-foot"><button class="btn" id="sa-back">Back</button><span class="sa-flex"></span><button class="btn primary" id="sa-next">Continue</button></div></div>`;
    document.body.appendChild(root);
    $("#sa-back", root).onclick = () => { A.path.pop(); render(); };
    $("#sa-next", root).onclick = go;
    root.addEventListener("keydown", (e) => { if (e.key === "Enter" && !e.target.matches("button, li")) go(); });
    render();
  }

  return { show };
})();
