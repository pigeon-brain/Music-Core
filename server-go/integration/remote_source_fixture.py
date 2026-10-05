"""Public synthetic credentials only. Never load configured settings or a DB."""
import argparse
import base64
import copy
import hashlib
import json
import struct
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from cryptography.hazmat.primitives import hashes, hmac
from cryptography.hazmat.primitives.ciphers import Cipher, algorithms, modes
from fastapi import HTTPException

from core.media import resolve_playable
from core.models import Library, RemoteAsset, RemoteSource
from core.remote_sources import RemoteSources, source_url


SECRET = "public-fixture-core-secret-遠隔"
LIBRARY = "00000000-0000-4000-8000-000000000001"


def build():
    service = RemoteSources(None, SECRET)
    cases, urls = [], []
    source = {"library_id": LIBRARY, "kind": "navidrome", "url": "https://media.example.test/music",
              "username": "synthetic-listener", "enabled": True}
    asset = {"id": "asset", "library_id": LIBRARY, "status": "available", "size": "1234", "tags": {"codec": "FLAC"}}
    remote = {"source_id": LIBRARY, "external_id": "public-song", "revision": "synthetic-revision"}

    def credential(payload, name, timestamp=1700000000):
        iv = hashlib.sha256(name.encode()).digest()[:16]
        with patch("cryptography.fernet.os.urandom", return_value=iv):
            return service.cipher.encrypt_at_time(payload, timestamp).decode()

    def add(name, *, password="public-fixture-password", payload=None, token=None, secret=SECRET,
            source_changes=None, asset_changes=None, library_status="available", native_status=None):
        row = copy.deepcopy(source)
        row.update(source_changes or {})
        if token is None:
            payload = json.dumps([LIBRARY, password]).encode() if payload is None else payload
            token = credential(payload, name)
        row["credential"] = token
        track = copy.deepcopy(asset)
        track.update(asset_changes or {})

        class DB:
            def get(self, model, identity):
                values = {RemoteAsset: remote, RemoteSource: row, Library: {"status": library_status}}
                return SimpleNamespace(**values[model])

        case = {"name": name, "secret": secret, "source": row, "asset": track,
                "remote": remote, "library_status": library_status}
        try:
            result = resolve_playable(SimpleNamespace(**track), DB(), RemoteSources(None, secret))
            case["status"] = 200
            case["expected"] = {"base": result.adapter.url, "username": result.adapter.username,
                                "password": result.adapter.password, "external_id": result.external_id,
                                "revision": result.revision, "size": result.size, "codec": result.codec}
        except HTTPException as error:
            case["status"], case["detail"] = error.status_code, error.detail
        if native_status is not None:
            case["native_status"] = native_status
        cases.append(case)

    for index, password in enumerate(["public-password", " 암호🎵e\u0301\"\\\n ", "\x00", "🎵" * 4096]):
        add(f"password-{index}", password=password)
    add("empty-decrypted-password", password="") # adapter does not re-run seal's length check.
    add("changed-installation-key", secret=SECRET + "-changed")
    add("changed-domain", token=RemoteSources(None, "different-public-secret").seal(LIBRARY, "public-password"))
    add("wrong-library-binding", payload=json.dumps(["another-library", "public-password"]).encode())
    for name, payload in [("not-json", b"invalid"), ("empty-array", b"[]"), ("three-values", b'["a","b","c"]'),
                          ("null", b"null"), ("invalid-unicode", b"[\xff]"),
                          ("missing-password", json.dumps([LIBRARY]).encode())]:
        add(name, payload=payload)
    add("nonstring-password", payload=json.dumps([LIBRARY, None]).encode(), native_status=409)
    add("dict-unpacking-unsupported", payload=json.dumps({LIBRARY: 1, "public-password": 2}).encode(), native_status=409)
    add("disabled-before-credential", token="invalid", source_changes={"enabled": False})
    add("disabled", source_changes={"enabled": False})
    for status in ["missing", "changed", "unavailable"]:
        add(f"asset-{status}", asset_changes={"status": status})
    for status in ["unavailable", "not_scanned", "scanning", "error"]:
        add(f"library-{status}", library_status=status)
    add("source-library-mismatch", asset_changes={"library_id": "another-library"}, native_status=409)
    add("unsupported-kind", source_changes={"kind": "future-provider"}, native_status=503)
    add("codec-missing", asset_changes={"tags": {}})
    add("codec-null", asset_changes={"tags": {"codec": None}})
    add("size-zero", asset_changes={"size": "0"})
    add("expired-no-ttl", token=credential(json.dumps([LIBRARY, "public-password"]).encode(), "old", 0))
    add("future-no-ttl", token=credential(json.dumps([LIBRARY, "public-password"]).encode(), "future", 4102444800))
    valid = credential(json.dumps([LIBRARY, "public-password"]).encode(), "wire")
    binary = bytearray(base64.urlsafe_b64decode(valid))
    for index in [0, 10, 30, len(binary)-1]:
        altered = bytearray(binary)
        altered[index] ^= 1
        add(f"tamper-{index}", token=base64.urlsafe_b64encode(altered).decode())
    for name, token in [("truncated", valid[:-9]), ("invalid-base64", "!"), ("newlines", "\n"+valid+"\r\n"),
                        ("ignored-junk", "!"+valid+"!"), ("surplus-padding", valid+"===="),
                        ("embedded-padding", valid[:1]+"="+valid[1:])]:
        add(name, token=token, native_status=409 if name == "embedded-padding" else None)

    # Authenticated malformed inputs exercise known edge cases in the pinned
    # dependency. Only the test generator constructs these deliberately invalid
    # envelopes; production uses VerifyAndDecrypt and never implements AES/HMAC.
    key = base64.urlsafe_b64decode(service._cipher_key)

    def signed(body):
        mac = hmac.HMAC(key[:16], hashes.SHA256())
        mac.update(body)
        return base64.urlsafe_b64encode(body + mac.finalize()).decode()

    add("signed-short-envelope", token=signed(b"\x80" + struct.pack(">Q", 0)))
    payload = json.dumps([LIBRARY, "public-padding-test"]).encode()
    payload += b" " * ((15-len(payload)) % 16)
    iv = b"\x01" * 16
    encryptor = Cipher(algorithms.AES(key[16:]), modes.CBC(iv)).encryptor()
    ciphertext = encryptor.update(payload + b"\x11" * 17) + encryptor.finalize()
    add("signed-padding-17", token=signed(b"\x80" + struct.pack(">Q", 0) + iv + ciphertext))

    url_inputs = ["https://MEDIA.example.test/", "HTTP://Media.example.test:80/music///", "https://media.example.test:443/music",
                  "http://media.example.test:0", "https://media.example.test:00444/path", " https://media.example.test/music ",
                  "\u00a0https://media.example.test/한글/\u00a0", "https://media.example.test/path%2fcase/%2F/", "https://media.example.test/path with space",
                  "https://[::1]:443/music/", "https://[FE80::ABCD%25ETH0]:444/path", "https://İΣ.example.test/music",
                  "https://media.example.test?", "https://media.example.test/#", "https://media.example.test:",
                  "https://media.example.test?secret=x", "https://media.example.test/#part", "https://user@media.example.test",
                  "https://user:password@media.example.test", "https://@media.example.test", "https://media.example.test\\path",
                  "https://media.example.test/\n", "\thttps://media.example.test", "https://media.example.test/\x00",
                  "ftp://media.example.test", "//media.example.test", "http:media.example.test", "https://", "https://[broken",
                  "https://media.example.test:65536", "https://media.example.test:-1", "https://media.example.test:abc",
                  "https://media.example.test:65535", "https://media.example.test/a/../b", "https://media.example.test/%GG",
                  "https://%65xample.test/path", "https://media.example.test/\x7f"]
    for index, value in enumerate(url_inputs):
        case = {"name": f"url-{index}", "value": value}
        try:
            case["expected"] = source_url(value)
        except ValueError:
            case["invalid"] = True
        if value in url_inputs[-3:]:
            case["unsupported"] = True # net/http cannot represent these URLs.
        urls.append(case)
    return {"cases": cases, "urls": urls}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, default=Path(__file__).resolve().parents[1] / "remote_source_fixture.json")
    args = parser.parse_args()
    data = build()
    args.out.write_text(json.dumps(data, ensure_ascii=True, separators=(",", ":")) + "\n", encoding="utf-8")
    print(json.dumps({"registry_cases": len(data["cases"]), "url_cases": len(data["urls"])}))


if __name__ == "__main__":
    main()
