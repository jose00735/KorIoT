#!/usr/bin/env python3
"""labctl — set up and drive the KorIoT reverse-engineering lab.

Cross-platform (Windows PowerShell, Linux, macOS). Needs the Android SDK
(cmdline-tools, platform-tools, emulator) with ANDROID_HOME set, plus
`pip install -r lab/requirements.txt`.

  python lab/labctl.py avd-create              # Android 13 Google APIs x86_64 image (rootable)
  python lab/labctl.py start                   # boot the emulator with a writable /system
  python lab/labctl.py prepare                 # adb root, disable verity, install mitmproxy CA as system CA
  python lab/labctl.py frida-server            # download the matching frida-server and run it
  python lab/labctl.py install app.apk [...]   # install APK / split APKs
  python lab/labctl.py session NAME            # create lab/captures/<date>-NAME and print the commands to run
  python lab/labctl.py pull-apk PACKAGE        # from a real phone: pull the APK(s) for jadx
  python lab/labctl.py btsnoop SESSION         # pull btsnoop_hci.log (phone or emulator) + clock offset, parse it

Bluetooth inside the emulator (PC radio bridged with Google's Bumble):
  python lab/labctl.py bt-probe                # list USB Bluetooth controllers Bumble can open
  python lab/labctl.py bt-bridge --session S   # bridge emulator <-> USB controller, log HCI to S/bridge-*.log
  python lab/labctl.py start --bt              # boot the emulator wired to the bridge
"""
from __future__ import annotations

import argparse
import hashlib
import lzma
import os
import shutil
import subprocess
import sys
import time
import urllib.request
from datetime import date
from pathlib import Path

LAB = Path(__file__).resolve().parent
AVD = "koriot-lab"
IMAGE = "system-images;android-33;google_apis;x86_64"


def sdk_tool(*parts: str) -> str:
    home = os.environ.get("ANDROID_HOME") or os.environ.get("ANDROID_SDK_ROOT")
    exe = ".exe" if os.name == "nt" else ""
    bat = ".bat" if os.name == "nt" else ""
    if home:
        for cand in (Path(home, *parts[:-1], parts[-1] + exe), Path(home, *parts[:-1], parts[-1] + bat)):
            if cand.exists():
                return str(cand)
    found = shutil.which(parts[-1])
    if not found:
        sys.exit(f"cannot find {parts[-1]}: set ANDROID_HOME to your Android SDK")
    return found


def adb(*args: str, serial: str | None = None, check: bool = True, capture: bool = True) -> str:
    cmd = [sdk_tool("platform-tools", "adb")] + (["-s", serial] if serial else []) + list(args)
    res = subprocess.run(cmd, capture_output=capture, text=True)
    if check and res.returncode != 0:
        sys.exit(f"adb {' '.join(args)} failed: {res.stderr or res.stdout}")
    return (res.stdout or "").strip()


def wait_boot(serial: str | None) -> None:
    adb("wait-for-device", serial=serial)
    for _ in range(120):
        if adb("shell", "getprop", "sys.boot_completed", serial=serial, check=False) == "1":
            return
        time.sleep(2)
    sys.exit("device did not finish booting")


def cmd_avd_create(_a) -> None:
    sdkm = sdk_tool("cmdline-tools", "latest", "bin", "sdkmanager")
    avdm = sdk_tool("cmdline-tools", "latest", "bin", "avdmanager")
    subprocess.run([sdkm, "platform-tools", "emulator", IMAGE], check=True)
    subprocess.run([avdm, "create", "avd", "-n", AVD, "-k", IMAGE, "-d", "pixel_6", "--force"],
                   input="no\n", text=True, check=True)
    print(f"AVD '{AVD}' ready. Next: python lab/labctl.py start")


def cmd_start(a) -> None:
    emu = sdk_tool("emulator", "emulator")
    args = [emu, "-avd", AVD, "-writable-system", "-no-snapshot-load", "-netdelay", "none", "-netspeed", "full"]
    if a.proxy:
        args += ["-http-proxy", a.proxy]
    if a.bt:
        args += ["-packet-streamer-endpoint", f"localhost:{a.bt_port}"]
    print(" ".join(args))
    subprocess.Popen(args)
    wait_boot(None)
    print("emulator booted")


def mitm_ca() -> Path:
    for name in ("mitmproxy-ca-cert.pem", "mitmproxy-ca-cert.cer"):
        p = Path.home() / ".mitmproxy" / name
        if p.exists():
            return p
    sys.exit("mitmproxy CA not found: run `mitmdump` once so it creates ~/.mitmproxy")


