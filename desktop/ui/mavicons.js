"use strict";
// Original KorIoT icons drawn in the spirit of 2013 OS X icons: real materials
// (aluminium, glass, paper, metal), soft top light, a drop shadow under each object.
// Usage: mavIcon("phone", 48) -> SVG markup.

const MAV_DEFS = `
<linearGradient id="mg-alu" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#fbfbfb"/><stop offset=".5" stop-color="#d9dadc"/><stop offset="1" stop-color="#a9abaf"/></linearGradient>
<linearGradient id="mg-alu-dark" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#8d9096"/><stop offset="1" stop-color="#4c4f55"/></linearGradient>
<linearGradient id="mg-glass" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#2c3440"/><stop offset=".55" stop-color="#0e1218"/><stop offset="1" stop-color="#05070a"/></linearGradient>
<linearGradient id="mg-shine" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#fff" stop-opacity=".55"/><stop offset="1" stop-color="#fff" stop-opacity="0"/></linearGradient>
<linearGradient id="mg-blue" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#8cc8ff"/><stop offset=".5" stop-color="#3b8ff0"/><stop offset="1" stop-color="#1257c7"/></linearGradient>
<linearGradient id="mg-green" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#b6ef7a"/><stop offset=".5" stop-color="#5fc23a"/><stop offset="1" stop-color="#2f8a1e"/></linearGradient>
<linearGradient id="mg-red" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#ff8f84"/><stop offset=".5" stop-color="#e8382c"/><stop offset="1" stop-color="#a5150d"/></linearGradient>
<linearGradient id="mg-brass" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#fff1b8"/><stop offset=".45" stop-color="#e0b24a"/><stop offset="1" stop-color="#9a6a12"/></linearGradient>
<linearGradient id="mg-paper" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#ffffff"/><stop offset="1" stop-color="#e9eaec"/></linearGradient>
<linearGradient id="mg-cardboard" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#e8c48e"/><stop offset="1" stop-color="#b98a4c"/></linearGradient>
<linearGradient id="mg-cardboard-top" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#f4d9ab"/><stop offset="1" stop-color="#d9b072"/></linearGradient>
<linearGradient id="mg-mug" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#b9461c"/><stop offset=".35" stop-color="#f08a4b"/><stop offset=".7" stop-color="#d0602a"/><stop offset="1" stop-color="#8f3311"/></linearGradient>
<linearGradient id="mg-toolbox" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#ff7b6b"/><stop offset=".55" stop-color="#d5301f"/><stop offset="1" stop-color="#8e1408"/></linearGradient>
<linearGradient id="mg-screen" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#5ad1c9"/><stop offset=".5" stop-color="#2d7fd8"/><stop offset="1" stop-color="#2a3f9e"/></linearGradient>
<linearGradient id="mg-tile" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#3a4251"/><stop offset="1" stop-color="#11151c"/></linearGradient>
<radialGradient id="mg-rec" cx=".42" cy=".35" r=".7"><stop offset="0" stop-color="#ff9a8f"/><stop offset=".45" stop-color="#e32a1d"/><stop offset="1" stop-color="#7d0a03"/></radialGradient>
<radialGradient id="mg-disc" cx=".5" cy=".3" r=".8"><stop offset="0" stop-color="#ffffff"/><stop offset=".6" stop-color="#cfd1d5"/><stop offset="1" stop-color="#8e9196"/></radialGradient>
<filter id="mf-drop" x="-20%" y="-20%" width="140%" height="150%"><feDropShadow dx="0" dy="1.6" stdDeviation="1.4" flood-color="#000" flood-opacity=".38"/></filter>`;

