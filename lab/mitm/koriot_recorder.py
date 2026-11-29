"""mitmproxy addon: record every flow the vendor app makes, with timestamps.

    mitmdump --mode wireguard -s lab/mitm/koriot_recorder.py \
             --set koriot_session=lab/captures/2026-11-28-vta-bulb

Writes <session>/flows.jsonl with one record per HTTP exchange, WebSocket
message, raw TCP message (MQTT is decoded when recognised) and UDP datagram.
Tags are applied later by build_report.py from the tagger's timeline.
"""
from __future__ import annotations

import base64
import json
import threading
import time
from pathlib import Path

from mitmproxy import ctx, http, tcp, udp

MAX_BODY = 64 * 1024          # TCP/WebSocket frames
MAX_HTTP_BODY = 4 * 1024 * 1024  # HTTP bodies: device lists can be large


def _body(raw: bytes | None, limit: int = MAX_BODY) -> dict:
    if not raw:
        return {}
    cut = len(raw) > limit
    raw = raw[:limit]
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError:
        out = {"b64": base64.b64encode(raw).decode()}
    else:
        try:
            out = {"json": json.loads(text)}
        except (json.JSONDecodeError, ValueError):
            out = {"text": text}
    if cut:
        out["truncated"] = True
    return out


def _content(msg) -> bytes | None:
    """The body with Content-Encoding (gzip, br, zstd, deflate) undone: most
    app HTTP clients ask for compressed replies, which are unreadable raw."""
    if msg is None:
        return None
    try:
        return msg.get_content(strict=False)
    except (ValueError, AttributeError):
        return msg.raw_content


def _varint(buf: bytes, i: int) -> tuple[int, int]:
    mult, value = 1, 0
    while True:
        if i >= len(buf):
            raise ValueError("truncated varint")
        b = buf[i]
        value += (b & 0x7F) * mult
        i += 1
        if not b & 0x80:
            return value, i
        mult *= 128
        if mult > 128 ** 3:
            raise ValueError("bad varint")


MQTT_TYPES = {1: "CONNECT", 2: "CONNACK", 3: "PUBLISH", 4: "PUBACK", 8: "SUBSCRIBE",
              9: "SUBACK", 10: "UNSUBSCRIBE", 12: "PINGREQ", 13: "PINGRESP", 14: "DISCONNECT"}


def decode_mqtt(buf: bytes) -> list[dict] | None:
    """Best-effort MQTT 3.1.1 decoder for one TCP message (may hold several packets)."""
    out, i = [], 0
    try:
        while i < len(buf):
            ptype = buf[i] >> 4
            flags = buf[i] & 0x0F
            if ptype not in MQTT_TYPES:
                return out or None
            length, j = _varint(buf, i + 1)
            body = buf[j:j + length]
            if len(body) < length:
                return out or None
            pkt: dict = {"type": MQTT_TYPES[ptype]}
            if ptype == 3:
                qos = (flags >> 1) & 3
                tlen = int.from_bytes(body[0:2], "big")
                pkt["topic"] = body[2:2 + tlen].decode("utf-8", "replace")
                k = 2 + tlen
                if qos:
                    pkt["packet_id"] = int.from_bytes(body[k:k + 2], "big")
                    k += 2
                pkt["qos"], pkt["retain"] = qos, bool(flags & 1)
                pkt["payload"] = _body(body[k:])
            elif ptype == 8:
                k, topics = 2, []
                while k < len(body):
                    tlen = int.from_bytes(body[k:k + 2], "big")
                    topics.append(body[k + 2:k + 2 + tlen].decode("utf-8", "replace"))
                    k += 3 + tlen
                pkt["topics"] = topics
            elif ptype == 1:
                pkt["client_hint"] = body[:80].hex()
            out.append(pkt)
            i = j + length
    except (ValueError, IndexError):
        return out or None
    return out


class KorIoTRecorder:
    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.fh = None

    def load(self, loader):
        loader.add_option("koriot_session", str, "", "Capture session folder")

    def running(self):
        session = ctx.options.koriot_session or f"lab/captures/session-{int(time.time())}"
        path = Path(session)
        path.mkdir(parents=True, exist_ok=True)
        self.fh = (path / "flows.jsonl").open("a", encoding="utf-8")
        ctx.log.info(f"koriot recorder -> {path / 'flows.jsonl'}")

    def _emit(self, rec: dict) -> None:
        if not self.fh:
            return
        with self.lock:
            self.fh.write(json.dumps(rec, ensure_ascii=False, default=str) + "\n")
            self.fh.flush()

    def response(self, flow: http.HTTPFlow) -> None:
        req, resp = flow.request, flow.response
        self._emit({
            "stream": "http", "ts": req.timestamp_start,
            "method": req.method, "host": req.pretty_host, "port": req.port,
            "path": req.path, "req_headers": dict(req.headers), "req": _body(_content(req), MAX_HTTP_BODY),
            "status": resp.status_code if resp else None,
            "resp_headers": dict(resp.headers) if resp else {},
            "resp": _body(_content(resp), MAX_HTTP_BODY),
        })

    def websocket_message(self, flow: http.HTTPFlow) -> None:
        msg = flow.websocket.messages[-1]
        self._emit({"stream": "ws", "ts": msg.timestamp, "host": flow.request.pretty_host,
                    "path": flow.request.path, "from_client": msg.from_client,
                    "data": _body(msg.content)})

    def tcp_message(self, flow: tcp.TCPFlow) -> None:
        msg = flow.messages[-1]
        server = flow.server_conn.address or ("?", 0)
        rec = {"stream": "tcp", "ts": msg.timestamp, "host": server[0], "port": server[1],
               "from_client": msg.from_client, "hex": msg.content[:MAX_BODY].hex()}
        mqtt = decode_mqtt(msg.content)
        if mqtt:
            rec["mqtt"] = mqtt
        self._emit(rec)

    def udp_message(self, flow: udp.UDPFlow) -> None:
        msg = flow.messages[-1]
        server = flow.server_conn.address or ("?", 0)
        self._emit({"stream": "udp", "ts": msg.timestamp, "host": server[0], "port": server[1],
                    "from_client": msg.from_client, "hex": msg.content[:MAX_BODY].hex()})

    def done(self):
        if self.fh:
            self.fh.close()


addons = [KorIoTRecorder()]
