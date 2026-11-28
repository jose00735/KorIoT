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

## One-time setup (Windows)

1. Install **Android Studio** (for the SDK + emulator; the emulator is QEMU underneath), **Python 3.11+**, **Node 20+** and **jadx-gui**. Set `ANDROID_HOME` (usually `%LOCALAPPDATA%\Android\Sdk`).
2. `pip install -r lab/requirements.txt`
3. Run `mitmdump` once and quit (Ctrl+C), so it creates `~/.mitmproxy` and its CA.
4. Build the Frida agent: `cd lab/frida/agent && npm install && npm run build`
5. Create and prepare the emulator:
   ```powershell
   python lab/labctl.py avd-create     # Android 13, Google APIs (rootable, no Play Store)
   python lab/labctl.py start          # keep this terminal open
   python lab/labctl.py prepare        # root + mitmproxy CA as a *system* certificate
   python lab/labctl.py frida-server
   ```
6. Install the vendor apps. Google APIs images have no Play Store, so copy the APKs from your phone: `python lab/labctl.py --serial <phone> pull-apk com.smart.vta`, then `python lab/labctl.py install lab/captures/apks/com.smart.vta/*.apk`.
7. Install the **WireGuard** Android app in the emulator, so *all* traffic (HTTPS, MQTT, raw TCP/UDP) goes through mitmproxy, not just HTTP.

Why Android 13: from Android 14 the system CAs live in an APEX module and cannot be replaced by remounting `/system`. The x86_64 image runs ARM-only apps through binary translation. Java hooks work there; native (`.so`) hooks may not. When the app's crypto is native (`--native` lists candidates), repeat that capture on a rooted arm64 phone.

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

### Bluetooth devices (Samsung speaker, BLE bulbs)

The emulator cannot reach physical Bluetooth radios, so capture these on a real phone:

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
