# KorIoT

One open-source app to control every IoT gadget in the house (VTA+/Tuya, Dairu, Sonoff/eWeLink, a Samsung Bluetooth speaker, TVs and air conditioners), locally first.

New devices are learned, not hard-coded: the **lab** runs the vendor's Android app in an emulator, captures everything it sends (man-in-the-middle + Frida), lets you tag each action, and produces a **capture report**. That report becomes a declarative KorIoT plugin.

## Status

| Part | State |
|---|---|
| `lab/`: emulator setup, mitmproxy recorder, Frida agent, BLE snoop parser, tagger, report builder | **ready** |
| `docs/`: architecture and plugin format | plan |
| Go core, Windows hub (Mavericks skin), Android hub, ESP32 nodes, cloud broker, Alexa | not started |

## Start here

[`lab/README.md`](lab/README.md): one-time setup, then:

```powershell
python lab\labctl.py start                 # emulator (Android 13, rooted, mitmproxy CA installed)
.\lab\start-session.ps1 -Name vta-bulb -Package com.smart.vta
# tag actions at http://127.0.0.1:8765 while using the app, then:
python lab\tools\build_report.py lab\captures\<date>-vta-bulb --app com.smart.vta
```

## Docs

- [Architecture](docs/ARCHITECTURE.md): core, hubs, nodes, broker, topic scheme
- [Plugin spec](docs/PLUGIN_SPEC.md): what a capture report turns into

Only use the lab with your own devices and accounts. Captures are git-ignored because they can contain account data and device keys.