def subject_hash_old(pem: bytes) -> str:
    from cryptography import x509  # shipped with mitmproxy

    cert = x509.load_pem_x509_certificate(pem)
    digest = hashlib.md5(cert.subject.public_bytes()).digest()
    return f"{int.from_bytes(digest[:4], 'little'):08x}"


def cmd_prepare(a) -> None:
    s = a.serial
    adb("root", serial=s)
    time.sleep(2)
    out = adb("disable-verity", serial=s, check=False)
    if "reboot" in out.lower():
        print("verity disabled, rebooting once…")
        adb("reboot", serial=s)
        wait_boot(s)
        adb("root", serial=s)
        time.sleep(2)
    adb("remount", serial=s)
    pem = mitm_ca().read_bytes()
    name = subject_hash_old(pem) + ".0"
    tmp = LAB / "captures" / name
    tmp.parent.mkdir(exist_ok=True)
    tmp.write_bytes(pem)
    adb("push", str(tmp), f"/system/etc/security/cacerts/{name}", serial=s)
    adb("shell", "chmod", "644", f"/system/etc/security/cacerts/{name}", serial=s)
    tmp.unlink()
    print(f"installed mitmproxy CA as system cert {name}; rebooting")
    adb("reboot", serial=s)
    wait_boot(s)
    print("ready. Android 13 trusts the mitmproxy CA system-wide.")


def cmd_frida_server(a) -> None:
    import frida

    ver = frida.__version__
    abi = adb("shell", "getprop", "ro.product.cpu.abi", serial=a.serial)
    arch = {"x86_64": "x86_64", "arm64-v8a": "arm64", "x86": "x86", "armeabi-v7a": "arm"}.get(abi, abi)
    cache = LAB / ".cache" / f"frida-server-{ver}-android-{arch}"
    if not cache.exists():
        url = f"https://github.com/frida/frida/releases/download/{ver}/frida-server-{ver}-android-{arch}.xz"
        print("downloading", url)
        cache.parent.mkdir(exist_ok=True)
        with urllib.request.urlopen(url) as r:
            cache.write_bytes(lzma.decompress(r.read()))
    adb("root", serial=a.serial, check=False)
    adb("push", str(cache), "/data/local/tmp/frida-server", serial=a.serial)
    adb("shell", "chmod", "755", "/data/local/tmp/frida-server", serial=a.serial)
    adb("shell", "pkill", "-f", "frida-server", serial=a.serial, check=False)
    subprocess.Popen([sdk_tool("platform-tools", "adb")] + (["-s", a.serial] if a.serial else []) +
                     ["shell", "/data/local/tmp/frida-server", "-D"])
    time.sleep(2)
    print(f"frida-server {ver} ({arch}) running")


def cmd_install(a) -> None:
    if len(a.apks) == 1:
        print(adb("install", "-r", a.apks[0], serial=a.serial))
    else:
        print(adb("install-multiple", "-r", *a.apks, serial=a.serial))


def cmd_session(a) -> None:
    sess = LAB / "captures" / f"{date.today().isoformat()}-{a.name}"
    sess.mkdir(parents=True, exist_ok=True)
    rel = os.path.relpath(sess)
    print(f"""session: {rel}

Run each in its own terminal:
  1) python lab/tools/tagger.py --session {rel}
  2) mitmdump --mode wireguard -s lab/mitm/koriot_recorder.py --set koriot_session={rel}
     (or --mode regular --listen-port 8080 and start the emulator with: labctl.py start --proxy 127.0.0.1:8080)
  3) python lab/frida/run_frida.py --package <app.package> --session {rel}
Then open http://127.0.0.1:8765, pick the device, click each action *before* doing it in the app.
Finally:
  python lab/tools/build_report.py {rel} --app <app.package>""")


def cmd_pull_apk(a) -> None:
    out = LAB / "captures" / "apks" / a.package
    out.mkdir(parents=True, exist_ok=True)
    paths = [l.split(":", 1)[1] for l in adb("shell", "pm", "path", a.package, serial=a.serial).splitlines() if ":" in l]
    if not paths:
        sys.exit("package not installed on the device")
    for p in paths:
        adb("pull", p, str(out / Path(p).name), serial=a.serial)
    print(f"pulled {len(paths)} APK(s) to {out}. Open base.apk in jadx-gui.")


