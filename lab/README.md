# KorIoT lab: learn a device from its vendor app

The lab turns "what does the VTA+/Dairu/eWeLink app send when I tap this?" into a **capture report** that Claude turns into a KorIoT plugin.

```
vendor app in emulator ──TLS──> mitmproxy (WireGuard mode) ──> flows.jsonl
        │ Frida agent: unpinning + Cipher/Mac/SecretKeySpec logs ──> frida.jsonl
real phone (Bluetooth only) ── HCI snoop log ──> btsnoop.py ──> ble.jsonl
you, clicking the tagger checklist ──> tags.jsonl
                     build_report.py ──> capture-report.json + capture-report.md ──> Claude
```

Only test with your own devices and your own accounts.

**Easiest way:** the KorIoT Lab app (`desktop/`) runs every step below for you with buttons, downloads all dependencies itself, and shows the verbose output in a drop-down terminal. This page is the manual, command-line route.

## One-time setup (Windows)

1. Install **Android Studio** (for the SDK + emulator; the emulator is QEMU underneath), **Python 3.11+**, **Node 20+** and **jadx-gui**. Set `ANDROID_HOME` (usually `%LOCALAPPDATA%\Android\Sdk`).
2. `pip install -r lab/requirements.txt`
3. Run `mitmdump` once and quit (Ctrl+C), so it creates `~/.mitmproxy` and its CA.
4. Build the Frida agent: `cd lab/frida/agent && npm install && npm run build`
5. Create and prepare the emulator:
   ```powershell
   python lab/labctl.py avd-create     # Android 11, Google APIs (rootable, no Play Store)
   python lab/labctl.py start          # keep this terminal open
   python lab/labctl.py prepare        # root + mitmproxy CA as a *system* certificate
   python lab/labctl.py frida-server
   ```
6. Install the vendor apps. Google APIs images have no Play Store, so copy the APKs from your phone: `python lab/labctl.py --serial <phone> pull-apk com.smart.vta`, then `python lab/labctl.py install lab/captures/apks/com.smart.vta/*.apk`.
7. Install the **WireGuard** Android app in the emulator, so *all* traffic (HTTPS, MQTT, raw TCP/UDP) goes through mitmproxy, not just HTTP.

Why Android 11: vendor IoT apps usually ship only ARM (arm64) native code. Google's Android 11 Google APIs x86_64 image translates ARM code, so those apps install and run; the newer x86 images used here do not (installing fails with INSTALL_FAILED_NO_MATCHING_ABIS). Android 11 also still lets the mitmproxy CA be installed as a system certificate (Android 14+ moved CAs into an APEX module). Java hooks work under translation; native (`.so`) hooks may not. When the app's crypto is native (`--native` lists candidates), repeat that capture on a rooted arm64 phone.

## A capture session

Quickest on Windows (opens the tagger, mitmproxy and Frida in three windows):

```powershell
.\lab\start-session.ps1 -Name vta-bulb -Package com.smart.vta
```

Or by hand:

```powershell
python lab/labctl.py session vta-bulb          # prints these commands with the right folder
python lab/tools/tagger.py --session lab/captures/2026-11-28-vta-bulb
mitmdump --mode wireguard -s lab/mitm/koriot_recorder.py --set koriot_session=lab/captures/2026-11-28-vta-bulb
python lab/frida/run_frida.py --package com.smart.vta --session lab/captures/2026-11-28-vta-bulb
```

1. Scan the WireGuard QR that `mitmdump` prints, using the emulator's WireGuard app, and switch the tunnel on.
2. Open http://127.0.0.1:8765, choose the device kind and type a device label (`vta-bulb-living`).
3. Before each action in the vendor app, click it in the checklist: *power on*, then do it; *power off*, then do it; and so on. **One change at a time**, wait about 3 seconds between actions. Use *Stop (idle)* when you pause.
4. Do the `account` checklist once per app (login, device list). The device list response usually carries each device's id, product id, category and (for Tuya) the `localKey`.
5. Build the report:
   ```powershell
   python lab/tools/build_report.py lab/captures/2026-11-28-vta-bulb --app com.smart.vta
   ```

### Bluetooth devices (Samsung speaker, BLE bulbs, Bluetooth pairing)

In the KorIoT Lab app: run **Set Up Phone…** once, then choose **Phone** (or **Both**, for pairing) as the capture source. The steps below are the manual route.

#### Option A: Bluetooth inside the emulator, using a PC radio

