# Plugin spec (v1)

A plugin teaches KorIoT a device family. It lives in `plugins/<plugin-id>/` and contains:

```
plugins/tuya-rgb-bulb/
  plugin.json        required: the manifest below
  README.md          what was learned, from which capture, open questions
  fixtures/          optional: captured frames/payloads used by tests (redacted)
```

Schema: [`schemas/plugin.schema.json`](../schemas/plugin.schema.json). Loader and validator: `core/plugin`.

## Manifest

```json
{
  "schema": "koriot.plugin/v1",
  "id": "tuya-rgb-bulb",
  "name": "RGB+CCT bulb (Tuya)",
  "version": "0.1.0",
  "vendors": ["VTA+", "Tuya Smart"],
  "driver": "tuya-local",
  "routes": { "local": "tuya-local", "ble": "tuya-ble", "cloud": "tuya-cloud" },
  "kind": "light",
  "match": { "tuya_category": ["dj"], "product_ids": [] },
  "capabilities": [
    { "type": "switch",     "bind": { "key": "20", "kind": "bool" } },
    { "type": "brightness", "bind": { "key": "22", "kind": "int", "raw_min": 10, "raw_max": 1000 } },
    { "type": "color_temp", "bind": { "key": "23", "kind": "int", "raw_min": 0, "raw_max": 1000, "kelvin_min": 2700, "kelvin_max": 6500 } },
    { "type": "color",      "bind": { "key": "24", "kind": "tuya_hsv_hex" },
      "requires": [ { "key": "21", "value": "colour" } ] },
    { "type": "light_effect", "bind": { "key": "25", "kind": "string" }, "native": true }
  ],
  "provenance": { "capture": "lab/captures/2026-11-28-vta-bulb", "confidence": "inferred" }
}
```

### Fields

| Field | Meaning |
|---|---|
| `schema` | Always `koriot.plugin/v1`. |
| `id` | Kebab-case, unique. Folder name must match. |
| `driver` | Primary driver family: `tuya-local`, `ewelink-lan`, `ble-gatt`, `mqtt`, `http`, `ir`, `sim`. |
| `routes` | Optional. Driver family per route (`local`, `ble`, `cloud`); see "Routes" below and ARCHITECTURE.md › Routes and remote access. Omitted means `{ "local": <driver> }`. |
| `kind` | UI hint: `light`, `outlet`, `meter`, `speaker`, `climate`, `tv`, `sensor`, `other`. |
| `match` | How discovery decides a device belongs to this plugin (driver-specific keys). |
| `capabilities[]` | Each binds one capability to raw driver values. |
| `capabilities[].bind` | Single-value binding: `key` (DP id, eWeLink param, GATT characteristic, topic) and `kind`. |
| `capabilities[].fields` | Multi-value binding (e.g. `power_meter`): field name → binding. |
| `capabilities[].requires` | Extra raw writes sent with this capability (e.g. switch Tuya work mode to `colour`). |
| `capabilities[].native` | The device implements this itself (e.g. built-in scenes); otherwise the hub emulates it. |
| `provenance.confidence` | `inferred` (from naming/defaults), `captured` (seen in a capture), `verified` (tested on hardware). |

### Binding kinds

| kind | Raw value | Capability value |
|---|---|---|
| `bool` | `true/false` | `on` |
| `int` | integer, scaled with `raw_min/raw_max` → 0–100, or `scale` (e.g. 0.1 W) | number |
| `string` | string | string; optional `map` `{ "capability": "raw" }` |
| `enum` | string/int | via `map` |
| `tuya_hsv_hex` | `HHHHSSSSVVVV` hex (h 0–360, s/v 0–1000) | `{h,s,v}` |
| `bytes_hex` | hex template with `{field}` slots (BLE writes) | per template |

### Routes

The capability bindings are shared by every route: Tuya sends the same DP ids over TCP 6668, BLE and the cloud API, and eWeLink the same `params` over LAN and cloud. A route only names the driver that carries them:

| Route | Tuya family | eWeLink family |
|---|---|---|
| `local` | `tuya-local` | `ewelink-lan` |
| `ble` | `tuya-ble` | — |
| `cloud` | `tuya-cloud` | `ewelink-cloud` |

Declare a route only when a capture shows it (`provenance` per route if they differ). Cloud drivers hold the per-vendor app constants (API host, app key, signing) in the hub's credential store, never in the plugin.

### BLE plugins

```json
{ "type": "volume", "bind": {
    "kind": "bytes_hex",
    "service": "0000fe9a-0000-1000-8000-00805f9b34fb",
    "key": "0000fe9b-0000-1000-8000-00805f9b34fb",
    "write": "aa01{level:u8}55",
    "notify": "aa81{level:u8}55" } }
```

`{name:u8}`, `{name:u16le}`, `{name:u16be}` slots are filled from the command; `notify` is matched on incoming notifications to update state.

## Rules for a new plugin (also what Claude follows)

1. Use an existing driver family whenever the capture shows a known protocol. A new driver is only for a genuinely new protocol.
2. Every binding states its `confidence`; anything only guessed stays `inferred` and goes into the README's open questions.
3. Never put secrets in a plugin (local keys, tokens, device keys, account ids). Those live in the hub's credential store, entered per device.
4. Add a test: `core/plugin` tests load every `plugins/*/plugin.json`; driver-level fixtures replay captured frames.
