"""Offline tests for the lab tools: python -m unittest discover lab/tests"""
from __future__ import annotations

import json
import struct
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

LAB = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(LAB / "ble"))
sys.path.insert(0, str(LAB / "mitm"))

import btsnoop  # noqa: E402


def mqtt_publish(topic: str, payload: bytes) -> bytes:
    body = len(topic).to_bytes(2, "big") + topic.encode() + payload
    return bytes([0x30, len(body)]) + body


def btsnoop_file(records: list[tuple[int, bytes]]) -> bytes:
    out = b"btsnoop\x00" + struct.pack(">II", 1, 1002)
    ts = 0x00DCDDB30F2F8000 + 1_700_000_000_000_000
    for i, (flags, data) in enumerate(records):
        out += struct.pack(">IIIIq", len(data), len(data), flags, 0, ts + i * 1000) + data
    return out


class LabTests(unittest.TestCase):
    def test_mqtt_decoder(self):
        try:
            from koriot_recorder import decode_mqtt
        except ImportError:  # mitmproxy not installed
            self.skipTest("mitmproxy missing")
        pkt = mqtt_publish("smart/device/in/abc", b'{"dps":{"20":true}}')
        res = decode_mqtt(pkt + bytes([0xC0, 0x00]))
        self.assertEqual(res[0]["type"], "PUBLISH")
        self.assertEqual(res[0]["topic"], "smart/device/in/abc")
        self.assertEqual(res[0]["payload"]["json"]["dps"]["20"], True)
        self.assertEqual(res[1]["type"], "PINGREQ")

    def test_btsnoop_att_write(self):
        # LE connection complete event, then an ATT write request on handle 0x002a
        conn = bytes([0x04, 0x3E, 0x13, 0x01, 0x00]) + struct.pack("<H", 0x40) + bytes([0, 0]) + \
            bytes.fromhex("665544332211") + bytes(7)
        att = bytes([0x12]) + struct.pack("<H", 0x2A) + bytes.fromhex("aa0150")
        l2 = struct.pack("<HH", len(att), 0x0004) + att
        acl = bytes([0x02]) + struct.pack("<HH", 0x40 | (0x2 << 12), len(l2)) + l2
        events = btsnoop.Parser().parse(btsnoop_file([(3, conn), (0, acl)]))
        self.assertEqual(events[0]["peer"], "11:22:33:44:55:66")
        self.assertEqual(events[1]["op"], "write_req")
        self.assertEqual(events[1]["handle"], 0x2A)
        self.assertEqual(events[1]["value"], "aa0150")
        self.assertEqual(events[1]["dir"], "phone->dev")

    def test_bumble_bridge_log(self):
        try:
            from bumble.snoop import BtSnooper, Snooper
        except ImportError:
            self.skipTest("bumble missing")
        att = bytes([0x52]) + struct.pack("<H", 0x2A) + bytes.fromhex("aa0150")
        l2 = struct.pack("<HH", len(att), 0x0004) + att
        acl = bytes([0x02]) + struct.pack("<HH", 0x40 | (0x2 << 12), len(l2)) + l2
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "bridge-1.log"
            with path.open("wb") as fh:
                BtSnooper(fh).snoop(acl, Snooper.Direction.HOST_TO_CONTROLLER)
            ev = btsnoop.Parser().parse(path.read_bytes())[0]
        self.assertEqual((ev["op"], ev["handle"], ev["value"], ev["dir"]), ("write_cmd", 0x2A, "aa0150", "phone->dev"))

    def test_ble_differentials(self):
        with tempfile.TemporaryDirectory() as d:
            s = Path(d)
            t0 = 1_700_000_000.0
            tags = [{"type": "tag", "ts": t0, "device": "speaker", "action": "volume up"},
                    {"type": "tag", "ts": t0 + 10, "device": "speaker", "action": "volume down"},
                    {"type": "stop", "ts": t0 + 20}]
            (s / "tags.jsonl").write_text("\n".join(json.dumps(t) for t in tags))
            ble = [{"stream": "ble", "ts": t0 + 1, "proto": "att", "dir": "phone->dev", "peer": "AA:BB", "op": "write_cmd", "handle": 42, "value": "aa0150"},
                   {"stream": "ble", "ts": t0 + 11, "proto": "att", "dir": "phone->dev", "peer": "AA:BB", "op": "write_cmd", "handle": 42, "value": "aa0140"}]
            (s / "ble.jsonl").write_text("\n".join(json.dumps(b) for b in ble))
            subprocess.run([sys.executable, str(LAB / "tools" / "build_report.py"), str(s)], check=True, capture_output=True)
            rep = json.loads((s / "capture-report.json").read_text())
            self.assertEqual(rep["differentials"]["speaker"]["ble:write_cmd.h42"], {"volume up": "aa0150", "volume down": "aa0140"})

    def test_report_differentials(self):
        with tempfile.TemporaryDirectory() as d:
            s = Path(d)
            t0 = 1_700_000_000.0
            tags = [
                {"type": "tag", "ts": t0, "device": "bulb", "action": "power on"},
                {"type": "tag", "ts": t0 + 10, "device": "bulb", "action": "power off"},
                {"type": "stop", "ts": t0 + 20},
            ]
            (s / "tags.jsonl").write_text("\n".join(json.dumps(t) for t in tags))
            flows = [
                {"stream": "http", "ts": t0 + 1, "method": "POST", "host": "a1.tuyaus.com", "path": "/api.json",
                 "req": {"json": {"a": "thing.m.device.dp.publish", "dps": {"20": True}, "token": "SECRET"}},
                 "status": 200, "resp": {"json": {"success": True}}},
                {"stream": "http", "ts": t0 + 11, "method": "POST", "host": "a1.tuyaus.com", "path": "/api.json",
                 "req": {"json": {"a": "thing.m.device.dp.publish", "dps": {"20": False}, "token": "SECRET"}},
                 "status": 200, "resp": {"json": {"success": True}}},
            ]
            (s / "flows.jsonl").write_text("\n".join(json.dumps(f) for f in flows))
            subprocess.run([sys.executable, str(LAB / "tools" / "build_report.py"), str(s)], check=True,
                           capture_output=True)
            rep = json.loads((s / "capture-report.json").read_text())
            diff = rep["differentials"]["bulb"]
            self.assertEqual(diff["req:dps.20"], {"power on": True, "power off": False})
            self.assertNotIn("SECRET", (s / "capture-report.json").read_text())
            self.assertIn("dps.20", (s / "capture-report.md").read_text())


