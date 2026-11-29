# KorIoT

One open-source app to control every IoT gadget in the house (VTA+ (Tuya), Dairu RGB bulbs, Sonoff/eWeLink, a Samsung Bluetooth speaker, TVs and air conditioners), locally first.

New devices are learned, not hard-coded: the **lab** runs the vendor's Android app in an emulator, captures everything it sends (man-in-the-middle + Frida), lets you tag each action, and produces a **capture report**. That report becomes a declarative KorIoT plugin.

## Status

| Part | State |
|---|---|
| `desktop/`: **KorIoT** for Windows: one Mavericks-style window with **Home** (devices, energy, automations, hubs) and **Lab** | **ready** (0.6.0) |
| `core/`: the hub (Go): plugins, Tuya local driver 3.3/3.4/3.5, simulator, energy history, automations, API; `korhub` for the Raspberry Pi | **ready**; Tuya driver still to confirm on hardware |
| `plugins/`: **VTA+ smart outlet** (from a Lab capture), generic Tuya metering outlet and RGB+CCT bulb, simulated outlet and bulb | VTA+ outlet captured; to confirm on the device |
| Raspberry Pi Zero 2 W as the home hub: built, deployed and synced from the PC app | **ready**, to try on the Pi |
| `lab/`: emulator setup, mitmproxy recorder, Frida agent, BLE snoop parser, tagger, report builder (CLI) | **ready** |
| `docs/`: architecture and plugin format | current |
| Android hub, ESP32 nodes, cloud broker, Alexa, vendor-cloud routes | not started |

## Start here

Install **KorIoT** (see [`desktop/README.md`](desktop/README.md)).

- **Home**: Add a Simulated Outlet to try everything at once, or **Add Device** for a Tuya device with its local key. **Hubs › Set Up Raspberry Pi** moves the hub onto a Pi.
- **Lab**: **Set Up Everything**, then **Install Vendor App…** and **Capture** to learn a new vendor app.

Prefer the command line? [`lab/README.md`](lab/README.md) for the lab and [`core/README.md`](core/README.md) for the hub. For the lab:

```powershell
python lab\labctl.py start                 # emulator (Android 11, rooted, mitmproxy CA installed)
.\lab\start-session.ps1 -Name vta-bulb -Package com.smart.vta
# tag actions at http://127.0.0.1:8765 while using the app, then:
python lab\tools\build_report.py lab\captures\<date>-vta-bulb --app com.smart.vta
```

## Docs

- [Architecture](docs/ARCHITECTURE.md): core, hubs, nodes, broker, topic scheme
- [Plugin spec](docs/PLUGIN_SPEC.md): what a capture report turns into

Only use the lab with your own devices and accounts. Captures are git-ignored because they can contain account data and device keys.