The stock emulator has no access to real Bluetooth, but Google's **Bumble** can bridge it to a physical USB Bluetooth controller (emulator 33.1.4+). The vendor app then pairs and talks to the speaker from inside the emulator, so mitmproxy, Frida and the Bluetooth log all land in the same session.

1. **Pick the controller.** Bumble drives the controller directly through the WinUSB driver, which takes it away from Windows' own Bluetooth. Use a cheap **USB dongle** for this, not the PC's built-in Bluetooth, so Windows keeps its radio. Dongles that need no vendor driver work best (Broadcom BCM20702, e.g. ASUS USB-BT400, or Realtek RTL8761B; Bumble can load Realtek and Intel firmware).
2. Run **Zadig**, Options → List all devices, select the dongle, choose **WinUSB**, Replace Driver. To undo: Device Manager → the device → Uninstall device (tick "delete the driver"), then re-plug.
3. `python lab/labctl.py bt-probe` should now list the dongle.
4. Start the bridge, then the emulator wired to it:
   ```powershell
   python lab/labctl.py bt-bridge --session lab/captures/2026-11-28-samsung-speaker
   python lab/labctl.py start --bt
   ```
   Or add `-Bluetooth` to `start-session.ps1`, which opens the bridge in a fourth window. If Bluetooth was already on in the emulator, toggle it off and on.
5. The bridge writes every HCI packet to `bridge-*.log` in the session, with PC timestamps. Parse it with `python lab/ble/btsnoop.py <session>/bridge-1.log --session <session>` (use whichever `bridge-*.log` is the larger), then build the report as usual.

Caveats from Bumble: this is an advanced, partly unofficial emulator feature; Android needs a dual-mode (Classic + LE) controller; audio over SCO/LE Audio usually does not work through dongles. Control traffic (GATT, SPP, AVRCP volume) is what we need, and that works.

#### Option B: a real phone

If the bridge gives trouble, capture on a real phone instead:

1. On the phone: Developer options → **Enable Bluetooth HCI snoop log**, toggle Bluetooth off/on.
2. Run the tagger on the PC (same session folder) and click actions while you use the vendor app on the phone.
3. `python lab/labctl.py --serial <phone> btsnoop lab/captures/2026-11-28-samsung-speaker`. This pulls the log (root, or via bugreport), measures the phone↔PC clock offset and writes `ble.jsonl`.
4. Build the report as above. ATT writes/notifications, RFCOMM (SPP) payloads and AVRCP frames appear per tag.

### Finding hook targets

- `python lab/frida/run_frida.py --package com.smart.vta --session <s> --classes thingclips`: lists Tuya SDK classes.
- `--native`: lists crypto-looking exports in the app's own `.so` files.
- Open the APK in **jadx-gui** and search for the strings you see in the report (endpoint paths, JSON keys).

## Give it to Claude

Commit nothing from `lab/captures/` (it is git-ignored). Attach `capture-report.md` (and the `.json` if it is small) to Claude and ask for a plugin. The **Differentials** table is the part that matters: each row is a payload key whose value changed between your tagged actions (for example `dps.20: power on=true / power off=false`), which is exactly what a plugin binding is written from. The plugin format is described in [docs/PLUGIN_SPEC.md](../docs/PLUGIN_SPEC.md).

Reports are redacted by default: tokens, passwords and keys become stable hashes like `<redacted:1a2b3c4d>`. Keys the hub needs (a Tuya `localKey`, an eWeLink `devicekey`) go into the hub's credential screen, never into the repo. `--no-redact` exists only for your local eyes.

## Known protocol families (already in the core)

| Brand | What the lab usually shows | KorIoT driver |
|---|---|---|
| VTA+ (Tuya/ThingClips SDK) | HTTPS `/api.json` calls with `a=thing.m.device.*`, MQTT to `m*.tuyaus.com`, LAN TCP 6668 frames `000055aa`/`00006699` | `tuya-local` |
| Dairu | Often Tuya-based too. Check the APK for `com.thingclips` / `com.tuya` | `tuya-local` if so |
| Sonoff (eWeLink) | `*.coolkit.cc` HTTPS/WebSocket, LAN `_ewelink._tcp` + `POST :8081/zeroconf/*` | `ewelink-lan` |
| Samsung BT speaker | AVRCP for volume/media (OS-level), vendor GATT or SPP for EQ/bass | `ble-gatt` (to be captured) |
