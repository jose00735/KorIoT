import importlib.util
import json
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location("build_report", ROOT / "tools" / "build_report.py")
br = importlib.util.module_from_spec(spec)
spec.loader.exec_module(br)


def test_finds_passwords_in_cipher_plaintext():
    found = set()
    br.find_passwords([{"type": "crypto", "input_text": json.dumps({"email": "a@b.c", "password": "Hunter2!x"})},
                       {"body": "user=a&pwd=s3cr3tValue&x=1"}], found)
    assert found == {"Hunter2!x", "s3cr3tValue"}


def test_report_never_contains_password(tmp_path):
    pw = "Very\"Secret1"
    rows = [{"type": "crypto", "op": "Cipher.doFinal", "input_text": json.dumps({"password": pw}), "ts": 1},
            {"type": "crypto", "op": "decrypt", "output_text": pw, "ts": 2}]
    (tmp_path / "frida.jsonl").write_text("\n".join(json.dumps(r) for r in rows))
    (tmp_path / "tags.jsonl").write_text(json.dumps({"type": "tag", "name": "login", "ts": 0}) + "\n"
                                         + json.dumps({"type": "stop", "ts": 10}))
    subprocess.run([sys.executable, str(ROOT / "tools" / "build_report.py"), str(tmp_path)], check=True,
                   capture_output=True)
    for f in ("capture-report.md", "capture-report.json"):
        text = (tmp_path / f).read_text()
        assert pw not in text and json.dumps(pw)[1:-1] not in text
