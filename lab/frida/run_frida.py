#!/usr/bin/env python3
"""Spawn (or attach to) a vendor app under Frida and log the agent's events.

    python lab/frida/run_frida.py --package com.smart.vta \
        --session lab/captures/2026-11-28-vta-bulb

Requires frida-server running on the emulator/phone (lab/emulator/install-frida.sh)
and the compiled agent (cd lab/frida/agent && npm install && npm run build).

Extra modes:
    --classes thingclips   list loaded classes matching a regex (find hook targets)
    --native               list crypto-looking exports in the app's own .so files
"""
from __future__ import annotations

import argparse
import json
import subprocess
import sys
import threading
import time
from pathlib import Path

import frida

HERE = Path(__file__).resolve().parent
AGENT = HERE / "_agent.js"


def ensure_agent() -> str:
    if not AGENT.exists():
        print("building Frida agent (npm install && npm run build)…")
        subprocess.run("npm install && npm run build", cwd=HERE / "agent", shell=True, check=True)
    return AGENT.read_text(encoding="utf-8")


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--package", required=True, help="Android package, e.g. com.smart.vta")
    ap.add_argument("--session", required=True)
    ap.add_argument("--device", help="Frida device id (default: first USB/emulator device)")
    ap.add_argument("--attach", action="store_true", help="attach to the running app instead of spawning")
    ap.add_argument("--no-stacks", action="store_true", help="skip Java stack traces (faster)")
    ap.add_argument("--classes", help="regex: list loaded classes and exit")
    ap.add_argument("--native", action="store_true", help="list native crypto-like exports and exit")
    ap.add_argument("--secrets", metavar="OUT.json",
                    help="attach to the running app, read what it uses to sign/encrypt its cloud requests, write it to OUT.json and exit")
    ap.add_argument("--samples", metavar="IN.json", help="with --secrets: {\"samples\": [[requestId, ecode|null]…], \"signs\": [str…]}")
    args = ap.parse_args()
    if args.secrets:
        args.attach = True  # read from the app as it already runs, logged in

    session_dir = Path(args.session)
    session_dir.mkdir(parents=True, exist_ok=True)
    log = (session_dir / "frida-run.log").open("a", encoding="utf-8")

    class Tee:  # everything this script prints also lands in the session folder
        def __init__(self, stream):
            self.stream = stream

        def write(self, text):
            self.stream.write(text)
            log.write(text)
            log.flush()

        def flush(self):
            self.stream.flush()

    sys.stdout, sys.stderr = Tee(sys.stdout), Tee(sys.stderr)
    print(time.strftime("%Y-%m-%d %H:%M:%S"), "run_frida", " ".join(sys.argv[1:]), flush=True)
    session_dir.mkdir(parents=True, exist_ok=True)
    out = (session_dir / "frida.jsonl").open("a", encoding="utf-8")
    lock = threading.Lock()

    device = None
    for attempt in range(3):  # frida-server may have just (re)started: give it a moment
        try:
            device = frida.get_device(args.device, timeout=10) if args.device else frida.get_usb_device(timeout=10)
            running = next((a.pid for a in device.enumerate_applications()
                            if a.identifier == args.package and a.pid), 0)
            if args.attach and running:
                pid = running  # Android lists processes by app label, so look it up by package
                session = device.attach(pid)
            elif args.attach and args.secrets:
                print(f"{args.package} isn't running; starting it under Frida…", flush=True)
                pid = device.spawn([args.package])
                session = device.attach(pid)
                device.resume(pid)
                time.sleep(10)  # let the app start its SDK before reading from it
            elif args.attach:
                print(f"{args.package} isn't running: open it in the emulator first", file=sys.stderr)
                sys.exit(2)
            else:
                print(f"restarting {args.package} under Frida…", flush=True)
                pid = device.spawn([args.package])
                session = device.attach(pid)
            break
        except (frida.ServerNotRunningError, frida.TransportError, frida.TimedOutError, frida.InvalidOperationError) as e:
            print(f"Frida could not reach the app yet ({e}); retrying…", flush=True)
            time.sleep(3)
    else:
        print("Frida could not start the app: is frida-server running in the emulator?", file=sys.stderr)
        sys.exit(2)

    script = session.create_script(ensure_agent())
    counts: dict[str, int] = {}

    def on_message(message, _data):
        if message["type"] == "send":
            rec = message["payload"]
            rec["ts"] = time.time()  # host clock: aligns with the tagger timeline
            with lock:
                out.write(json.dumps(rec, ensure_ascii=False) + "\n")
                out.flush()
            kind = rec.get("op") or rec.get("type")
            counts[kind] = counts.get(kind, 0) + 1
            if rec.get("type") == "hook":
                print(("  ok   " if rec["ok"] else "  skip ") + rec["name"])
            elif rec.get("type") in ("classes", "native"):
                print(json.dumps(rec, indent=1)[:20000])
        elif message["type"] == "error":
            print("agent error:", message.get("stack") or message, file=sys.stderr)

    script.on("message", on_message)
    script.load()
    if args.secrets:
        inp = json.loads(Path(args.samples).read_text(encoding="utf-8")) if args.samples else {}
        res = script.exports_sync.secrets(inp.get("samples", []), inp.get("signs", []))
        Path(args.secrets).write_text(json.dumps(res, indent=1, ensure_ascii=False), encoding="utf-8")
        print(f"wrote {args.secrets}: app secret {'found' if res.get('appSecret') else 'NOT found'}, "
              f"{len(res.get('certs', []))} certificate(s), {len(res.get('samples', []))} key samples, "
              f"{len(res.get('signs', []))} signatures, {len(res.get('memory', []))} memory hits"
              + (f", errors: {res['error']}" if res.get('error') else ""))
        return
    script.exports_sync.configure({"stacks": not args.no_stacks})
    if not args.attach:
        device.resume(pid)

    if args.classes:
        time.sleep(4)
        script.exports_sync.classes(args.classes)
        time.sleep(3)
        return
    if args.native:
        time.sleep(6)
        script.exports_sync.native()
        time.sleep(2)
        return

    print(f"logging to {session_dir / 'frida.jsonl'} — Ctrl+C to stop")
    try:
        while True:
            time.sleep(5)
            summary = ", ".join(f"{k}={v}" for k, v in sorted(counts.items()) if k not in ("hook", "ready"))
            if summary:
                print("  ", summary)
    except KeyboardInterrupt:
        pass
    finally:
        out.close()


if __name__ == "__main__":
    try:
        main()
    except SystemExit:
        raise
    except BaseException:
        import traceback
        traceback.print_exc()  # goes to frida-run.log too
        sys.exit(1)
