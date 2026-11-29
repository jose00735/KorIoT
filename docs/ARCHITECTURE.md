# KorIoT architecture

KorIoT is one Go core wrapped by several shells. Every shell (phone, PC, ESP32 node, Alexa) talks to the same core API and the same MQTT topic scheme, so a device learned once works everywhere.

```mermaid
flowchart LR
  subgraph Lab["Reverse-engineering lab (PC)"]
    EMU["Android Emulator (QEMU)<br/>vendor app: VTA+, Dairu, eWeLink"] --> MITM["mitmproxy + tagger addon"]
    EMU --> FRIDA["Frida: unpinning + crypto hooks"]
    PHONE_REAL["Real phone: HCI snoop (BLE)"] --> REPORT
    MITM --> REPORT["capture-report.json / .md"]
    FRIDA --> REPORT
  end
  REPORT -->|"Claude + koriot-plugin skill"| PLUGIN["plugins/&lt;id&gt;/plugin.json<br/>(+ driver code when new protocol)"]

  subgraph Phone["Android hub (Kotlin + Go core)"]
    CORE1["Go core: drivers, plugins,<br/>automations, energy, API"]
    BLE["Kotlin BLE transport"] --> CORE1
  end
  subgraph PC["Windows hub (Go + WebView2)"]
    CORE2["Go core (follower)"]
    UI["Dashboards, Mavericks skin"] --> CORE2
  end
  PLUGIN --> CORE1 & CORE2
  CORE1 <-->|"LAN: Tuya 6668, eWeLink 8081"| DEV["Wi-Fi devices"]
  CORE1 <--> BROKER["Mosquitto (free-tier VM)"]
  CORE2 <--> BROKER
  NODE["ESP32 nodes<br/>BLE proxy, IR, LAN relay"] <--> BROKER
  NODE <--> REMOTE["Devices at other sites"]
  ALEXA["Alexa Smart Home skill"] --> LAMBDA["Go Lambda"] <--> BROKER
  CORE1 <-.->|"pairing + state sync"| CORE2
```

## Components

| Path | What it is | Language |
|---|---|---|
| `core/` | Capability model, plugin engine, protocol drivers, automations, light effects, energy analytics, hub, HTTP/SSE API, minimal MQTT client, gomobile facade | Go (no third-party deps) |
| `desktop/` | Windows hub: WebView2 window around the core's API; dashboards and skins | Go + HTML/CSS/JS |
| `android/` | Phone hub: foreground service running the core, BLE transport, Compose UI, skin loader | Kotlin |
| `firmware/esp32-node/` | Remote node: BLE GATT proxy, IR blaster/learner, TCP relay for LAN devices at other sites | C++ (Arduino-ESP32, PlatformIO) |
| `cloud/broker/` | Mosquitto config, ACLs, private CA, VM bootstrap | shell/conf |
| `alexa/` | Alexa Smart Home v3 directive handler that forwards to the hub over MQTT | Go (Lambda) |
| `lab/` | Emulator setup, CA install, Frida agent, tagging mitmproxy addon, BLE snoop parser, report builder | Python, JS, shell |
| `plugins/` | Declarative device plugins (JSON), one folder per device family | JSON |
| `skins/` | Skin token files shared by desktop and Android | JSON |
| `schemas/` | JSON Schemas for plugin, skin and capture report | JSON |

## The core

```
core/
  model/       capabilities, devices, commands, events
  plugin/      plugin.json loading, validation, capability <-> raw-value mapping
  driver/      Driver/Conn interfaces + registry
    tuya/      Tuya local protocol (v3.3 implemented; 3.4/3.5 next), UDP discovery
    ewelink/   Sonoff LAN (DIY REST + encrypted LAN mode)
    ble/       BLE transport interface (host-implemented: Kotlin on Android)
    sim/       simulator devices for demos and tests
  automation/  rules: schedules, sun events, max on-time, on-windows, thresholds
  lighting/    effects: sequences, breathe, candle, sunrise, circadian, Velvet
  energy/      samples, daily kWh and cost, standby load, anomalies, projections
  mqtt/        minimal MQTT 3.1.1 client (TLS, QoS 0/1, LWT, retained)
  hub/         wires everything; roles/rooms ACL; leader/follower
  api/         REST + Server-Sent Events, token auth
  mobile/      gomobile-friendly facade (strings in, strings out)
  cmd/korhub/  headless hub binary (Linux/Windows/Raspberry Pi)
```

