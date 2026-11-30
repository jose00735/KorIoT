"use strict";
// Languages. The interface is written in English; in Spanish this file swaps
// every piece of interface text it knows as it appears on screen (text and
// placeholders, titles, labels). Names you gave things are never touched:
// only exact interface phrases and a few patterns are translated.
window.I18n = (() => {
  const ES = window.KOR_ES || {};
  // patterns for text with numbers or names inside
  const RX = [
    [/^(\d[\d.,]*) devices?$/, (m) => `${m[1]} ${m[1] === "1" ? "dispositivo" : "dispositivos"}`],
    [/^(\d[\d.,]*) devices? · (\d+) on(.*)$/, (m) => `${m[1]} ${m[1] === "1" ? "dispositivo" : "dispositivos"} · ${m[2]} encendido${m[2] === "1" ? "" : "s"}${tr(m[3]) ?? m[3]}`],
    [/^ · hub: (.+)$/, (m) => ` · hub: ${ES[m[1]] || m[1]}`],
    [/^(.*) · hub: (.+)$/, (m) => `${tr(m[1]) ?? m[1]} · hub: ${ES[m[2]] || m[2]}`],
    [/^(\d[\d.,]*) devices? found$/, (m) => `${m[1]} ${m[1] === "1" ? "dispositivo encontrado" : "dispositivos encontrados"}`],
    [/^at (.+)\/kWh$/, (m) => `a ${m[1]}/kWh`],
    [/^This phone reaches (\d+) devices? near it for the home, and passes on the owner's orders to (it|them)\.$/, (m) => `Este teléfono alcanza ${m[1]} ${m[1] === "1" ? "dispositivo cercano" : "dispositivos cercanos"} para la casa y les pasa las órdenes del dueño.`],
    [/^Couldn't join (.+?): (.+)$/i, (m) => `No se pudo unir a ${ES[m[1]] || m[1]}: ${tr(m[2]) ?? m[2]}`],
    [/^· (.+) now$/, (m) => `· ${m[1]} ahora`],
    [/^volume (\d+)$/, (m) => `volumen ${m[1]}`],
    [/^timer (.+)$/, (m) => `temporizador ${m[1]}`],
    [/^turns (on|off) in (.+)$/, (m) => `se ${m[1] === "on" ? "enciende" : "apaga"} en ${m[2]}`],
    [/^(\w+) lights$/, (m) => `luces ${ES[m[1]] || m[1]}`],
    [/^Hub: (.+?)( \(not answering\))?$/, (m) => `Hub: ${ES[m[1]] || m[1]}${m[2] ? " (no responde)" : ""}`],
    [/^Hello, (.+)$/, (m) => `Hola, ${m[1]}`],
    [/^(\d+) min ago$/, (m) => `hace ${m[1]} min`],
    [/^(\d+) h ago$/, (m) => `hace ${m[1]} h`],
    [/^Run by the home's hub, (.+)\.$/, (m) => `Las ejecuta el hub de la casa, ${ES[m[1]] || m[1]}.`],
    [/^(Turn on|Turn off|Toggle) at (\d\d:\d\d), (.+)$/, (m) => `${{ "Turn on": "Encender", "Turn off": "Apagar", Toggle: "Alternar" }[m[1]]} a las ${m[2]}, ${days(m[3])}`],
    [/^Turns off after (\d+) min on$/, (m) => `Se apaga tras ${m[1]} min encendido`],
    [/^Energy recorded by (.+), one reading per minute\.$/, (m) => `Energía registrada por ${ES[m[1]] || m[1]}, una lectura por minuto.`],
    [/^On · (\d+)%$/, (m) => `Encendido · ${m[1]}%`],
    [/^On · (.+)$/, (m) => `Encendido · ${tr(m[1]) ?? m[1]}`],
    [/^(.+) details$/, (m) => `Detalles de ${m[1]}`],
    [/^(.+) power$/, (m) => `Encendido de ${m[1]}`],
    [/^Hue (\d+)$/, (m) => `Tono ${m[1]}`],
    [/^(.+) — (All Devices|Energy|Automations|People|Hubs|No Room)$/, (m) => `${m[1]} — ${ES[m[2]]}`],
    [/^(\d+) (h|min) left today$/, (m) => `quedan ${m[1]} ${m[2]} hoy`],
    [/^Listening on (.+)…$/, (m) => `Escuchando en ${ES[m[1]] || m[1]}…`],
    [/^(\d[\d.,]*) kWh in 24 h(.*)$/, (m) => `${m[1]} kWh en 24 h${(m[2] || "").replace("peak", "pico")}`],
    [/^You use (.+) with the devices its owner shares with you\.$/, (m) => `Usas ${m[1] === "this home" ? "esta casa" : m[1]} con los dispositivos que su dueño comparte contigo.`],
    [/^Log from (.+)$/, (m) => `Registro de ${m[1]}`],
    [/^(\d+) lines?( · not recording)?$/, (m) => `${m[1]} línea${m[1] === "1" ? "" : "s"}${m[2] ? " · sin grabar" : ""}`],
    [/^Saved (.+) in Downloads \(only your hub can open it\)$/, (m) => `${m[1]} guardado en Descargas (solo tu hub puede abrirlo)`],
    [/^(.+) isn't on this Wi-Fi$/, (m) => `${m[1]} no está en este Wi-Fi`],
    [/^(\d+) d ago$/, (m) => `hace ${m[1]} d`],
    [/^(.+): not allowed this time$/, (m) => `${m[1]}: no lo permitieron esta vez`],
    [/^(.+): no answer$/, (m) => `${m[1]}: sin respuesta`],
    [/^Allowed: (.+) done$/, (m) => `Permitido: ${m[1]} listo`],
    [/^(.+) can use (.+) only from its own Wi-Fi: the owner doesn't let the hub pass on (.+)'s orders$/, (m) => `${m[1]} solo puede usar ${m[2]} desde su propio Wi-Fi: el dueño no deja que el hub pase sus órdenes`],
  ];
  let lang = "en", obs = null;
  const DAYS = { Sun: "dom", Mon: "lun", Tue: "mar", Wed: "mié", Thu: "jue", Fri: "vie", Sat: "sáb" };
  const days = (d) => d === "every day" ? "todos los días" : d === "weekdays" ? "entre semana" : d.split(", ").map((x) => DAYS[x] || x).join(", ");

  function tr(s) {
    if (s == null) return null;
    const k = s.trim();
    if (!k) return null;
    if (Object.prototype.hasOwnProperty.call(ES, k)) return s.replace(k, ES[k]);
    for (const [re, f] of RX) {
      const m = k.match(re);
      if (m) return s.replace(k, f(m));
    }
    return null;
  }
  const t = (s) => (lang === "es" ? tr(s) ?? s : s);

  const ATTRS = ["placeholder", "title", "aria-label"];
  function node(n) {
    if (n.nodeType === 3) {
      const p = n.parentNode;
      if (!p || p.closest && p.closest("[data-no-i18n], script, style, code, pre, .q-out, .cn-out, input, textarea")) return;
      const v = tr(n.nodeValue);
      if (v != null && v !== n.nodeValue) n.nodeValue = v;
      return;
    }
    if (n.nodeType !== 1 || n.matches("script, style, [data-no-i18n]")) return;
    for (const a of ATTRS) {
      const x = n.getAttribute(a);
      if (x) { const v = tr(x); if (v != null && v !== x) n.setAttribute(a, v); }
    }
    if (n.tagName === "INPUT" && (n.type === "button" || n.type === "submit") && n.value) { const v = tr(n.value); if (v) n.value = v; }
    for (let c = n.firstChild; c; c = c.nextSibling) node(c);
  }

  function set(l) {
    lang = l === "es" ? "es" : "en";
    document.documentElement.lang = lang;
    if (lang !== "es") { if (obs) { obs.disconnect(); obs = null; } return; }
    node(document.body);
    if (!obs) {
      obs = new MutationObserver((ms) => {
        for (const m of ms) {
          if (m.type === "characterData") node(m.target);
          else if (m.type === "attributes") node(m.target);
          else m.addedNodes.forEach(node);
        }
      });
      obs.observe(document.body, { childList: true, subtree: true, characterData: true, attributes: true, attributeFilter: ATTRS });
    }
  }

  return { set, t, get lang() { return lang; } };
})();
