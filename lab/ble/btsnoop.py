#!/usr/bin/env python3
"""Parse an Android btsnoop_hci.log into KorIoT JSONL events.

Extracts what matters for re-implementing a Bluetooth device:
  * BLE ATT traffic (writes, reads, notifications/indications) with handles
  * Classic L2CAP channels by PSM, including RFCOMM (SPP) payloads, AVCTP
    (AVRCP: volume/media keys) and anything vendor-specific
  * Connection events with the peer address

    python lab/ble/btsnoop.py btsnoop_hci.log --session lab/captures/x \
        --clock-offset 0.42

--clock-offset is (host_time - phone_time) in seconds; pull_btsnoop.sh
measures it so BLE events line up with the tagger timeline.
"""
from __future__ import annotations

import argparse
import json
import struct
from pathlib import Path

BTSNOOP_EPOCH_DELTA_US = 0x00DCDDB30F2F8000  # microseconds from year 0 to 1970

ATT_OPS = {
    0x01: "error", 0x02: "mtu_req", 0x03: "mtu_rsp", 0x08: "read_by_type_req", 0x09: "read_by_type_rsp",
    0x0A: "read_req", 0x0B: "read_rsp", 0x10: "read_by_group_req", 0x11: "read_by_group_rsp",
    0x12: "write_req", 0x13: "write_rsp", 0x1B: "notify", 0x1D: "indicate", 0x1E: "confirm",
    0x52: "write_cmd", 0xD2: "signed_write_cmd",
}
PSM_NAMES = {0x0001: "sdp", 0x0003: "rfcomm", 0x0017: "avctp(avrcp)", 0x0019: "avdtp(a2dp)",
             0x001B: "avctp-browse", 0x001F: "att(classic)"}


class Parser:
    def __init__(self, clock_offset: float = 0.0):
        self.offset = clock_offset
        self.frag: dict[int, bytearray] = {}
        self.frag_len: dict[int, int] = {}
        self.cid_psm: dict[tuple[int, int], int] = {}  # (handle, cid) -> psm
        self.pending: dict[int, int] = {}  # source cid in conn req -> psm
        self.peers: dict[int, str] = {}
        self.events: list[dict] = []

    def emit(self, ts: float, rec: dict) -> None:
        rec["stream"] = "ble"
        rec["ts"] = ts + self.offset
        self.events.append(rec)

    def hci_event(self, ts: float, data: bytes) -> None:
        if len(data) < 2:
            return
        code = data[0]
        params = data[2:]
        if code == 0x3E and params and params[0] in (0x01, 0x0A) and len(params) >= 11:  # LE (enhanced) conn complete
            status, handle = params[1], struct.unpack_from("<H", params, 2)[0] & 0x0FFF
            addr = ":".join(f"{b:02X}" for b in reversed(params[6:12]))
            if status == 0:
                self.peers[handle] = addr
                self.emit(ts, {"event": "le_connected", "handle": handle, "peer": addr})
        elif code == 0x03 and len(params) >= 9:  # classic connection complete
            status, handle = params[0], struct.unpack_from("<H", params, 1)[0] & 0x0FFF
            addr = ":".join(f"{b:02X}" for b in reversed(params[3:9]))
            if status == 0:
                self.peers[handle] = addr
                self.emit(ts, {"event": "connected", "handle": handle, "peer": addr})
        elif code == 0x05 and len(params) >= 3:
            handle = struct.unpack_from("<H", params, 1)[0] & 0x0FFF
            self.emit(ts, {"event": "disconnected", "handle": handle, "peer": self.peers.get(handle)})

    def acl(self, ts: float, data: bytes, sent: bool) -> None:
        if len(data) < 4:
            return
        hf, length = struct.unpack_from("<HH", data, 0)
        handle, pb = hf & 0x0FFF, (hf >> 12) & 0x3
        payload = data[4:4 + length]
        if pb == 0x1:  # continuation fragment
            if handle not in self.frag:
                return
            self.frag[handle] += payload
        else:
            if len(payload) < 4:
                return
            self.frag[handle] = bytearray(payload)
            self.frag_len[handle] = struct.unpack_from("<H", payload, 0)[0] + 4
        buf = self.frag[handle]
        if len(buf) < self.frag_len.get(handle, 1 << 30):
            return
        del self.frag[handle]
        l2len, cid = struct.unpack_from("<HH", buf, 0)
        self.l2cap(ts, handle, cid, bytes(buf[4:4 + l2len]), sent)

    def l2cap(self, ts: float, handle: int, cid: int, body: bytes, sent: bool) -> None:
        direction = "phone->dev" if sent else "dev->phone"
        peer = self.peers.get(handle)
        if cid == 0x0004 and body:  # BLE ATT
            op = body[0]
            rec = {"proto": "att", "dir": direction, "peer": peer, "op": ATT_OPS.get(op, hex(op))}
            if op in (0x12, 0x52, 0x1B, 0x1D, 0x0A) and len(body) >= 3:
                rec["handle"] = struct.unpack_from("<H", body, 1)[0]
                rec["value"] = body[3:].hex()
            elif op == 0x0B:
                rec["value"] = body[1:].hex()
            else:
                rec["raw"] = body.hex()
            self.emit(ts, rec)
        elif cid == 0x0001 and len(body) >= 4:  # classic signalling: track PSMs
            i = 0
            while i + 4 <= len(body):
                code, _ident, slen = body[i], body[i + 1], struct.unpack_from("<H", body, i + 2)[0]
                p = body[i + 4:i + 4 + slen]
                if code == 0x02 and len(p) >= 4:  # connection request: psm, source cid
                    psm, scid = struct.unpack_from("<HH", p, 0)
                    self.pending[scid] = psm
                    self.cid_psm[(handle, scid)] = psm
                elif code == 0x03 and len(p) >= 8:  # connection response: dcid, scid, result
                    dcid, scid, result = struct.unpack_from("<HHH", p, 0)
                    if result == 0 and scid in self.pending:
                        self.cid_psm[(handle, dcid)] = self.pending[scid]
                i += 4 + slen
        elif cid >= 0x0040:
            psm = self.cid_psm.get((handle, cid))
            name = PSM_NAMES.get(psm, f"psm:{psm:#06x}" if psm else "unknown")
            if psm == 0x0019:
                return  # A2DP audio stream: noise
            rec = {"proto": name, "dir": direction, "peer": peer, "cid": cid}
            if psm == 0x0003:
                rf = rfcomm_payload(body)
                if rf is None:
                    return
                rec["dlci"], rec["value"] = rf
                if not rec["value"]:
                    return
            else:
                rec["value"] = body.hex()
            self.emit(ts, rec)

    def parse(self, raw: bytes) -> list[dict]:
        if raw[:8] != b"btsnoop\x00":
            raise SystemExit("not a btsnoop file")
        _version, datalink = struct.unpack_from(">II", raw, 8)
        i = 16
        while i + 24 <= len(raw):
            _orig, incl, flags, _drops, tsus = struct.unpack_from(">IIIIq", raw, i)
            data = raw[i + 24:i + 24 + incl]
            i += 24 + incl
            ts = (tsus - BTSNOOP_EPOCH_DELTA_US) / 1e6
            sent = not (flags & 1)
            if datalink == 1002:  # H4: first byte is the packet type
                if not data:
                    continue
                ptype, data = data[0], data[1:]
            else:
                ptype = 0x02 if not (flags & 2) else 0x04
            if ptype == 0x02:
                self.acl(ts, data, sent)
            elif ptype == 0x04:
                self.hci_event(ts, data)
        return self.events


def rfcomm_payload(frame: bytes):
    """Return (dlci, payload hex) for RFCOMM UIH frames carrying data."""
    if len(frame) < 4:
        return None
    addr, ctrl = frame[0], frame[1]
    dlci = addr >> 2
    if (ctrl & ~0x10) != 0xEF or dlci == 0:  # only UIH data frames on data channels
        return None
    i = 2
    length = frame[i] >> 1
    if not frame[i] & 1:
        length |= frame[i + 1] << 7
        i += 1
    i += 1
    if ctrl & 0x10:  # PF set on UIH -> credit byte
        i += 1
    return dlci, frame[i:i + length].hex()


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("log", nargs="+", help="one or more btsnoop logs (e.g. btsnoop_hci.log and .log.last)")
    ap.add_argument("--session", required=True)
    ap.add_argument("--clock-offset", type=float, default=0.0)
    args = ap.parse_args()
    events = []
    for log in args.log:
        try:
            events += Parser(args.clock_offset).parse(Path(log).read_bytes())
        except SystemExit as exc:
            print(f"skipping {log}: {exc}")
    seen, unique = set(), []
    for ev in sorted(events, key=lambda e: e["ts"]):
        key = json.dumps(ev, sort_keys=True)
        if key not in seen:
            seen.add(key)
            unique.append(ev)
    events = unique
    out = Path(args.session)
    out.mkdir(parents=True, exist_ok=True)
    with (out / "ble.jsonl").open("w", encoding="utf-8") as fh:
        for e in events:
            fh.write(json.dumps(e) + "\n")
    print(f"{len(events)} events -> {out / 'ble.jsonl'}")


if __name__ == "__main__":
    main()