**Why no third-party Go modules:** the core is embedded in Android through gomobile and in small binaries. A dependency-free core builds anywhere, keeps the AAR small and avoids supply-chain risk. The MQTT client implements only what KorIoT uses.

### Capability model

A device is a set of capabilities. UI widgets, automations and Alexa only ever see capabilities, never vendor data points.

| Capability | State fields | Commands |
|---|---|---|
| `switch` | `on` | `set{on}`, `toggle` |
| `brightness` | `level` 0–100 | `set{level}` |
| `color` | `h` 0–360, `s` 0–100, `v` 0–100 | `set{h,s,v}` |
| `color_temp` | `kelvin` | `set{kelvin}` |
| `light_effect` | `effect` | `start{effect,params}`, `stop` |
| `power_meter` | `watts`, `volts`, `amps`, `energy_kwh` | — |
| `countdown` | `seconds` | `set{seconds}` |
| `volume` | `level` 0–100, `muted` | `set{level}`, `mute{muted}` |
| `equalizer` | `preset`, `bass` | `set{preset}`, `set_bass{bass}` |
| `climate` | `mode`, `target_c`, `fan`, `current_c` | `set{...}` |
| `ir_remote` | — | `send{code}`, `learn{}` |

### Plugins

A plugin is declarative: it binds capabilities to raw values of a **driver family** (`tuya-local`, `ewelink-lan`, `ble-gatt`, `mqtt`, `http`, `ir`). Most new devices are just a new `plugin.json` (for example a Tuya bulb whose colour lives on DP 24). A device that speaks a protocol no driver knows needs a new driver in `core/driver/`, written once in Go and therefore available on phone and PC. See [PLUGIN_SPEC.md](PLUGIN_SPEC.md).

Plugins are hot-installable: the hub watches its `plugins/` folder and the UI can import a plugin file. A future option is WASM driver plugins (wazero on Go), so new protocols could ship without a core release.

### Phone ↔ PC pairing

- The phone hub is the **leader**: it runs automations and owns the event log. The PC is a **follower**: it mirrors state, shows dashboards, and can command devices directly when on the same LAN.
- Pairing: the phone shows a QR code with `koriot://pair?hub=<id>&addr=<ip:port>&secret=<32 bytes>`. The PC scans it (or pastes it) and both derive an API token from the secret. On the LAN they find each other with mDNS `_koriot._tcp`; away from home they meet on the broker.
- Failover: if the leader's heartbeat is missing for 2 minutes, the follower takes over automations until the leader returns, so the house does not stop when the phone's battery dies.

### Routes and remote access

Every device can be reached by up to three **routes**, declared by its plugin (see [PLUGIN_SPEC.md](PLUGIN_SPEC.md)):

