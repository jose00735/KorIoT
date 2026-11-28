# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

The designed surface this round is the Windows desktop hub (Go + WebView2 rendering an embedded HTML/CSS UI). The Android hub is native Kotlin/Jetpack Compose and consumes the same skin tokens; its screens follow the Android platform reference when they are designed.

## Stack

- Desktop (Windows): Go, WebView2 window, embedded HTML/CSS/JS UI, no CGO. Chosen by the user.
- Shared core: one Go module (drivers, plugin engine, automations, energy analytics, API), embedded in Android through gomobile. Chosen by the user.
- Android: Kotlin + Jetpack Compose shell around the Go core; Kotlin owns UI, BLE and Android services.
- ESP32 nodes: C++ on Arduino-ESP32 via PlatformIO (delegated: chosen for NimBLE and IRremoteESP8266).
- Cloud: Mosquitto on a free-tier VM (chosen by the user); Alexa bridge as a Go AWS Lambda (delegated).

## Users

- **Owner (Jose):** runs the house, installs devices, builds plugins from lab captures, watches energy and cost.
- **Household members:** family and tenants who get limited access, typically only the devices in their room. Confirmed by the user.

## Product Purpose

One app that controls every IoT gadget in the house regardless of brand (VTA+/Tuya, Dairu, Sonoff/eWeLink, a Samsung Bluetooth speaker, TVs and air conditioners), locally first, and that turns device data into useful insight (energy use, cost, standby waste). Success: the vendor apps are no longer needed day to day.

## Positioning

The product learns new devices from its own reverse-engineering lab: an emulated Android with the vendor app, man-in-the-middle capture and tagged actions produce a standard capture report, and Claude turns that report into a declarative KorIoT plugin. Devices in other locations are reached through cheap ESP32 nodes that relay radio and LAN traffic over a self-hosted broker.

## Operating Context

- Phone is the primary hub; the Windows PC is a paired hub that mirrors it and uses the bigger screen for dashboards.
- Devices speak Wi-Fi (Tuya local TCP 6668, eWeLink LAN), Bluetooth LE/Classic, IR (via ESP32), and vendor clouds.
- Lab work happens on the PC with Android Emulator (QEMU), mitmproxy and Frida; Bluetooth captures come from a real phone.

## Capabilities and Constraints

- Capability model: switch, brightness, colour, colour temperature, light effects, power meter, countdown, volume, EQ/bass, climate, IR remote.
- Automations: schedules, sunrise/sunset, maximum on-time for outlets, mandatory on windows, energy thresholds, light sequences, rooms and groups.
- Modular dashboards: widgets can be added, rearranged and retired.
- Skins are a standard token format shared by desktop and Android; the launch skin is Mac OS X Mavericks-like (user-pinned).
- Alexa control through a Smart Home skill.
- Undecided: exact device models; Tuya protocol version of each device (3.3 implemented, 3.4/3.5 pending); Samsung speaker model and its EQ protocol.

## Brand Commitments

- Name: KorIoT (sibling of the user's Korokmote, Korostatus, TeleCyborg apps).
- Launch skin must feel like Mac OS X Mavericks (10.9). User-pinned.
- Open source.

## Evidence on Hand

- No real device captures yet. All dashboard data shown before devices are paired comes from the built-in simulator and is labelled as demo data.
- VTA+ is confirmed to embed the Tuya (ThingClips) SDK: the user found `com.thingclips` in the APK.

## Product Principles

1. Local first: a device command never needs the internet when the device is on the same network.
2. Learn, don't hard-code: every new device enters through a capture report and a declarative plugin.
3. One core, many shells: phone, PC, nodes and Alexa all speak to the same Go core and topic scheme.
4. Data earns its pixels: a chart exists only if it answers a question the owner actually has (what costs money, what is left on, what changed).
5. Household-safe: every user sees and controls only what their role and room allow.
