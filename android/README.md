# KorIoT for Android

The same Home as the Windows app (devices, energy, automations, hubs, vendor accounts), in the same Mavericks skin, on the phone.

## How it's built

- **The core** is the Go hub plus the desktop's Home logic, compiled for `android/arm64` without cgo (`desktop/cmd/korphone`). It ships inside the APK as `libkorphone.so`, so Android unpacks it next to the app's libraries where it may run.
- **`KorService`** (a foreground service) starts the core on `127.0.0.1:8710` and restarts it if it stops. It holds a Wi-Fi multicast lock, because eWeLink and Tuya devices announce themselves by multicast and Android drops those packets otherwise. It passes Android's DNS servers to the core, since Android has no `/etc/resolv.conf`.
- **`MainActivity`** unlocks with the fingerprint, then shows the core's web interface (the files in `desktop/ui`) in a WebView. Wide screens show the desktop layout; under 760 px wide, the sidebar folds away.
- **`Identity`** keeps the phone's keys in the Android Keystore (StrongBox when the phone has it):
  - the **peer key** signs what the phone sends;
  - the **user key** needs the fingerprint for every signature.

  Both use the P-256 format and peer IDs of `core/identity`, so the Go side verifies them. The fingerprint itself never leaves the phone: it only unlocks the user key (see [docs/PEERS.md](../docs/PEERS.md) §3).
- **`window.KorAndroid`** is what the web interface can ask the phone for: `userName()`, `peerId()`, `peerKey()`, `userKey()`, and `signWithFinger(id, challenge)`. The last one answers in `window.korSigned(id, signature, error)`; it's used for "sign in the PC with your phone".

## Build

```bash
export ANDROID_HOME=/path/to/android-sdk   # platform 35, build-tools 35
VERSION=0.1.0 ./build.sh                   # → dist/KorIoT-0.1.0.apk
```

The release APK is signed with the debug key for now: install it by opening the file on the phone (allow installing from that source).

## What works in 0.1

- Fingerprint unlock and the greeting by name.
- Its own hub: add devices, sign in to eWeLink, Tuya devices with their local key, simulated devices, energy and automations, all running on the phone.
- **Hubs › pair with the Raspberry Pi's hub** (its pairing link): the phone then works through that hub and keeps a copy of its configuration. Pairing with the PC's hub comes with the next step, once the PC offers its hub on the home network.

## Next (see docs/PEERS.md)

- **The bus:** an MQTT broker inside the active hub, bridged to the free cloud relays; orders and results on it.
- **Lease and hand-over** between the PC and the phone; the PC exposing its hub on the LAN with a pairing QR.
- **Join by QR, grants and quotas** in the UI; "sign in with your phone" on the PC.