| Route | Example | Needs |
|---|---|---|
| `local` | Tuya TCP 6668, eWeLink LAN, MQTT on reflashed firmware | same network as the device (or an ESP32 node's TCP relay) |
| `ble` | Tuya BLE, GATT speakers | a Bluetooth radio near the device (PC, phone or ESP32 node) |
| `cloud` | the vendor's own API, as captured from its app (Tuya mobile API, eWeLink API) | internet and the vendor account |

The vendor cloud is always used for **setup**: signing in to the vendor account, the device list, and the keys (again after a re-pair). For **control and readings** the route order depends on where the command starts:

- **At home** (the hub or the phone is on the device's network): `local` → `ble` → `cloud`. Fixed; not a setting.
- **Away from home**: **Settings › Remote access** chooses:
  - **Own setup** (default, recommended): phone → your broker → the hub at home → the device on a local route. Vendor accounts and keys stay on the hub; the phone only holds its KorIoT token.
  - **Vendor clouds**: the phone sends the command to each brand's cloud, as the original app does. Works with no hub running at home, but each vendor account is signed in on the phone too, and it depends on the captured cloud conversation still being accepted.
  - **Fall back to vendor clouds when my hub is offline** (toggle, available with Own setup, off by default): when the hub's heartbeat is missing, commands for devices whose plugin has a `cloud` route go through the vendor cloud; devices without one show as unreachable.

The current route is shown on each device tile (home, hub, cloud), so a slow command is never a mystery. History graphs always come from the hub's own recordings; the `cloud` route may also import the vendor's history once, to cover the time before KorIoT.

### Users and rooms

Roles: `owner` (everything), `member` (assigned rooms, can run scenes), `guest` (assigned rooms, switch only). Every API call and every MQTT command is checked against the caller's role and the device's room. Tenants get `member` on their room only.

## MQTT topic scheme

```
koriot/<home>/hub/<hubId>/status          retained, LWT "offline"
koriot/<home>/dev/<deviceId>/state        retained JSON capability state
koriot/<home>/dev/<deviceId>/cmd          JSON command (from Alexa, follower, nodes)
koriot/<home>/node/<nodeId>/status        retained, LWT
koriot/<home>/node/<nodeId>/ble/adv       BLE advertisements seen
koriot/<home>/node/<nodeId>/ble/req       GATT connect/write/read/subscribe
koriot/<home>/node/<nodeId>/ble/resp      results and notifications
koriot/<home>/node/<nodeId>/ir/send       IR code to transmit
koriot/<home>/node/<nodeId>/ir/learned    IR code captured by the receiver
koriot/<home>/node/<nodeId>/tcp/req       LAN relay: open/write/close to ip:port
koriot/<home>/node/<nodeId>/tcp/resp      LAN relay: bytes back (base64)
koriot/<home>/alexa/req                   directive from the Lambda (with corr id)
koriot/<home>/alexa/resp/<corrId>         hub's answer
```

### ESP32 nodes are dumb radios on purpose

The node never holds device keys or protocol logic. It relays BLE, IR and TCP bytes, so a Tuya plug in another house is controlled by the hub's own Tuya driver, tunnelled through the node's TCP relay. New protocols therefore never need a firmware update.

## Cloud, cheapest possible

- **Broker:** Mosquitto on an always-free VM (Oracle Cloud Always Free or Google Cloud e2-micro; check the provider's current free-tier terms before creating it). Mosquitto idles at a few MB of RAM.
- **TLS without a domain:** `cloud/broker/make-ca.sh` creates a private CA; clients pin it. A DuckDNS name plus Let's Encrypt is optional.
- **Alexa:** Smart Home skills must use an AWS Lambda endpoint; the Go Lambda stays inside the AWS free tier at household volumes. Account linking uses Login with Amazon.
- **Cost target:** $0/month.

## Data and analytics

Energy samples are stored per device (1-minute resolution, 30 days, then hourly roll-ups). Insights computed by `core/energy`:

- daily and monthly kWh and cost (tariff in COP/kWh is a setting);
- **standby load**: the nightly minimum power of each device, priced per month ("the TV costs $X a month while off");
- **anomaly**: this hour vs the median of the same hour over the last 7 days;
- **projection**: month-to-date extrapolated to the bill;
- **left on**: outlets on longer than their max on-time.

## Skins

A skin is `skins/<id>/skin.json` (schema in `schemas/skin.schema.json`): colour, type, radius, shadow and gradient tokens plus a few component tokens (toolbar, sidebar, shelf). The desktop maps tokens to CSS custom properties; Android maps the same file to a Compose theme. Launch skins: `mavericks` and `mavericks-graphite`.
