#!/usr/bin/env python3
"""Merge a capture session into a capture report for Claude.

    python lab/tools/build_report.py lab/captures/2026-11-28-vta-bulb \
        --app com.smart.vta --app-version 1.2.2

Reads (whichever exist): tags.jsonl, flows.jsonl, frida.jsonl, ble.jsonl
Writes: capture-report.json (schema koriot.capture/v1) and capture-report.md

What it does:
  1. assigns every event to the tag active at that moment (tagger timeline);
  2. redacts secrets (tokens, passwords, keys) with stable hashes, so equal
     secrets stay comparable without being readable;
  3. flattens JSON payloads (HTTP, MQTT, WebSocket, decrypted Frida plaintext)
     and computes *differentials*: keys whose value changes between actions of
     the same device. "dps.20: power on=true / power off=false" is exactly the
     line a plugin is written from.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import time
from collections import Counter, defaultdict
from pathlib import Path

SECRET_KEY = re.compile(
    r"(pass(word)?|token|secret|local_?key|localkey|devkey|device_?key|apikey|api_key|sid|session|"
    r"authorization|cookie|ecode|sign|signature|refresh|access|credential|otp)", re.I)
NOISE_HOSTS = re.compile(r"(google|gstatic|firebase|crashlytics|doubleclick|facebook|app-measurement|"
                         r"googleapis\.com/(?!.*iot)|bugly|umeng)", re.I)
MAX_EVENTS_PER_TAG = 250


def load(path: Path) -> list[dict]:
    if not path.exists():
        return []
    rows = []
    for line in path.read_text(encoding="utf-8").splitlines():
        if line.strip():
            try:
                rows.append(json.loads(line))
            except json.JSONDecodeError:
                pass
    return rows


def red(value) -> str:
    return "<redacted:" + hashlib.sha1(str(value).encode()).hexdigest()[:8] + ">"


def redact(obj, enabled: bool):
    if not enabled:
        return obj
    if isinstance(obj, dict):
        return {k: (red(v) if SECRET_KEY.search(str(k)) and not isinstance(v, (dict, list)) else redact(v, enabled))
                for k, v in obj.items()}
    if isinstance(obj, list):
        return [redact(v, enabled) for v in obj]
    return obj


PASSWORD_KEY = re.compile(r"^(pass(word|wd)?|pwd|new_?pass(word)?|old_?pass(word)?|user_?pass(word)?)$", re.I)
PASSWORD_IN_TEXT = re.compile(r"""["']?(?:password|passwd|pwd)["']?\s*[:=]\s*["']?([^"'&,}\s]{4,})""", re.I)


def find_passwords(obj, found: set, depth: int = 0) -> None:
    """Collect password values wherever they appear: under a password key,
    inside JSON text (e.g. a cipher's plaintext), or as password=... text."""
    if depth > 12:
        return
    if isinstance(obj, dict):
        for k, v in obj.items():
            if PASSWORD_KEY.match(str(k)) and isinstance(v, (str, int)) and len(str(v)) >= 4:
                found.add(str(v))
            find_passwords(v, found, depth + 1)
    elif isinstance(obj, list):
        for v in obj:
            find_passwords(v, found, depth + 1)
    elif isinstance(obj, str) and len(obj) >= 4:
        inner = try_json(obj)
        if inner is not None:
            find_passwords(inner, found, depth + 1)
        for m in PASSWORD_IN_TEXT.finditer(obj):
            found.add(m.group(1))


def scrub(text: str, secrets: set) -> str:
    """Mask every occurrence of the collected password values (raw and
    JSON-escaped), wherever they ended up in the report."""
    for v in sorted(secrets, key=len, reverse=True):
        for form in {v, json.dumps(v, ensure_ascii=False)[1:-1], json.dumps(v)[1:-1]}:
            if form:
                text = text.replace(form, red(v))
    return text


def try_json(text):
    if not isinstance(text, str):
        return None
    text = text.strip()
    if not text or text[0] not in "{[":
        return None
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        return None


def flatten(obj, prefix="", out=None) -> dict:
    out = {} if out is None else out
    if isinstance(obj, dict):
        for k, v in obj.items():
            flatten(v, f"{prefix}.{k}" if prefix else str(k), out)
    elif isinstance(obj, list):
        if len(obj) <= 8:
            for i, v in enumerate(obj):
                flatten(v, f"{prefix}[{i}]", out)
        else:
            out[prefix] = f"<list:{len(obj)}>"
    else:
        try:
            parsed = try_json(obj)
        except Exception:
            parsed = None
        if parsed is not None:
            flatten(parsed, prefix, out)
        else:
            out[prefix] = obj
    return out


IGNORE_KEYS = re.compile(r"(^|\.)(t|time|ts|timestamp|nonce|requestId|reqId|sequence|seq|traceId|sign|"
                         r"os|osSystem|appVersion|sdkVersion|lang|timeZoneId|lat|lon|deviceId\b)$", re.I)


def payloads(ev: dict) -> list:
    """JSON-ish payloads carried by one event."""
    s = ev.get("stream")
    out = []
    if s == "http":
        for part in ("req", "resp"):
            body = ev.get(part) or {}
            if "json" in body:
                out.append((part, body["json"]))
            elif "text" in body:
                j = try_json(body["text"])
                if j is not None:
                    out.append((part, j))
    elif s == "ws":
        d = ev.get("data") or {}
        if "json" in d:
            out.append(("ws", d["json"]))
    elif s == "tcp":
        for pkt in ev.get("mqtt") or []:
            p = (pkt.get("payload") or {})
            if "json" in p:
                out.append(("mqtt:" + pkt.get("topic", ""), p["json"]))
    elif s == "ble" and ev.get("value") and ev.get("op") in ("write_req", "write_cmd", "notify", "indicate"):
        # GATT traffic: one fact per characteristic handle, so the differentials show
        # which bytes change between actions (e.g. volume up vs volume down)
        out.append((f"ble:{ev.get('peer') or '?'}", {f"{ev['op']}.h{ev.get('handle')}": ev["value"]}))
    elif s == "ble" and ev.get("value") and ev.get("proto") not in (None, "att"):
        out.append((f"ble:{ev.get('peer') or '?'}", {f"{ev['proto']}.{ev.get('dir')}": ev["value"][:120]}))
    elif s == "frida" and ev.get("type") == "crypto":
        for part in ("input_text", "output_text"):
            j = try_json(ev.get(part))
            if j is not None:
                out.append((f"plaintext:{ev.get('op')}", j))
    return out


def tuya_frame_hint(hexstr: str):
    try:
        b = bytes.fromhex(hexstr[:64])
    except ValueError:
        return None
    if b[:4] == b"\x00\x00\x55\xaa" and len(b) >= 16:
        return {"tuya_prefix": "55aa", "seq": int.from_bytes(b[4:8], "big"), "cmd": int.from_bytes(b[8:12], "big"),
                "len": int.from_bytes(b[12:16], "big")}
    if b[:4] == b"\x00\x00\x66\x99":
        return {"tuya_prefix": "6699 (v3.5)"}
    return None


def summarise(ev: dict) -> str:
    s = ev.get("stream")
    if s == "http":
        return f"HTTP {ev.get('method')} {ev.get('host')}{ev.get('path', '')[:120]} -> {ev.get('status')}"
    if s == "tcp":
        if ev.get("mqtt"):
            return "MQTT " + "; ".join(f"{p['type']} {p.get('topic', '')}" for p in ev["mqtt"])[:200]
        hint = ev.get("tuya")
        tag = f" tuya cmd={hint.get('cmd')}" if hint else ""
        return f"TCP {'->' if ev.get('from_client') else '<-'} {ev.get('host')}:{ev.get('port')} {len(ev.get('hex', '')) // 2}B{tag}"
    if s == "udp":
        return f"UDP {ev.get('host')}:{ev.get('port')} {len(ev.get('hex', '')) // 2}B"
    if s == "ws":
        return f"WS {ev.get('host')}{ev.get('path', '')}"
    if s == "frida":
        if ev.get("type") == "crypto":
            txt = ev.get("input_text") or ev.get("output_text") or ""
            return f"{ev.get('op')} {ev.get('algo', '')} {ev.get('mode', '')} {txt[:140]}"
        return f"frida {ev.get('type')}"
    if s == "ble":
        if "event" in ev:
            return f"BLE {ev['event']} {ev.get('peer')}"
        return f"BLE {ev.get('proto')} {ev.get('op', '')} {ev.get('dir')} h={ev.get('handle', '')} {ev.get('value', '')[:80]}"
    return s or "?"


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("session")
    ap.add_argument("--app", default="", help="vendor app package")
    ap.add_argument("--app-version", default="")
    ap.add_argument("--no-redact", action="store_true", help="keep secrets (never commit the result)")
    ap.add_argument("--keep-noise", action="store_true", help="keep analytics/ads hosts")
    args = ap.parse_args()
    sess = Path(args.session)
    redact_on = not args.no_redact

    frida_all = load(sess / "frida.jsonl")
    hooks_failed = [e for e in frida_all if e.get("type") == "hook" and not e.get("ok")]
    appchecks = [e for e in frida_all if e.get("type") == "appcheck"]
    tags = [t for t in load(sess / "tags.jsonl") if t.get("type") in ("tag", "stop")]
    marks = [t for t in load(sess / "tags.jsonl") if t.get("type") == "mark"]
    events = []
    for name in ("flows", "frida", "ble"):
        for ev in load(sess / f"{name}.jsonl"):
            ev.setdefault("stream", "frida" if name == "frida" else ev.get("stream", name))
            if ev.get("stream") == "frida" and ev.get("type") in ("hook", "ready"):
                continue
            if not args.keep_noise and NOISE_HOSTS.search(str(ev.get("host", ""))):
                continue
            if ev.get("stream") == "tcp":
                hint = tuya_frame_hint(ev.get("hex", ""))
                if hint:
                    ev["tuya"] = hint
            events.append(ev)
    events.sort(key=lambda e: e.get("ts") or 0)
    passwords: set = set()
    if redact_on:
        find_passwords(frida_all, passwords)
        find_passwords(events, passwords)

    # timeline: tag i is active from its ts until the next tag/stop
    windows = []
    for i, t in enumerate(tags):
        if t["type"] != "tag":
            continue
        end = tags[i + 1]["ts"] if i + 1 < len(tags) else float("inf")
        windows.append({"device": t.get("device", ""), "action": t.get("action", ""), "kind": t.get("kind", ""),
                        "note": t.get("note", ""), "start": t["ts"], "end": end, "events": []})
    untagged = []
    wi = 0
    for ev in events:
        ts = ev.get("ts") or 0
        while wi < len(windows) and ts >= windows[wi]["end"]:
            wi += 1
        if wi < len(windows) and windows[wi]["start"] <= ts < windows[wi]["end"]:
            windows[wi]["events"].append(ev)
        else:
            untagged.append(ev)

    # differentials per device
    facts: dict[str, dict[str, dict[str, object]]] = defaultdict(lambda: defaultdict(dict))
    for w in windows:
        dev = w["device"] or "(no device)"
        for ev in w["events"]:
            for src, payload in payloads(ev):
                for k, v in flatten(redact(payload, redact_on)).items():
                    if IGNORE_KEYS.search(k) or (isinstance(v, str) and v.startswith("<redacted:")):
                        continue
                    key = f"{src.split(':')[0]}:{k}"
                    facts[dev][key].setdefault(w["action"], v)
    differentials = {}
    for dev, keys in facts.items():
        varying = {k: vals for k, vals in keys.items()
                   if len(vals) >= 2 and len({json.dumps(v, sort_keys=True, default=str) for v in vals.values()}) > 1}
        differentials[dev] = dict(sorted(varying.items(), key=lambda kv: -len(kv[1]))[:200])

    hosts = Counter(f"{e.get('stream')}:{e.get('host')}:{e.get('port', '')}" for e in events if e.get("host"))
    report = {
        "schema": "koriot.capture/v1",
        "session": sess.name,
        "created": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "app": {"package": args.app, "version": args.app_version},
        "redacted": redact_on,
        "streams": dict(Counter(e.get("stream") for e in events)),
        "hosts": dict(hosts.most_common(40)),
        "tags": [{
            "device": w["device"], "action": w["action"], "kind": w["kind"], "note": w["note"],
            "start": w["start"], "end": None if w["end"] == float("inf") else w["end"],
            "event_count": len(w["events"]),
            "events": [redact(e, redact_on) for e in w["events"][:MAX_EVENTS_PER_TAG]],
        } for w in windows],
        "marks": marks,
        "differentials": differentials,
        "untagged_count": len(untagged),
        "app_checks": appchecks[:300],
        "hooks_failed": [{"name": e.get("name"), "error": str(e.get("error", ""))[:200]} for e in hooks_failed],
    }
    (sess / "capture-report.json").write_text(scrub(json.dumps(report, indent=1, ensure_ascii=False, default=str), passwords),
                                              encoding="utf-8")

    md = [f"# Capture report: {sess.name}", "",
          f"App: `{args.app or '?'}` {args.app_version}  ·  secrets redacted: {'yes' if redact_on else 'NO'}  ·  "
          + "events: " + (", ".join(f"{k} {v}" for k, v in report["streams"].items()) or "none"), "",
          "## Hosts", ""]
    md += [f"- `{h}` × {n}" for h, n in hosts.most_common(15)]
    md += ["", "## Differentials (what changes between actions)", "",
           "Each line is a payload key whose value differs between tagged actions of the same device.", ""]
    for dev, keys in differentials.items():
        if not keys:
            continue
        md += [f"### {dev}", "", "| key | " + " | ".join(["values by action"]) + " |", "|---|---|"]
        for k, vals in list(keys.items())[:60]:
            cell = "; ".join(f"**{a}**={json.dumps(v, default=str)[:60]}" for a, v in vals.items())
            md.append(f"| `{k}` | {cell} |")
        md.append("")
    md += ["## Timeline by tag", ""]
    for w in windows:
        md += [f"### {w['device'] or '—'} · {w['action']} ({len(w['events'])} events)", ""]
        for ev in w["events"][:25]:
            md.append(f"- {summarise(ev)}")
        if len(w["events"]) > 25:
            md.append(f"- … {len(w['events']) - 25} more in capture-report.json")
        md.append("")
    md += [f"Untagged events: {len(untagged)} (background traffic, kept out of the report).", ""]
    if appchecks:
        md += ["## What the app checked about itself", "",
               "Screens it opened, services it tried to reach, and what it asked Android about Google Play.", ""]
        first = [e for e in appchecks if e.get("what") in ("network error", "blocked exit")]
        for e in (first + [e for e in appchecks if e not in first])[:150]:
            what = e.get("what")
            if what == "activity":
                it = e.get("intent") or {}
                md.append(f"- screen `{e.get('name')}`" + (f" (action {it.get('action')})" if it.get("action") else ""))
            elif what == "bindService":
                it = e.get("intent") or {}
                md.append(f"- connect to service `{it.get('action') or it.get('component')}` in `{it.get('package')}` → {e.get('result')}")
            elif what == "network error":
                md.append(f"- **network error** {e.get('name')}: `{str(e.get('arg', ''))[:160]}`")
            elif what in ("class missing", "method missing", "app class loader ready", "closed licence screen"):
                md.append(f"- {what}" + (f": `{e.get('name')}`" if e.get("name") else ""))
            else:
                md.append(f"- {what}(`{str(e.get('arg', ''))[:80]}`) → `{str(e.get('result'))[:80]}`")
            st = e.get("stack") or []
            app_frames = [f for f in st if not f.startswith(("at android.", "at java.", "at com.android.", "at dalvik."))]
            if app_frames and what not in ("class missing", "method missing"):
                md.append(f"  - from `{app_frames[0][3:]}`")
        md.append("")
    if hooks_failed:
        md += ["## Frida hooks that didn't attach", ""]
        md += [f"- `{e.get('name')}`: {str(e.get('error', '')).splitlines()[0][:140]}" for e in hooks_failed]
        md.append("")
    (sess / "capture-report.md").write_text(scrub("\n".join(md), passwords), encoding="utf-8")
    print(f"wrote {sess / 'capture-report.json'} and capture-report.md "
          f"({len(windows)} tags, {len(events)} events, {sum(len(v) for v in differentials.values())} differentials)")


if __name__ == "__main__":
    main()
