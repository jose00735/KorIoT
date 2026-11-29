# KorIoT for Android

The same Home as the Windows app (devices, energy, automations, hubs, vendor accounts), in the same Mavericks skin, on the phone.

## How it's built

- **The core** is the Go hub plus the desktop's Home logic, compiled for `android/arm64` without cgo (`desktop/cmd/korphone`). It ships inside the APK as `libkorphone.so`, so Android unpacks it next to the app's libraries where it may run.
- **`KorService`** (a foreground service) starts the core on `127.0.0.1:8710` and restarts it if it stops. It holds a Wi-Fi multicast lock, because eWeLink and Tuya devices announce themselves by multicast and Android drops those packets otherwise. It passes Android's DNS servers to the core, since Android has no `/etc/resolv.conf`.
- **`MainActivity`** shows the core's web interface (the files in `desktop/ui`) in a WebView. Wide screens show the desktop layout; under 760 px wide, the sidebar folds away.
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

## What works in 0.4

- The greeting by name; the app opens with no fingerprint.
- Its own hub: add devices, sign in to eWeLink, Tuya devices with their local key, simulated devices, energy and automations, all running on the phone.
- **Hubs › Pair with your PC** (the PC's Let Phones Connect link): the phone works through the PC, keeps a copy of the home and stands in when the PC is off.
- **People** (owner's phone): invite by QR code, roles, permissions per device, hours and time limits, end sessions, the activity log. Opening People and saving changes asks for the fingerprint.
- **Bluetooth speakers** (Samsung Sound Tower MX-T50): the app opens the speaker's serial link for the core through a small bridge on 127.0.0.1 (`BtBridge`), because Android doesn't let a plain process open Bluetooth sockets. Needs the **Nearby devices** permission, asked at start; the speaker must already be paired with the phone.
- **Joining a home**: scan the invite with the camera or Hubs › Scan an Invite (`koriot://join` links open the app). The joined phone sees only the devices it was given.

## Next (see docs/PEERS.md)

- Phones away from home using the home's bus through the relays.
- Signed config patches; recovery; door locks behind the fingerprint.
