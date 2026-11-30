"use strict";
// Hubs › Relays › Set Up a Relay Step by Step: a checked walk-through (like
// the Lab's phone setup) for a cloud MQTT relay, so phones away from home and
// the phones that reach devices in other houses keep in touch with the hub.
window.RelayGuide = (() => {
  const hapi = (p, body, method) => api("/api/home" + p, body, method);
  const G = { provider: "emqx", step: 0, addr: "", user: "koriot-hub", pass: "", apiUrl: "", appId: "", secret: "" };
  const link = (url, label) => `<a href="#" data-url="${esc(url)}">${esc(label)}</a>`;
  const genPass = () => {
    const a = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789";
    return Array.from(crypto.getRandomValues(new Uint8Array(20)), (b) => a[b % a.length]).join("");
  };

  const PROVIDERS = {
    emqx: {
      name: "EMQX Serverless",
      steps: [
        { title: "What you're setting up", body: () => `<p>A relay is a small MQTT broker on the internet. The hub keeps a connection to it, and phones that aren't on your Wi-Fi reach the hub through it: your phone when you're out, and family phones in other houses that report their devices and pass on your orders.</p>
            <p><b>EMQX Serverless</b> is free every month: 1 million session minutes and 1 GB of traffic, about 20 phones connected all the time. With the spend limit left at 0 you are never charged; if a month runs out, EMQX pauses the relay until the next one.</p>
            <p>Everything KorIoT sends through it is sealed with your home's keys: EMQX sees topic names and sizes, never your devices, keys or orders.</p>
            <p>${link("https://www.emqx.com/en/cloud/serverless-mqtt", "EMQX Serverless")} · about 5 minutes.</p>` },
        { title: "Create your EMQX account", body: () => `<ol><li>Open ${link("https://www.emqx.com/en/cloud/serverless-mqtt", "EMQX Serverless")} and choose <b>Get Started Free</b>.</li>
            <li>Sign up with Google, GitHub or your e-mail, and confirm the e-mail if it asks.</li>
            <li>You land in the <b>EMQX Cloud console</b>. If it asks for a project, create one (any name, e.g. <i>Home</i>).</li></ol>
            <p class="muted">No credit card is needed for Serverless.</p>` },
        { title: "Create the deployment", body: () => `<ol><li>On the Overview, click <b>New Deployment</b>.</li>
            <li>In <b>Choose Plan</b>, select <b>Serverless</b>.</li>
            <li>Leave <b>Spend Limit</b> at <b>0</b>: only the free quota is used, never a charge.</li>
            <li>Name it <i>koriot</i>, accept the Serverless terms and click <b>Deploy</b>.</li>
            <li>Wait until its status says <b>Running</b> (a few seconds).</li></ol>` },
        { title: "Add a login for KorIoT", body: () => `<ol><li>Open the <i>koriot</i> deployment and go to <b>Access Control › Authentication</b>.</li>
            <li>Click <b>Add</b>.</li>
            <li>Username: <code>${esc(G.user)}</code>. Password: the one below (copy it).</li>
            <li>Click <b>Confirm</b>.</li></ol>
            ${passBox()}<p class="muted">This login is the hub's alone. Family phones get their own logins, made by the hub with the API key (two steps ahead).</p>`, bind: bindPass },
        { title: "Copy the address", body: () => `<ol><li>In the deployment's <b>Overview</b>, find <b>Connection Information</b>.</li>
            <li>Copy the <b>Address</b> (it ends in <code>.emqxsl.com</code>) and paste it here. The port is <b>8883</b> (MQTT over TLS).</li></ol>
            ${fields("xxxxxx.ala.eu-central-1.emqxsl.com")}`, bind: bindFields, ready: () => G.addr && G.pass },
        { title: "Let the hub make family logins", body: () => `<p>Each family phone gets its own login, allowed only its own topics, and the hub deletes it when you remove that person. For that the hub needs the deployment's <b>API key</b>:</p>
            <ol><li>In the deployment's <b>Overview</b>, find the API key section (<b>Deployment API Key</b>; older consoles say <b>Create Application</b>).</li>
            <li>Click <b>+ New API Key</b> and confirm. EMQX shows an <b>App ID</b> and an <b>App Secret</b>: the secret is shown only once, so paste it here now.</li>
            <li>Copy the <b>API endpoint</b> from the same section (it ends in <code>/api/v5</code>).</li></ol>
            ${apiFields()}
            <p class="muted">Then the hub also gives <code>${esc(G.user)}</code> a new password only it knows. You can leave this empty and add the key later (Hubs › Relays › API Key…): until then family phones don't use this relay.</p>`, bind: bindAPI },
        { title: "Connect", connect: true },
      ],
    },
    hivemq: {
      name: "HiveMQ Cloud",
      steps: [
        { title: "Before you choose HiveMQ", body: () => `<p><b>HiveMQ no longer creates free Serverless brokers.</b> Existing Serverless brokers keep working until 31 December 2026, then HiveMQ deletes them.</p>
            <p>New brokers use the <b>Starter</b> plan: a 15-day free trial, then about US$0.34 an hour (around US$245 a month) plus messages. That's a lot for one home: <b>EMQX Serverless</b> is free.</p>
            <p>Use this guide if you already have a HiveMQ broker, or want the trial.</p>
            <div class="h-empty-btns"><button class="btn" id="rg-to-emqx">Use EMQX Serverless Instead</button></div>`, bind: (el) => { $("#rg-to-emqx", el).onclick = () => { G.provider = "emqx"; G.step = 0; render(); }; } },
        { title: "Sign in to HiveMQ", body: () => `<ol><li>Open ${link("https://www.hivemq.com/", "hivemq.com")} and choose <b>Try the platform</b>; sign in or create your account.</li>
            <li>The HiveMQ Platform opens (<code>app.hivemq.com</code>). The old console at console.hivemq.cloud closed in November 2026.</li></ol>` },
        { title: "Create the broker", body: () => `<ol><li>On <b>Connect</b>, click <b>Get Broker or Edge</b>, then <b>Deploy a new Broker</b>.</li>
            <li>Choose <b>HiveMQ Cloud</b> and click <b>Continue</b>.</li>
            <li>Pick the plan (Starter has the 15-day trial), name it <i>koriot</i>, accept the terms and click <b>Start Free Trial</b>.</li>
            <li>Wait until the broker shows <b>Running</b> on the <b>Connect</b> page.</li></ol>
            <p class="muted">Already have a Serverless broker? Skip this step.</p>` },
        { title: "Add a login for KorIoT", body: () => `<ol><li>On <b>Connect</b>, select the broker and click <b>Configure</b>.</li>
            <li>Open <b>Access Management</b>, then <b>Authentication › Credentials</b> and click <b>Add New</b> (on Starter: <b>Add Credentials</b>).</li>
            <li>Username: <code>${esc(G.user)}</code>; permission: publish and subscribe; password: the one below, twice.</li>
            <li>Click <b>Save</b>. It takes up to a minute to work.</li></ol>${passBox()}`, bind: bindPass },
        { title: "Copy the address", body: () => `<ol><li>In the broker's overview, copy its URL (it ends in <code>.hivemq.cloud</code>). The port is <b>8883</b> (MQTT over TLS).</li></ol>
            ${fields("xxxxxxxx.s1.eu.hivemq.cloud")}`, bind: bindFields, ready: () => G.addr && G.pass },
        { title: "Connect", connect: true },
      ],
    },
  };

  function passBox() {
    if (!G.pass) G.pass = genPass();
    return `<div class="pair-row"><input class="input" id="rg-pass" value="${esc(G.pass)}" spellcheck="false" autocomplete="off" aria-label="Password"><button class="btn" id="rg-copy">Copy</button><button class="btn" id="rg-new">New Password</button></div>`;
  }
  function bindPass(el) {
    const p = $("#rg-pass", el);
    p.oninput = () => (G.pass = p.value);
    $("#rg-copy", el).onclick = () => { p.select(); navigator.clipboard ? navigator.clipboard.writeText(p.value) : document.execCommand("copy"); setStatus("Password copied"); };
    $("#rg-new", el).onclick = () => { G.pass = p.value = genPass(); };
  }
  function fields(ph) {
    return `<div class="form-grid"><label class="field wide"><span>Address</span><input class="input" id="rg-addr" value="${esc(G.addr)}" placeholder="${esc(ph)}" spellcheck="false" autocomplete="off"></label>
      <label class="field"><span>Username</span><input class="input" id="rg-user" value="${esc(G.user)}" spellcheck="false" autocomplete="off"></label>
      <label class="field"><span>Password</span><input class="input" id="rg-pw" type="password" value="${esc(G.pass)}" autocomplete="new-password"></label></div>`;
  }
  function bindFields(el) {
    const a = $("#rg-addr", el), u = $("#rg-user", el), p = $("#rg-pw", el);
    const up = () => { G.addr = a.value.trim(); G.user = u.value.trim(); G.pass = p.value; foot(); };
    a.oninput = u.oninput = p.oninput = up;
    setTimeout(() => a.focus(), 50);
  }
  function apiFields() {
    return `<div class="form-grid"><label class="field wide"><span>API endpoint</span><input class="input" id="rg-api" value="${esc(G.apiUrl)}" placeholder="https://xxxxxx.ala.eu-central-1.emqxsl.com:8443/api/v5" spellcheck="false" autocomplete="off"></label>
      <label class="field"><span>App ID</span><input class="input" id="rg-appid" value="${esc(G.appId)}" spellcheck="false" autocomplete="off"></label>
      <label class="field"><span>App Secret</span><input class="input" id="rg-sec" type="password" value="${esc(G.secret)}" autocomplete="new-password"></label></div>`;
  }
  function bindAPI(el) {
    const u = $("#rg-api", el), i = $("#rg-appid", el), x = $("#rg-sec", el);
    if (!G.apiUrl && G.addr) u.placeholder = `https://${G.addr.replace(/^.*:\/\//, "").replace(/:.*$/, "")}:8443/api/v5`;
    const up = () => { G.apiUrl = u.value.trim(); G.appId = i.value.trim(); G.secret = x.value; foot(); };
    u.oninput = i.oninput = x.oninput = up;
  }
  const hasAPI = () => G.provider === "emqx" && G.apiUrl && G.appId && G.secret;
  // "host", "host:port", "tls://host:port", "mqtts://…" → tls://host:8883
  function normalize(addr) {
    let a = addr.trim().replace(/^(mqtts?|ssl|tls|wss?):\/\//i, "").replace(/\/.*$/, "");
    if (!/:\d+$/.test(a)) a += ":8883";
    return "tls://" + a;
  }

  let dl = null, close = null;
  const steps = () => PROVIDERS[G.provider].steps;

  function render() {
    const st = steps()[G.step], n = steps().length;
    const head = `<div class="rg-provider seg-ctl txt" role="radiogroup" aria-label="Relay service">${Object.entries(PROVIDERS).map(([k, p]) =>
      `<button class="${G.provider === k ? "on" : ""}" role="radio" aria-checked="${G.provider === k}" data-prov="${k}">${esc(p.name)}${k === "emqx" ? " (free)" : ""}</button>`).join("")}</div>
      <div class="rg-dots">${steps().map((_, i) => `<span class="${i < G.step ? "done" : i === G.step ? "cur" : ""}"></span>`).join("")}</div>`;
    const body = st.connect ? `<div id="rg-check"><p>KorIoT saves the relay and connects the hub to it:</p><p class="rg-line"><code>${esc(normalize(G.addr))}</code> · ${esc(G.user)}</p><div id="rg-status"><span class="aqua-progress wide indet"><span></span></span></div></div>` : st.body();
    $("#rg-title", dl).textContent = `Step ${G.step + 1} of ${n} · ${st.title}`;
    $("#rg-body", dl).innerHTML = head + `<div class="rg-step">${body}</div>`;
    $$("[data-prov]", dl).forEach((b) => (b.onclick = () => { if (G.provider !== b.dataset.prov) { G.provider = b.dataset.prov; G.step = 0; render(); } }));
    $$("[data-url]", dl).forEach((a) => (a.onclick = (e) => { e.preventDefault(); openURL(a.dataset.url); }));
    if (st.bind) st.bind($("#rg-body", dl));
    foot();
    if (st.connect) connect();
  }
  function foot() {
    const st = steps()[G.step];
    $("#rg-back", dl).hidden = G.step === 0;
    const nx = $("#rg-next", dl);
    nx.textContent = st.connect ? "Done" : G.step === steps().length - 2 ? "Connect" : "Next";
    nx.disabled = st.ready ? !st.ready() : false;
    if (st.bind === bindAPI) { const some = G.apiUrl || G.appId || G.secret; nx.disabled = !!some && !hasAPI(); if (!some) nx.textContent = "Skip and Connect"; }
  }

  async function connect() {
    const box = $("#rg-status", dl), nx = $("#rg-next", dl);
    nx.disabled = true;
    try {
      const cur = await hapi("/bus");
      if (!cur.running) throw new Error("the hub's bus is off: turn on Let Phones Connect first");
      const addr = normalize(G.addr);
      const keep = (cur.state.relays || []).filter((r) => r.addr !== addr).map((r) => ({ addr: r.addr, user: r.user || "", ...(r.api ? { api: { url: r.api.url, app_id: r.api.app_id } } : {}) }));
      const mine = { addr, user: G.user, pass: G.pass };
      if (hasAPI()) mine.api = { url: G.apiUrl, app_id: G.appId, secret: G.secret };
      await hapi("/bus/relays", [...keep, mine], "PUT");
      const t0 = Date.now();
      for (;;) {
        await new Promise((r) => setTimeout(r, 1000));
        const b = await hapi("/bus");
        const me = (b.state.relays || []).find((r) => r.addr === addr);
        if (me && me.connected && (!mine.api || (me.api && (me.api.ok || me.api.error)))) {
          const fam = !mine.api ? `<p class="muted">Family phones don't use this relay until you add its API key (Hubs › Relays › API Key…). Your own phones do.</p>`
            : me.api.error ? `<p class="t-err">The API key didn't work: ${esc(me.api.error)}. Fix it in Hubs › Relays › API Key…; the hub's own connection works meanwhile.</p>`
            : `<p class="rg-ok">${icon("check", "status-ic")} <b>API key works.</b> The hub gave <code>${esc(G.user)}</code> a new password only it knows, and makes each family phone its own login.</p>`;
          box.innerHTML = `<p class="rg-ok">${icon("check", "status-ic")} <b>Connected.</b> The hub is on the relay.</p>${fam}
            <p>Phones pick it up by themselves within a few minutes the next time they reach the hub at home; away from home they use it. Nothing else to set up.</p>`;
          nx.disabled = false;
          G.secret = "";
          return;
        }
        if (Date.now() - t0 > 40000) throw new Error(me && me.connected ? "the relay works, but its API didn't answer" : "no answer from the relay");
      }
    } catch (e) {
      box.innerHTML = `<p class="t-err">${esc(cap(e.message))}</p>
        <ul class="plain"><li>Check the address: no spaces, the one from the console, port 8883.</li>
        <li>Check the username and password, and that you clicked Confirm/Save (HiveMQ takes up to a minute).</li>
        <li>On EMQX, check the deployment says Running and its monthly quota isn't used up.</li></ul>
        <div class="h-empty-btns"><button class="btn" id="rg-retry">Try Again</button></div>`;
      $("#rg-retry", dl).onclick = () => connect();
      nx.disabled = false;
      nx.textContent = "Close";
    }
  }

  function open(provider) {
    G.provider = provider || "emqx"; G.step = 0;
    localDialog(sheet("cloud", "Set Up a Relay", `<b id="rg-title" class="rg-title"></b><div id="rg-body" class="rg-body"></div>`,
      `<button class="btn left" id="rg-cancel">Cancel</button><button class="btn" id="rg-back">Back</button><button class="btn primary" id="rg-next">Next</button>`, "guide hform wide"),
      (d, c) => {
        dl = d; close = c;
        $("#rg-cancel", d).onclick = () => { c(); if (window.Home) Home.go("hubs"); };
        $("#rg-back", d).onclick = () => { G.step--; render(); };
        $("#rg-next", d).onclick = () => {
          const st = steps()[G.step];
          if (st.connect) { c(); if (window.Home) Home.go("hubs"); return; }
          G.step++; render();
        };
        render();
      });
  }
  return { open };
})();
