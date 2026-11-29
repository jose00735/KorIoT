---
version: 1
slug: "desktop-ui-index-html"
primary_target: "desktop/ui/index.html"
related_targets: []
---

---
version: 1
slug: "desktop-ui-index-html"
primary_target: "desktop/ui/index.html"
related_targets: []
---

Scope: KorIoT Lab section (desktop/ui) — one window that sets up the emulator lab, runs captures and shows reports. Mode: Operate.

Audience/job: Jose (security engineer, ex-Fortinet support) at his Windows PC. He wants buttons, not commands: press "Set up everything", answer a few dialogs (terms, phone/APK choice), watch stages complete, then tag actions while using the vendor app, then build the report. Verbose output is one keystroke away in a drop-down terminal.

States that matter: stage pending/running(with progress)/waiting-for-you/failed(with error and retry)/done; VM off/booting/on; capture idle/recording with current tag; prompts (license, choice, pick list, APK upload); first launch (nothing installed); report missing/ready.

Constraints: user-pinned world = Mac OS X Mavericks (10.9), redirected by the user from an earlier VMware look; github.com/MoonPadUSer/macOSMavericksTheme used as visual reference only (Apple artwork is not shipped). Recipe stages on the bottom, Quake-style terminal toggled with backquote. This section later sits inside the full KorIoT app.

## Direction contract

THESIS: The lab is a 2013 Mac utility window on its own desktop: you power on a virtual phone, its setup marches across the Dock, and a Terminal drops down when you want the details.

OWN-WORLD: Mavericks: grey menu bar, unified aluminium title/toolbar with traffic lights and textured buttons, Finder tab bar, blue-grey source-list sidebar with uppercase headers and Aqua-blue selection gradient, Aqua push buttons (blue default), popup buttons with the blue arrow cap, sheets sliding from under the toolbar, glass 3D Dock with running lights and red badges, Terminal Pro window. Lucida Grande / Lucida Sans Unicode 13px. Original skeuomorphic icons (aluminium, glass, paper, brass).

STORY: open app → Home says what will happen → Set up everything → stages tick along the bottom, a dialog asks for the SDK terms, the VM boots and its screen appears in the preview → Vendor app dialog pulls VTA+ from the phone → Capture tab: click "power on" then do it in the emulator → Report tab shows the differentials.

FIRST VIEWPORT: menu bar (KorIoT glyph, app name, menus, VM status item, clock), window with traffic lights + toolbar (Power segmented, Set Up, Cancel, Capture·Report, Terminal, Search), Finder tabs, sidebar (DEVICES/CAPTURES/LAB), koriot-lab summary page, status bar; below the window the Dock of 12 stage icons.

FORM: Pinned by brief (Mavericks world); signature move = the recipe Dock, stage icons on a glass shelf that bounce while running, show download progress on the icon, light up when done, and carry a badge when they need you or failed. Position 1 of 1 (pinned). seed: none (unavailable)

FINISH: unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance
