#!/usr/bin/env python3
"""KorIoT lab tagger.

A tiny local web app + JSON API that records *what you are doing* while the
captures run. Every capture stream (mitmproxy flows, Frida crypto logs, BLE
snoop) only carries timestamps; the report builder later assigns each event to
the tag that was active at that moment.

    python lab/tools/tagger.py --session lab/captures/2026-11-28-vta-bulb

Open http://127.0.0.1:8765, pick the device kind, then click each checklist
action right before you perform it in the vendor app. One change at a time.

API (used by tag.py and by the other lab tools):
    GET  /api/state                 current tag + session info
    POST /api/tag   {"label", "device", "action", "note"}
    POST /api/stop                  end the current tag (idle period)
    POST /api/mark  {"note"}        instant marker, does not change the tag
"""
from __future__ import annotations

import argparse
import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

CHECKLISTS = {
    "light": [
        "power on", "power off", "brightness 10%", "brightness 50%", "brightness 100%",
        "white warm", "white cold", "colour red", "colour green", "colour blue",
        "scene (built-in) 1", "scene (built-in) 2", "music mode", "countdown 1 min",
        "schedule create", "schedule delete", "rename device", "remove device", "pair (add) device",
    ],
    "outlet": [
        "power on", "power off", "countdown 1 min", "schedule create", "schedule delete",
        "open energy screen", "energy history day", "energy history month",
        "child lock on", "child lock off", "power-on behaviour", "rename device",
        "remove device", "pair (add) device",
    ],
    "speaker": [
        "connect", "disconnect", "volume up", "volume down", "volume 20%", "volume 80%",
        "bass boost on", "bass boost off", "eq preset 1", "eq preset 2", "eq preset 3",
        "light/party mode", "play", "pause", "next", "battery query", "rename",
    ],
    "climate": [
        "power on", "power off", "mode cool", "mode fan", "mode dry", "temp 20", "temp 24",
        "fan low", "fan high", "swing on", "swing off", "timer 1 h",
    ],
    "tv": [
        "power", "volume up", "volume down", "mute", "channel up", "input/source",
        "home", "back", "ok", "app launch",
    ],
    "account": [
        "login", "logout", "open home list", "open device list", "refresh",
        "share device", "app start (cold)",
    ],
}

PAGE = """<!doctype html><html><head><meta charset="utf-8"><title>KorIoT lab tagger</title>
<style>
:root{font:13px "Lucida Grande","Lucida Sans Unicode",system-ui,sans-serif;color:#222;background:#ececec}
body{margin:0} header{background:linear-gradient(#e9e9e9,#d1d1d1);border-bottom:1px solid #a5a5a5;padding:10px 16px;display:flex;gap:12px;align-items:center}
h1{font-size:13px;margin:0;font-weight:bold} main{display:grid;grid-template-columns:260px 1fr;min-height:calc(100vh - 42px)}
aside{background:#dde3ea;border-right:1px solid #b5bcc4;padding:12px} section{padding:16px;background:#fff}
button{font:inherit;border:1px solid #9b9b9b;border-radius:4px;background:linear-gradient(#fff,#e8e8e8);padding:4px 10px;margin:3px;cursor:pointer}
button:hover{background:linear-gradient(#fafafa,#dcdcdc)} button.on{background:linear-gradient(#6aa7f0,#3a76d0);color:#fff;border-color:#2f64b5}
button:focus-visible,input:focus-visible,select:focus-visible{outline:3px solid #8ab4f0;outline-offset:1px}
input,select{font:inherit;padding:4px 6px;border:1px solid #a8a8a8;border-radius:3px}
.now{font-size:15px;padding:10px 12px;border:1px solid #c8c8c8;border-radius:4px;margin-bottom:12px;background:#f7f9fc}
.idle{color:#666} label{display:block;margin:10px 0 4px;color:#555;font-size:11px;text-transform:uppercase;letter-spacing:.04em}
ol{padding-left:18px;color:#444}
</style></head><body>
<header><h1>KorIoT lab tagger</h1><span id="sess"></span></header>
<main><aside>
<label for="kind">Device kind</label><select id="kind"></select>
<label for="dev">Device label</label><input id="dev" placeholder="e.g. vta-bulb-living">
<label for="custom">Custom action</label><input id="custom" placeholder="what you will do next">
<p><button id="go">Start tag</button><button id="stop">Stop (idle)</button></p>
<p><button id="mark">Mark moment</button></p>
</aside><section>
<div class="now" id="now">Idle</div>
<div id="list"></div>
<h3>History</h3><ol id="hist"></ol>
</section></main>
<script>
const C=__CHECKLISTS__;const $=s=>document.querySelector(s);
for(const k of Object.keys(C)){const o=document.createElement('option');o.textContent=k;$('#kind').append(o)}
async function post(p,b){const r=await fetch(p,{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(b||{})});return r.json()}
function render(s){$('#sess').textContent=s.session;const t=s.current;
$('#now').innerHTML=t?`<b>${t.device||'—'}</b> · ${t.action} <span class="idle">since ${new Date(t.ts*1000).toLocaleTimeString()}</span>`:'<span class="idle">Idle — no tag active</span>';
$('#hist').innerHTML=s.history.slice(-30).reverse().map(h=>`<li>${new Date(h.ts*1000).toLocaleTimeString()} — ${h.device||''} ${h.action||h.note||h.type}</li>`).join('');
const kind=$('#kind').value;const done=new Set(s.history.filter(h=>h.type==='tag'&&h.device===$('#dev').value).map(h=>h.action));
$('#list').innerHTML='';for(const a of C[kind]){const b=document.createElement('button');b.textContent=a;if(t&&t.action===a)b.classList.add('on');if(done.has(a))b.style.opacity=.6;
b.onclick=async()=>render(await post('/api/tag',{device:$('#dev').value,action:a,kind}));$('#list').append(b)}}
$('#go').onclick=async()=>render(await post('/api/tag',{device:$('#dev').value,action:$('#custom').value||'custom',kind:$('#kind').value}));
$('#stop').onclick=async()=>render(await post('/api/stop'));
$('#mark').onclick=async()=>render(await post('/api/mark',{note:$('#custom').value||'mark'}));
$('#kind').onchange=refresh;$('#dev').oninput=refresh;
async function refresh(){render(await (await fetch('/api/state')).json())}refresh();setInterval(refresh,3000);
</script></body></html>"""


