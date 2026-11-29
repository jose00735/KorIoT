# KorIoT desktop

One Mavericks-style window with two sections, switched with **Home · Lab** at the left of the toolbar:

- **Home**: your devices, energy, automations and hubs. The KorIoT hub runs inside this app ("This PC"), or on a Raspberry Pi that this app sets up; the dashboards work the same either way.
- **Lab**: sets up the reverse-engineering lab, runs captures of vendor apps and builds the reports plugins are written from.

## Home

| Tab | What it shows |
|---|---|
| Devices | A tile per device, grouped by room: Time Machine-style ON/OFF switch, live power, timer. Click a tile for brightness, white, colour, timer, voltage and current, a 24-hour chart, name and room. Alerts from automations appear on top. |
| Energy | Whole home or one device over 24 hours, 7 or 30 days: kWh, cost at your tariff (COP by default), average, peak, a chart with a hover readout, and a per-device breakdown. |
| Automations | Schedules (on/off/toggle at a time, chosen days) and max on-time (turn off after N minutes; also written into the device's own countdown when it has one). |
| Hubs | Which hub controls the home, the Raspberry Pi setup, pairing with a hub set up by hand, and **Remote access** (own setup or vendor clouds). |

The toolbar adds **Add Device** (simulated outlet/bulb, or a Tuya device with its IP, device ID, local key and protocol 3.3/3.4/3.5), **Scan** (listens 8 s for Tuya devices on the Wi-Fi; Windows may ask once to allow KorIoT on private networks), **New Rule**, and the active hub. **Action › Home Settings…** sets the home's name, electricity price, currency and rooms.

### From a Lab capture to Home

When a capture contains the app's device list (with Frida on, it does for Tuya apps like VTA+), **Lab › Report** shows **Devices in this capture**: name, device ID, suggested type and key length, with **Add to Home**. The hub then finds each Tuya device's IP address and protocol version on the Wi-Fi from the device's own announcements (and again if the router gives it a new address). If a device was re-paired, the same table offers **Update Key**. Keys never go into `capture-report.md`.

### Raspberry Pi as the hub

**Hubs › Set Up Raspberry Pi** walks through four guided steps, with output in the Terminal:

1. **Prepare the Pi**: creates this PC's SSH key and shows how to write the SD card with Raspberry Pi Imager (Raspberry Pi OS Lite 64-bit; hostname, user, Wi-Fi and this key).
2. **Connect**: waits for the Pi to appear on the network and signs in with the key (Windows' built-in OpenSSH client).
3. **Install the hub**: copies `korhub` (bundled in this app, for 64-bit and ARMv6 Pis), installs it as a systemd service that starts at every boot.
4. **Pair & sync**: pairs with it, offers to send this PC's home (devices, keys, automations) and make the Pi the hub.

While the Pi leads, this PC's hub is on standby and mirrors the Pi's configuration every 30 seconds. If the Pi stops answering, the Devices tab offers **Use This PC Until It's Back**.

Data: the home lives in `%LOCALAPPDATA%\KorIoT\home` (config, energy history, SSH key); on the Pi in `/var/lib/koriot`.

# Lab

The Lab sets up the whole reverse-engineering lab, runs captures and shows reports. You press buttons; it does the downloading, configuring and commands.

## What it does

Everything lives in one window. The **Dock** along its bottom is the recipe, one icon per stage:

| # | Stage | What happens |
|---|---|---|
| 1 | Host check | Windows version, RAM, disk, CPU virtualization, Windows Hypervisor Platform (offers to enable it, with UAC) |
| 2 | Java | Researches and downloads the newest Eclipse Temurin 17 JRE (checksum verified) |
| 3 | Android SDK | Researches the newest command-line tools in Google's repository index, shows you Google's SDK terms, installs adb, the emulator and the Android 11 Google APIs image (uses the new Android CLI with `--no-metrics`, or `sdkmanager` on older tools) |
| 4 | Emulator | Creates the `koriot-lab` AVD (Android 11 Google APIs x86_64: it translates ARM, so ARM-only vendor apps install) and checks hardware acceleration |
| 5 | Python | Downloads uv, a private Python 3.12, and mitmproxy, Frida and Bumble; creates the mitmproxy CA |
| 6 | Boot & root | First boot, `adb root`, mitmproxy CA added to the trusted system certificates in memory (re-added at every boot; /system is never modified) |
| 7 | Frida & VPN | frida-server matching the Python Frida version; WireGuard app + a tunnel config pointing at mitmproxy |
| 8 | Vendor app | Pulls VTA+ (or any app) from your phone over USB, or takes uploaded APKs, and installs it |
| 9 | Phone* | Step-by-step, checked over USB: Developer options, USB debugging (with the “Allow” prompt), the Bluetooth HCI snoop log set to Enabled, Bluetooth restart |
| 10 | Decompiler* | jadx (with its own JRE) to read the vendor app |
| 11 | Capture | Emulator (mitmproxy in WireGuard mode + Frida), Phone (Bluetooth snoop log, pulled through a bug report at stop), or Both |
| 12 | Report | `capture-report.md/.json` with per-action differentials, including Bluetooth writes per characteristic |

\* optional. Dock badges: **!** means the stage needs you; **×** means it failed (click for the error and Retry). A light under an icon means done; a bouncing icon is running, with a progress bar when it downloads.

Press **`** (backquote) for the drop-down Terminal: every command and its full output, filterable per stage, plus a prompt that runs commands with the lab's `adb`, `emulator`, `python` and `uv` on PATH.

## Three kinds of capture

| Source | Where you do the actions | What is recorded |
|---|---|---|
| **Emulator** (Wi-Fi & cloud) | the vendor app in the emulator | all its network traffic through mitmproxy (WireGuard tunnel “koriot”), decrypted crypto calls via Frida |
| **Phone** (Bluetooth) | the vendor app on your real phone | every Bluetooth packet from the phone's HCI snoop log; pulled through a bug report when you stop (only the Bluetooth log is kept), with the phone's clock aligned to the PC |
| **Both** (pairing) | Bluetooth setup on the phone, the rest in the emulator (same account) | both of the above in one session and one report |

Nothing is installed system-wide. Tools live in `%LOCALAPPDATA%\KorIoT\lab`, captures in `Documents\KorIoT\captures`.

## Run / build

- Release: `KorIoT-Lab-<version>-windows.zip` contains the per-user installer (no admin needed). Needs the Microsoft Edge WebView2 Runtime (preinstalled on Windows 10/11).
- The window is frameless: the Mavericks traffic lights are its close, minimize and zoom buttons; drag it by the title bar or toolbar (double-click to zoom), resize from any edge. Windows snapping and the drop shadow still work.
- `--native-frame` (or the “KorIoT Lab (Windows frame)” shortcut) keeps the normal Windows title bar, as a fallback.
- `--browser` serves the UI on 127.0.0.1 and prints the URL instead of opening a window (development).
- Build on any OS: `desktop/build/build.sh` (Go 1.24+, NSIS `makensis`, `zip`; `rsrc` optional to refresh the icon resource).

```
desktop/
  main.go, window_*.go     frameless WebView2 window on Windows (browser elsewhere); traffic lights, drag and resize → real window controls
  internal/labapp/         the recipe engine: stages, research (latest download links), downloads, processes, VM, capture, report
  internal/web/            local API (token cookie, 127.0.0.1 only) + Server-Sent Events
  ui/                      the Mavericks skin: index.html, app.css, app.js, mavicons.js (original icons)
  build/                   icon, manifest, NSIS installer, build script
```

The lab's Python tools are embedded from `lab/` (module `github.com/jose00735/koriot/lab`) and extracted on start, so the app needs no repository checkout.

## The skin

Mac OS X Mavericks (10.9) recreated in CSS and original SVG. The reference was the look of Mavericks itself; no Apple artwork, icons or fonts ship with KorIoT. The UI asks for “Lucida Grande” and falls back to Lucida Sans Unicode, which Windows includes.