const MAV_ICONS = {
  // ---- Home section (original drawings) ----
  home: `<g filter="url(#mf-drop)"><path d="M8 30 32 9l24 21" fill="none" stroke="#7a3d1c" stroke-width="6" stroke-linecap="round" stroke-linejoin="round"/>
    <path d="M14 29 32 13.5 50 29v26H14z" fill="url(#mg-paper)" stroke="#b9bcc2"/>
    <rect x="27" y="38" width="10" height="17" rx="1.5" fill="url(#mg-blue)"/><rect x="18" y="33" width="7" height="7" rx="1" fill="#9cc9f2" stroke="#6e8db0"/>
    <rect x="39" y="33" width="7" height="7" rx="1" fill="#ffe08a" stroke="#c49a2c"/>
    <path d="M8 30 32 9l24 21" fill="none" stroke="url(#mg-red)" stroke-width="4" stroke-linecap="round" stroke-linejoin="round"/></g>`,
  outlet: `<g filter="url(#mf-drop)"><rect x="12" y="7" width="40" height="50" rx="9" fill="url(#mg-paper)" stroke="#b9bcc2"/>
    <rect x="17" y="13" width="30" height="30" rx="15" fill="#eef0f2" stroke="#c9ccd1"/>
    <rect x="25" y="20" width="3.6" height="10" rx="1.5" fill="#3b3f46"/><rect x="35.4" y="20" width="3.6" height="10" rx="1.5" fill="#3b3f46"/>
    <path d="M29 35a3 3 0 0 1 6 0v3h-6z" fill="#3b3f46"/><circle cx="32" cy="50" r="2.6" fill="url(#mg-green)"/>
    <path d="M13 16c0-5 4-8 9-8h20c5 0 9 3 9 8v4C38 23 26 23 13 20z" fill="url(#mg-shine)" opacity=".6"/></g>`,
  outletOn: `<g filter="url(#mf-drop)"><rect x="12" y="7" width="40" height="50" rx="9" fill="url(#mg-paper)" stroke="#b9bcc2"/>
    <rect x="17" y="13" width="30" height="30" rx="15" fill="#eef0f2" stroke="#c9ccd1"/>
    <rect x="25" y="20" width="3.6" height="10" rx="1.5" fill="#3b3f46"/><rect x="35.4" y="20" width="3.6" height="10" rx="1.5" fill="#3b3f46"/>
    <path d="M29 35a3 3 0 0 1 6 0v3h-6z" fill="#3b3f46"/><circle cx="32" cy="50" r="5" fill="#b6ef7a" opacity=".45"/><circle cx="32" cy="50" r="2.8" fill="#8ff05a"/></g>`,
  light: `<g filter="url(#mf-drop)"><path d="M32 6a17 17 0 0 0-10 30.8c2 1.6 3 3.6 3 6.2h14c0-2.6 1-4.6 3-6.2A17 17 0 0 0 32 6z" fill="#e9ecef" stroke="#b5b9bf"/>
    <path d="M27 26c2 3 3 7 3 17M37 26c-2 3-3 7-3 17" fill="none" stroke="#9aa0a8" stroke-width="1.4"/>
    <rect x="24" y="43" width="16" height="11" rx="2" fill="url(#mg-alu)"/><path d="M24 46.5h16M24 50h16" stroke="#8c8f94"/><path d="M28 54h8l-2 4h-4z" fill="#5a5e65"/>
    <path d="M22 13c3-4 8-6 12-5" fill="none" stroke="#fff" stroke-width="3" stroke-linecap="round" opacity=".8"/></g>`,
  lightOn: `<g filter="url(#mf-drop)"><circle cx="32" cy="23" r="22" fill="#ffe27a" opacity=".35"/><path d="M32 6a17 17 0 0 0-10 30.8c2 1.6 3 3.6 3 6.2h14c0-2.6 1-4.6 3-6.2A17 17 0 0 0 32 6z" fill="#fff2a8" stroke="#e0b24a"/>
    <path d="M27 26c2 3 3 7 3 17M37 26c-2 3-3 7-3 17" fill="none" stroke="#e0a21a" stroke-width="1.6"/>
    <rect x="24" y="43" width="16" height="11" rx="2" fill="url(#mg-alu)"/><path d="M24 46.5h16M24 50h16" stroke="#8c8f94"/><path d="M28 54h8l-2 4h-4z" fill="#5a5e65"/></g>`,
  device: `<g filter="url(#mf-drop)"><rect x="10" y="12" width="44" height="40" rx="8" fill="url(#mg-alu)"/><rect x="16" y="18" width="32" height="20" rx="3" fill="url(#mg-glass)"/><circle cx="32" cy="45" r="3" fill="url(#mg-blue)"/></g>`,
  board: `<g filter="url(#mf-drop)"><rect x="6" y="15" width="52" height="34" rx="4" fill="#1f7a3a"/><rect x="6.5" y="15.5" width="51" height="33" rx="3.5" fill="none" stroke="#2fa352"/>
    <rect x="23" y="24" width="15" height="15" rx="1.5" fill="#25282d"/><rect x="25" y="26" width="11" height="11" rx="1" fill="#3b3f46"/>
    <path d="M10 19h44" stroke="#e0b24a" stroke-width="2.4" stroke-dasharray="1.6 1.4"/>
    <rect x="44" y="35" width="10" height="9" rx="1" fill="url(#mg-alu)"/><rect x="9" y="38" width="9" height="6" rx="1" fill="url(#mg-alu)"/>
    <circle cx="11" cy="45" r="1.6" fill="#e0b24a"/><circle cx="53" cy="19.5" r="1.6" fill="#e0b24a"/>
    <path d="M18 30h5M18 33h5M38 30h4M38 33h4" stroke="#8fd3a3" stroke-width=".9"/></g>`,
  cloud: `<g filter="url(#mf-drop)"><path d="M18 48a11 11 0 0 1-1.5-21.9A14.5 14.5 0 0 1 44 21.5 12.5 12.5 0 1 1 46.5 48z" fill="url(#mg-blue)"/>
    <path d="M18.5 47.3a10.3 10.3 0 0 1-1.4-20.5l.5-.1.2-.5A13.8 13.8 0 0 1 43.4 22l.3.4.5-.1a11.8 11.8 0 1 1 2.3 25z" fill="none" stroke="#fff" stroke-opacity=".35"/>
    <path d="M17 30c2-8 9-13 17-12 4 .5 7 2.5 9 5-10-2-19 1-26 7z" fill="url(#mg-shine)"/>
    <path d="M26 38l5 4 8-9" fill="none" stroke="#fff" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round"/></g>`,
  hub: `<g filter="url(#mf-drop)"><path d="M42 12l4-6" stroke="#5a5e65" stroke-width="2.4" stroke-linecap="round"/><circle cx="46.5" cy="5.5" r="2.4" fill="url(#mg-blue)"/>
    <rect x="8" y="14" width="48" height="38" rx="10" fill="url(#mg-alu)"/><rect x="8.5" y="14.5" width="47" height="37" rx="9.5" fill="none" stroke="#8c8f94"/>
    <path d="M22 31a14 14 0 0 1 20 0M26 35.5a8 8 0 0 1 12 0" fill="none" stroke="#3b8ff0" stroke-width="2.8" stroke-linecap="round"/><circle cx="32" cy="40" r="2.6" fill="#3b8ff0"/>
    <path d="M9 23c0-5 4-8 9-8h28c5 0 9 3 9 8v3C38 29 26 29 9 26z" fill="url(#mg-shine)" opacity=".6"/></g>`,
  energy: `<g filter="url(#mf-drop)"><circle cx="32" cy="34" r="24" fill="url(#mg-alu)"/><circle cx="32" cy="34" r="19" fill="url(#mg-paper)" stroke="#a9abaf"/>
    <path d="M17 38a15 15 0 0 1 30 0" fill="none" stroke="#c9ccd1" stroke-width="4"/><path d="M17 38a15 15 0 0 1 21-13.7" fill="none" stroke="url(#mg-green)" stroke-width="4"/>
    <path d="M32 38 40 25" stroke="#d5301f" stroke-width="2.2" stroke-linecap="round"/><circle cx="32" cy="38" r="2.6" fill="#3b3f46"/>
    <path d="M30 44h-3l4-7v5h3l-4 7z" fill="#e0a21a"/></g>`,
  rules: `<g filter="url(#mf-drop)"><circle cx="32" cy="32" r="25" fill="url(#mg-alu)"/><circle cx="32" cy="32" r="20" fill="url(#mg-paper)" stroke="#a9abaf"/>
    <path d="M32 18v14l9 6" fill="none" stroke="#3b3f46" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/><circle cx="32" cy="32" r="2.4" fill="#d5301f"/>
    <path d="M32 14v3M50 32h-3M32 50v-3M14 32h3" stroke="#8c8f94" stroke-width="2"/></g>`,
  // KorIoT Lab app icon: dark glass tile, glowing circuit "K"
  app: `<g filter="url(#mf-drop)"><rect x="6" y="5" width="52" height="52" rx="12" fill="url(#mg-tile)"/>
    <rect x="6.5" y="5.5" width="51" height="51" rx="11.5" fill="none" stroke="#5b6475" stroke-opacity=".7"/>
    <path d="M23 18v28M23 33l14-15M28 28l11 18" stroke="#4fd1ff" stroke-width="5" stroke-linecap="round" stroke-linejoin="round" fill="none"/>
    <circle cx="37" cy="18" r="3.4" fill="#9cf0ff"/><circle cx="39" cy="46" r="3.4" fill="#9cf0ff"/><circle cx="23" cy="46" r="3.4" fill="#9cf0ff"/>
    <path d="M7 17c0-6 5-11 11-11h28c6 0 11 5 11 11v5C40 27 22 27 7 23z" fill="url(#mg-shine)" opacity=".5"/></g>`,
  host: `<g filter="url(#mf-drop)"><rect x="7" y="9" width="50" height="34" rx="3" fill="url(#mg-alu)"/>
    <rect x="10" y="12" width="44" height="26" rx="1" fill="url(#mg-glass)"/>
    <path d="M14 33l7-8 5 5 8-11 8 9 6-5" fill="none" stroke="#56d364" stroke-width="2" stroke-linejoin="round"/>
    <path d="M26 43h12l2 8H24z" fill="url(#mg-alu-dark)"/><rect x="18" y="51" width="28" height="4" rx="1.5" fill="url(#mg-alu)"/>
    <path d="M10 12h44v8C38 23 24 22 10 19z" fill="url(#mg-shine)" opacity=".35"/></g>`,
  java: `<g filter="url(#mf-drop)"><path d="M15 24h30v19a10 10 0 0 1-10 10H25a10 10 0 0 1-10-10z" fill="url(#mg-mug)"/>
    <path d="M45 28h3a6 6 0 0 1 0 12h-3" fill="none" stroke="#b9461c" stroke-width="4"/>
    <ellipse cx="30" cy="24" rx="15" ry="3.6" fill="#5a2a12"/><ellipse cx="30" cy="24" rx="13" ry="2.6" fill="#3b1a0a"/>
    <path d="M24 19c-3-3 3-5 0-9M31 19c-3-3 3-5 0-9M38 19c-3-3 3-5 0-9" fill="none" stroke="#aeb4bc" stroke-width="2" stroke-linecap="round" opacity=".8"/>
    <path d="M19 28h5v20a8 8 0 0 1-5-7z" fill="#fff" opacity=".22"/><ellipse cx="30" cy="55" rx="16" ry="2" fill="#000" opacity=".12"/></g>`,
  sdk: `<g filter="url(#mf-drop)"><path d="M23 16a3 3 0 0 1 3-3h12a3 3 0 0 1 3 3v5h-4v-4H27v4h-4z" fill="url(#mg-alu-dark)"/>
    <rect x="7" y="21" width="50" height="32" rx="4" fill="url(#mg-toolbox)"/>
    <rect x="7" y="31" width="50" height="4" fill="#7c1006" opacity=".55"/><rect x="27" y="29" width="10" height="8" rx="1.5" fill="url(#mg-alu)"/>
    <path d="M9 23h46v6C40 31 24 31 9 28z" fill="url(#mg-shine)" opacity=".45"/></g>`,
  avd: `<g filter="url(#mf-drop)"><rect x="17" y="5" width="30" height="54" rx="6" fill="#16181c"/>
    <rect x="17.5" y="5.5" width="29" height="53" rx="5.5" fill="none" stroke="#7d828a"/>
    <rect x="20" y="11" width="24" height="40" rx="1" fill="url(#mg-screen)"/>
    <g fill="#fff" opacity=".9"><rect x="23" y="15" width="5" height="5" rx="1.3"/><rect x="29.5" y="15" width="5" height="5" rx="1.3"/><rect x="36" y="15" width="5" height="5" rx="1.3"/>
    <rect x="23" y="22" width="5" height="5" rx="1.3"/><rect x="29.5" y="22" width="5" height="5" rx="1.3"/></g>
    <rect x="27" y="54" width="10" height="1.6" rx=".8" fill="#4a4e55"/><path d="M20 11h24v14C35 22 27 17 20 16z" fill="url(#mg-shine)" opacity=".4"/></g>`,
  python: `<g filter="url(#mf-drop)"><path d="M10 24l22-9 22 9-22 9z" fill="url(#mg-cardboard-top)"/>
    <path d="M10 24l22 9v22L10 46z" fill="url(#mg-cardboard)"/><path d="M54 24 32 33v22l22-9z" fill="#c5965a"/>
    <path d="M21 19.5l22 9v6l-4-1.6v-3z" fill="#f7ead2"/><path d="M14 31l6 2.5v5L14 36z" fill="#fff" opacity=".35"/>
    <path d="M32 33v22" stroke="#9b6c33" stroke-width=".8"/></g>`,
  root: `<g filter="url(#mf-drop)"><rect x="12" y="27" width="40" height="28" rx="5" fill="url(#mg-brass)"/>
    <path d="M20 27v-7a12 12 0 0 1 24 0v7" fill="none" stroke="url(#mg-alu)" stroke-width="6"/>
    <path d="M20 27v-7a12 12 0 0 1 24 0v7" fill="none" stroke="#7d8087" stroke-width="1" opacity=".5"/>
    <circle cx="32" cy="38" r="4" fill="#5a3d08"/><path d="M30.5 40h3l1 8h-5z" fill="#5a3d08"/>
    <path d="M13 29h38v7C38 38 26 37 13 34z" fill="url(#mg-shine)" opacity=".5"/></g>`,
  frida: `<g filter="url(#mf-drop)"><path d="M32 5l21 7v15c0 15-9 24-21 31C20 51 11 42 11 27V12z" fill="url(#mg-blue)"/>
    <path d="M32 5l21 7v15c0 15-9 24-21 31" fill="#0f4aa8" opacity=".25"/>
    <path d="M21 30h18m-5-6 6 6-6 6M43 39H25m5 6-6-6 6-6" fill="none" stroke="#fff" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/>
    <path d="M13 13l19-6 19 6v8C38 24 26 24 13 21z" fill="url(#mg-shine)" opacity=".55"/></g>`,
  vendor: `<g filter="url(#mf-drop)"><rect x="8" y="8" width="48" height="48" rx="11" fill="url(#mg-green)"/>
    <path d="M26 16v9m12-9v9M21 25h22v6a11 11 0 0 1-22 0zM32 42v8" fill="none" stroke="#fff" stroke-width="4" stroke-linecap="round" stroke-linejoin="round"/>
    <path d="M9 19c0-6 5-10 10-10h26c6 0 10 4 10 10v4C40 27 24 27 9 23z" fill="url(#mg-shine)" opacity=".6"/></g>`,
  jadx: `<g filter="url(#mf-drop)"><path d="M12 6h28l12 12v40H12z" fill="url(#mg-paper)" stroke="#b9bcc2"/>
    <path d="M40 6v12h12" fill="#dcdee2" stroke="#b9bcc2"/>
    <g stroke="#7f8fa6" stroke-width="2.2" stroke-linecap="round"><path d="M18 24h12M18 30h18M22 36h10M18 42h14"/></g>
    <circle cx="38" cy="40" r="9" fill="#d7ecff" fill-opacity=".55" stroke="url(#mg-alu-dark)" stroke-width="3.5"/>
    <path d="M44.5 46.5l8 8" stroke="#3b3e44" stroke-width="5" stroke-linecap="round"/></g>`,
  bt: `<g filter="url(#mf-drop)"><circle cx="32" cy="32" r="25" fill="url(#mg-disc)"/><circle cx="32" cy="32" r="24.5" fill="none" stroke="#8c8f94"/>
    <circle cx="32" cy="38" r="4" fill="#1f6fd6"/>
    <path d="M24 30a11 11 0 0 1 16 0M19 25a18 18 0 0 1 26 0" fill="none" stroke="#1f6fd6" stroke-width="3.4" stroke-linecap="round"/>
    <path d="M10 28a22 22 0 0 1 44 0C42 24 22 24 10 28z" fill="url(#mg-shine)" opacity=".7"/></g>`,
  // a party speaker tower: dark cabinet, tweeter and two woofers
  speaker: `<g filter="url(#mf-drop)"><rect x="15" y="4" width="34" height="56" rx="5" fill="#2b2e34"/><rect x="15.5" y="4.5" width="33" height="55" rx="4.5" fill="none" stroke="#5a5e65"/>
    <circle cx="32" cy="13" r="4" fill="#4a4e56" stroke="#1b1d21"/><circle cx="32" cy="13" r="1.6" fill="#8c8f94"/>
    <circle cx="32" cy="29" r="10" fill="#3b3f46" stroke="#1b1d21"/><circle cx="32" cy="29" r="6" fill="#25282d"/><circle cx="32" cy="29" r="2.4" fill="#5a5e65"/>
    <circle cx="32" cy="48" r="9" fill="#3b3f46" stroke="#1b1d21"/><circle cx="32" cy="48" r="5.4" fill="#25282d"/><circle cx="32" cy="48" r="2.2" fill="#5a5e65"/>
    <path d="M16 9c0-3 2-4.5 5-4.5h22c3 0 5 1.5 5 4.5v5C36 16 26 16 16 14z" fill="url(#mg-shine)" opacity=".35"/></g>`,
  speakerOn: `<g filter="url(#mf-drop)"><rect x="15" y="4" width="34" height="56" rx="5" fill="#2b2e34"/><rect x="15.5" y="4.5" width="33" height="55" rx="4.5" fill="none" stroke="#5a5e65"/>
    <circle cx="32" cy="13" r="4" fill="#4a4e56" stroke="#1b1d21"/><circle cx="32" cy="13" r="1.6" fill="#8c8f94"/>
    <circle cx="32" cy="29" r="11.5" fill="none" stroke="#ff4fd8" stroke-width="1.6" opacity=".9"/>
    <circle cx="32" cy="29" r="10" fill="#3b3f46" stroke="#1b1d21"/><circle cx="32" cy="29" r="6" fill="#25282d"/><circle cx="32" cy="29" r="2.4" fill="#5a5e65"/>
    <circle cx="32" cy="48" r="10.5" fill="none" stroke="#4fb3ff" stroke-width="1.6" opacity=".9"/>
    <circle cx="32" cy="48" r="9" fill="#3b3f46" stroke="#1b1d21"/><circle cx="32" cy="48" r="5.4" fill="#25282d"/><circle cx="32" cy="48" r="2.2" fill="#5a5e65"/>
    <path d="M16 9c0-3 2-4.5 5-4.5h22c3 0 5 1.5 5 4.5v5C36 16 26 16 16 14z" fill="url(#mg-shine)" opacity=".35"/></g>`,
  // the real phone: silver body, lit screen with radio waves
  phone: `<g filter="url(#mf-drop)"><rect x="15" y="4" width="30" height="56" rx="6" fill="url(#mg-alu)"/>
    <rect x="15.5" y="4.5" width="29" height="55" rx="5.5" fill="none" stroke="#8c8f94"/>
    <rect x="18" y="10" width="24" height="42" rx="1.5" fill="url(#mg-glass)"/>
    <circle cx="30" cy="38" r="3.2" fill="#4fb3ff"/>
    <path d="M24 33a8.5 8.5 0 0 1 12 0M20.5 29a13.5 13.5 0 0 1 19 0" fill="none" stroke="#4fb3ff" stroke-width="2.6" stroke-linecap="round"/>
    <rect x="25" y="55" width="10" height="1.8" rx=".9" fill="#7d8087"/>
    <path d="M47 18a10 10 0 0 1 0 14M51 14a16 16 0 0 1 0 22" fill="none" stroke="#1f6fd6" stroke-width="2.6" stroke-linecap="round"/>
    <path d="M18 10h24v12C34 19 25 15 18 14z" fill="url(#mg-shine)" opacity=".35"/></g>`,
  capture: `<g filter="url(#mf-drop)"><circle cx="32" cy="32" r="25" fill="url(#mg-alu)"/><circle cx="32" cy="32" r="24.5" fill="none" stroke="#8c8f94"/>
    <circle cx="32" cy="32" r="15" fill="url(#mg-rec)"/><ellipse cx="29" cy="25" rx="8" ry="4.5" fill="#fff" opacity=".45"/></g>`,
  report: `<g filter="url(#mf-drop)"><rect x="12" y="9" width="40" height="49" rx="3" fill="#a8743b"/>
    <rect x="15" y="14" width="34" height="41" rx="1" fill="url(#mg-paper)"/>
    <rect x="24" y="6" width="16" height="8" rx="2" fill="url(#mg-alu)" stroke="#7d8087"/>
    <g fill="none" stroke-width="2.6" stroke-linecap="round"><path d="M19 23l2.5 2.5 4-4.5M19 33l2.5 2.5 4-4.5M19 43l2.5 2.5 4-4.5" stroke="#2f8a1e"/>
    <path d="M30 24h14M30 34h14M30 44h10" stroke="#8a96a8"/></g></g>`,
};

function mavIcon(name, size = 48, extra = "") {
  const body = MAV_ICONS[name] || MAV_ICONS.app;
  return `<svg class="mav-ic" width="${size}" height="${size}" viewBox="0 0 64 64" aria-hidden="true" ${extra}>${body}</svg>`;
}

// gradients live once in the document
document.addEventListener("DOMContentLoaded", () => {
  const holder = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  holder.setAttribute("width", "0"); holder.setAttribute("height", "0");
  holder.setAttribute("style", "position:absolute"); holder.setAttribute("aria-hidden", "true");
  holder.innerHTML = `<defs>${MAV_DEFS}</defs>`;
  document.body.prepend(holder);
});