class TagLog:
    def __init__(self, session: Path):
        self.session = session
        self.session.mkdir(parents=True, exist_ok=True)
        self.path = session / "tags.jsonl"
        self.lock = threading.Lock()
        self.current: dict | None = None
        self.history: list[dict] = []
        if self.path.exists():
            for line in self.path.read_text(encoding="utf-8").splitlines():
                if line.strip():
                    self.history.append(json.loads(line))

    def _write(self, rec: dict) -> None:
        with self.path.open("a", encoding="utf-8") as fh:
            fh.write(json.dumps(rec, ensure_ascii=False) + "\n")
        self.history.append(rec)

    def tag(self, device: str, action: str, kind: str = "", note: str = "") -> None:
        with self.lock:
            rec = {"type": "tag", "ts": time.time(), "device": device, "action": action,
                   "kind": kind, "note": note}
            self._write(rec)
            self.current = rec

    def stop(self) -> None:
        with self.lock:
            self._write({"type": "stop", "ts": time.time()})
            self.current = None

    def mark(self, note: str) -> None:
        with self.lock:
            self._write({"type": "mark", "ts": time.time(), "note": note})

    def state(self) -> dict:
        return {"session": str(self.session), "current": self.current, "history": self.history}


def make_handler(log: TagLog):
    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):  # keep the console quiet
            pass

        def _json(self, obj, code=200):
            body = json.dumps(obj).encode()
            self.send_response(code)
            self.send_header("content-type", "application/json")
            self.send_header("content-length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self):
            if self.path == "/api/state":
                return self._json(log.state())
            if self.path in ("/", "/index.html"):
                body = PAGE.replace("__CHECKLISTS__", json.dumps(CHECKLISTS)).encode()
                self.send_response(200)
                self.send_header("content-type", "text/html; charset=utf-8")
                self.send_header("content-length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return None
            return self._json({"error": "not found"}, 404)

        def do_POST(self):
            n = int(self.headers.get("content-length") or 0)
            try:
                data = json.loads(self.rfile.read(n) or b"{}")
            except json.JSONDecodeError:
                return self._json({"error": "body must be JSON"}, 400)
            if self.path == "/api/tag":
                log.tag(data.get("device", ""), data.get("action") or data.get("label", "custom"),
                        data.get("kind", ""), data.get("note", ""))
            elif self.path == "/api/stop":
                log.stop()
            elif self.path == "/api/mark":
                log.mark(data.get("note", "mark"))
            else:
                return self._json({"error": "not found"}, 404)
            return self._json(log.state())

    return Handler


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--session", required=True, help="capture session folder (created if missing)")
    ap.add_argument("--port", type=int, default=8765)
    args = ap.parse_args()
    log = TagLog(Path(args.session))
    srv = ThreadingHTTPServer(("127.0.0.1", args.port), make_handler(log))
    print(f"tagger: http://127.0.0.1:{args.port}  session={args.session}")
    srv.serve_forever()


if __name__ == "__main__":
    main()
