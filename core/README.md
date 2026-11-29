# KorIoT core

The hub, in Go with no third-party modules. The same code runs inside the PC app ("This PC"), as `korhub` on a Raspberry Pi, and later inside the Android app.

| Package | What it does |
|---|---|
| `model` | Capabilities, devices, commands, events: the vendor-neutral vocabulary |
| `plugin` | Loads `plugins/<id>/plugin.json` and maps capability commands to raw driver values and back |
| `driver` | Driver registry. `sim`: simulated outlet and bulb. `tuya`: Tuya local protocol 3.3, 3.4 and 3.5 (TCP 6668) and UDP discovery |
| `store` | The versioned home config (rooms, devices and keys, automations, settings) |
| `history` | Power readings at one-minute resolution, batched to disk, 90 days; kWh, peak and cost summaries |
| `automation` | Schedules and max on-time; max on-time is also written into the device's own countdown |
| `hub` | Wires it together: device connections, state, roles (leader / standby), alerts, events |
| `api` | HTTP JSON API + Server-Sent Events, token auth |
| `cmd/korhub` | The headless hub |

```sh
go test ./...                                     # unit + end-to-end tests (simulated devices, simulated Tuya device)
go run ./cmd/korhub -data ./data -addr :8737      # run a hub
go run ./cmd/korhub pair -data ./data             # print its pairing link
GOOS=linux GOARCH=arm64 go build ./cmd/korhub     # for a Raspberry Pi Zero 2 W (the PC app does this for you)
```

The Tuya driver is tested against a simulated device for all three protocol versions; it still needs confirming on real hardware (the VTA+ outlet is the first).