def cmd_btsnoop(a) -> None:
    sess = Path(a.session)
    sess.mkdir(parents=True, exist_ok=True)
    host_before = time.time()
    phone = float(adb("shell", "date", "+%s.%N", serial=a.serial).replace("N", "0") or 0)
    host_after = time.time()
    offset = (host_before + host_after) / 2 - phone
    log = sess / "btsnoop_hci.log"
    ok = subprocess.run([sdk_tool("platform-tools", "adb")] + (["-s", a.serial] if a.serial else []) +
                        ["pull", "/data/misc/bluetooth/logs/btsnoop_hci.log", str(log)]).returncode == 0
    if not ok:
        print("direct pull needs root; falling back to a bugreport (takes a minute)…")
        zip_path = sess / "bugreport.zip"
        adb("bugreport", str(zip_path), serial=a.serial)
        import zipfile

        with zipfile.ZipFile(zip_path) as z:
            names = [n for n in z.namelist() if n.endswith("btsnoop_hci.log")]
            if not names:
                sys.exit("no btsnoop_hci.log in bugreport: enable Developer options > Bluetooth HCI snoop log, "
                         "toggle Bluetooth off/on, reproduce, then retry")
            log.write_bytes(z.read(names[0]))
    subprocess.run([sys.executable, str(LAB / "ble" / "btsnoop.py"), str(log), "--session", str(sess),
                    "--clock-offset", f"{offset:.3f}"], check=True)
    print(f"clock offset host-phone = {offset:.3f}s")


def cmd_bt_probe(_a) -> None:
    exe = shutil.which("bumble-usb-probe")
    if not exe:
        sys.exit("bumble is not installed: pip install -r lab/requirements.txt")
    subprocess.run([exe, "--verbose"])
    print("\nA controller is usable when it shows as a Bluetooth HCI device here. On Windows it must use the "
          "WinUSB driver (switch it with Zadig), which takes it away from Windows' own Bluetooth.")


def cmd_bt_bridge(a) -> None:
    exe = shutil.which("bumble-hci-bridge")
    if not exe:
        sys.exit("bumble is not installed: pip install -r lab/requirements.txt")
    env = dict(os.environ)
    if a.session:
        sess = Path(a.session)
        sess.mkdir(parents=True, exist_ok=True)
        env["BUMBLE_SNOOPER"] = "btsnoop:file:" + str((sess / "bridge-{instance}.log").resolve())
        print(f"HCI log -> {sess}/bridge-*.log (parse with: python lab/ble/btsnoop.py <file> --session {sess})")
    if a.debug:
        env["BUMBLE_LOGLEVEL"] = "DEBUG"
    host = f"android-netsim:_:{a.port},mode=controller"
    print(f"bridge: emulator (localhost:{a.port}) <-> {a.usb}\n"
          "Now run `python lab/labctl.py start --bt`. If Bluetooth was on in the emulator, toggle it off/on.")
    subprocess.run([exe, host, a.usb], env=env)


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--serial", help="adb serial (default: the only device)")
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("avd-create").set_defaults(fn=cmd_avd_create)
    p = sub.add_parser("start")
    p.add_argument("--proxy", help="host:port for -http-proxy (HTTP(S) only; use WireGuard mode for MQTT/TCP)")
    p.add_argument("--bt", action="store_true", help="connect the emulator's Bluetooth to `labctl bt-bridge`")
    p.add_argument("--bt-port", type=int, default=8877)
    p.set_defaults(fn=cmd_start)
    sub.add_parser("bt-probe").set_defaults(fn=cmd_bt_probe)
    p = sub.add_parser("bt-bridge")
    p.add_argument("--usb", default="usb:0", help="Bumble USB moniker, e.g. usb:0 or usb:0b05:17cb")
    p.add_argument("--port", type=int, default=8877)
    p.add_argument("--session", help="capture session folder for the HCI log")
    p.add_argument("--debug", action="store_true")
    p.set_defaults(fn=cmd_bt_bridge)
    sub.add_parser("prepare").set_defaults(fn=cmd_prepare)
    sub.add_parser("frida-server").set_defaults(fn=cmd_frida_server)
    p = sub.add_parser("install")
    p.add_argument("apks", nargs="+")
    p.set_defaults(fn=cmd_install)
    p = sub.add_parser("session")
    p.add_argument("name")
    p.set_defaults(fn=cmd_session)
    p = sub.add_parser("pull-apk")
    p.add_argument("package")
    p.set_defaults(fn=cmd_pull_apk)
    p = sub.add_parser("btsnoop")
    p.add_argument("session")
    p.set_defaults(fn=cmd_btsnoop)
    a = ap.parse_args()
    a.fn(a)


if __name__ == "__main__":
    main()