if __name__ == "__main__":
    unittest.main()


def test_recorder_decodes_compressed_bodies():
    import gzip, importlib, sys, types
    # mitmproxy is not needed for this helper: stub the imports the module makes
    try:
        import mitmproxy  # noqa: F401  (real one available)
    except ImportError:
        root = types.ModuleType("mitmproxy")
        for sub in ("ctx", "http", "tcp", "udp"):
            m = types.ModuleType("mitmproxy." + sub)
            for cls in ("HTTPFlow", "TCPFlow", "UDPFlow"):
                setattr(m, cls, object)
            setattr(root, sub, m)
            sys.modules["mitmproxy." + sub] = m
        sys.modules["mitmproxy"] = root
    sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "mitm"))
    rec = importlib.import_module("koriot_recorder")
    body = json.dumps({"thingList": [{"itemData": {"deviceid": "1000abcdef", "devicekey": "k" * 36}}]}).encode()

    class Msg:
        raw_content = gzip.compress(body)
        def get_content(self, strict=False):
            return gzip.decompress(self.raw_content)

    out = rec._body(rec._content(Msg()), rec.MAX_HTTP_BODY)
    assert out["json"]["thingList"][0]["itemData"]["deviceid"] == "1000abcdef"
    big = rec._body(b"x" * (rec.MAX_HTTP_BODY + 10), rec.MAX_HTTP_BODY)
    assert big["truncated"] is True
