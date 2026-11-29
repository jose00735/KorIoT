# KorIoT Lab design system (Mavericks skin)

World: Mac OS X Mavericks (10.9), user-pinned. Recreated from scratch in CSS/SVG; no Apple assets.

## Tokens
- Type: "Lucida Grande", "Lucida Sans Unicode", "Lucida Sans" 13px UI; 11px toolbar labels, tabs, status bar; Menlo/Monaco/Consolas for terminal and data.
- Window `#ececec`; unified toolbar gradient `#e9e9e9 → #d0d0d0`, rule `#9f9f9f`; content white.
- Sidebar `#e3e8ed`, headers 11px bold uppercase `#7a8590`; selection gradient `#64a3f4 → #2c6fd6`, white bold text.
- Lists: header gradient `#fbfbfb → #e2e2e2`, alternate rows `#f3f6fa`.
- Aqua push button: white gloss gradient, border `#a6a6a6`; default button blue gloss `#a9d3fd/#6eb4fa/#3a94f6`, dark text.
- Status: done `#2f8a1e`, running `#1b6fe0`, needs-you `#c27c0e`, failed `#d0281b`, idle `#9a9a9a`; always paired with an icon or badge.
- Focus: 3px `rgba(80,150,240,.65)` ring (the Aqua focus glow).

## Components
Menu bar · unified title/toolbar with working traffic lights · textured toolbar buttons and segmented controls · Finder tabs · source-list sidebar · Aqua buttons, popup buttons (blue arrow cap), text and search fields · lists · group boxes · sheets (all prompts and dialogs) · popover (stage details) · Aqua striped progress · Mail-style tokens (capture actions) · Dock (recipe stages) · Terminal window (Quake drop-down).

## Motion
Dock icon bounce while a stage runs; sheet slide from under the toolbar; terminal drop from the menu bar; hover magnify in the Dock. All disabled under prefers-reduced-motion.

## Icons
`ui/mavicons.js`: original 64×64 SVG icons (app, host, java, sdk, avd, python, root, frida, vendor, jadx, bt, capture, report) with shared gradients. Small UI glyphs are SVG symbols in `index.html`.
