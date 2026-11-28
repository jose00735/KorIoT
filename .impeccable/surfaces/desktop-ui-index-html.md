---
version: 1
slug: "desktop-ui-index-html"
primary_target: "desktop/ui/index.html"
related_targets: []
---

Scope: KorIoT desktop hub UI (desktop/ui) — the home dashboard, device views, energy views, widget gallery. Mode: Operate.

Audience/job: the owner at his desk checks what is on, what it costs, and flips scenes; household members see only their rooms. Daily, frequent, glanceable; evenings for scenes.

States that matter: device offline, outlet near its max on-time, high standby load, demo data (no devices paired yet), empty dashboard.

Constraints: user-pinned world = Mac OS X Mavericks (10.9). Skins are token files; nothing hard-codes colours outside the skin. Charts follow the dataviz method.

## Direction contract

THESIS: A home dashboard that feels like a 2013 Mac utility window — unified aluminium toolbar, a blue-grey source list of rooms, white content — instead of the category's dark neon card grid.

OWN-WORLD: Aluminium toolbar gradient (#e9e9e9→#d1d1d1) with 1px #a5a5a5 bottom rule; source-list sidebar #dde3ea with uppercase grey group headers and Aqua-blue selection gradient (#5d9cec→#3a76d0); white content panes with soft 1px #c8c8c8 borders and 4px radii; Lucida Grande/Lucida Sans Unicode 13px; push buttons with subtle top-light gradient; segmented controls; state colours only for meaning.

STORY: The owner opens the hub, sees live power and what is on, notices a warning (outlet over its on-time, standby waste), fixes it in one click, triggers a scene from the shelf.

FIRST VIEWPORT: Toolbar (segmented view switch, search, Edit Dashboard). Left source list: HOME (Overview, Energy, Automations), ROOMS (Living, Bedroom, Studio, Kitchen), DEVICES by type. Content: live "Power now" chart (wide), "Today's energy & cost", "On right now" device list with toggles, outlet timers. Bottom: the scene shelf.

FORM: Pinned by brief (Mavericks world); signature move = the scene shelf, a glass Dock-style shelf of scenes whose running-indicator light marks the active scene/automation. Position 1 of 1 (pinned). seed: none (unavailable)

FINISH: unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance
