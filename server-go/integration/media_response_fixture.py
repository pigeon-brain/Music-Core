"""Generate synthetic media contracts from the installed Python Core dependencies.

Run with the Core venv from the repository root. No library, account, or music
file is read. The resulting fixture is consumed by Go's response tests.
"""
import asyncio
import base64
import hashlib
import importlib.metadata
import json
import os
from pathlib import Path
import random
import tempfile
import sys
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from starlette.responses import FileResponse
from core.media import issue_ticket


async def response(path, method, headers):
    messages = []
    async def send(message):
        messages.append(message)
    async def receive():
        return {"type": "http.request", "body": b""}
    await FileResponse(path, media_type="audio/flac", headers={
        "Cache-Control": "private, no-store", "Referrer-Policy": "no-referrer",
    })({"type": "http", "method": method, "headers": [
        (name.lower().encode("ascii"), value.encode("latin-1")) for name, value in headers.items()
    ], "extensions": {}}, receive, send)
    start = next(message for message in messages if message["type"] == "http.response.start")
    body = b"".join(message.get("body", b"") for message in messages)
    # ASGI HTTP servers suppress HEAD bodies, including PlainTextResponse errors.
    if method == "HEAD":
        body = b""
    return {"status": start["status"], "headers": {
        name.decode(): value.decode() for name, value in start["headers"]
    }, "body": base64.b64encode(body).decode()}


async def generate():
    content = bytes(range(64))
    ranges = ["", "garbage", "items=0-1", "bytes=", "bytes=-", "bytes=bad",
        "bytes=0-", "bytes=-1", "bytes=-0", "bytes=-64", "bytes=-65", "bytes=64-",
        "bytes=0-0", "bytes=0-63", "bytes=0-64", "bytes=2-1", "bytes=2-0",
        "bytes=0-1,7-9", "bytes=7-9,0-1", "bytes=0-1,2-3", "bytes=0-9,2-3",
        "bytes=0-63,0-63", "bytes=0-1,64-65", "bytes=bad,0-1", "bytes=0-1,-",
        "bytes=+1-+3", "bytes=1_0-1_2", "bytes=1__0-12", "bytes=0--1",
        "bytes=--1", "bytes=-99999999999999999999999", "bytes=9999999999999999999999-",
        " BYTES = 0 - 3 ", "bytes=" + ",".join(["0-0"] * 101)]
    randomizer = random.Random(409)
    ranges.extend("bytes=" + ",".join(f"{randomizer.randrange(70)}-{randomizer.randrange(70)}"
        for _ in range(randomizer.randrange(1, 5))) for _ in range(40))
    cases = []
    with tempfile.TemporaryDirectory(prefix="musiccore-media-contract-") as temporary:
        path = Path(temporary) / "original.flac"
        path.write_bytes(content)
        os.utime(path, ns=(1700000000123456700, 1700000000123456700))
        stat = path.stat()
        whole = await response(path, "GET", {})
        requests = [{"Range": value} for value in ranges]
        requests.extend([{}, {"If-None-Match": whole["headers"]["etag"]},
            {"If-Match": '"wrong"'}, {"If-Modified-Since": whole["headers"]["last-modified"]}])
        requests.extend({"Range": "bytes=1-3", "If-Range": value} for value in
            [whole["headers"]["etag"], whole["headers"]["last-modified"], '"wrong"', ""])
        for index, headers in enumerate(requests):
            for method in ("GET", "HEAD"):
                cases.append({"name": f"request-{index}-{method}", "method": method,
                    "request_headers": headers, "result": await response(path, method, headers)})
        etags = []
        for timestamp in [0, 100, 123456700, 1700000000000000000, 1700000000999999900,
                          1700000000123456700, 2147483647999999900]:
            os.utime(path, ns=(timestamp, timestamp))
            actual = path.stat()
            result = await response(path, "HEAD", {})
            etags.append({"mtime_ns": actual.st_mtime_ns, "etag": result["headers"]["etag"]})
    with patch("core.media.time.time", return_value=2000000000):
        ticket = issue_ticket("synthetic-media-secret", "synthetic-asset", "synthetic-auth",
            playback={"session": "synthetic-session", "generation": 3, "playback": "current"},
            revision="synthetic-revision")
    return {"starlette_version": importlib.metadata.version("starlette"),
        "starlette_source_sha256": hashlib.sha256(Path(__import__("starlette.responses", fromlist=["x"]).__file__).read_bytes()).hexdigest(),
        "content": base64.b64encode(content).decode(), "mtime_ns": stat.st_mtime_ns,
        "etags": etags, "python_ticket": ticket, "cases": cases}


if __name__ == "__main__":
    target = Path(__file__).resolve().parents[1] / "media_response_fixture.json"
    target.write_text(json.dumps(asyncio.run(generate()), ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print("Synthetic Python media fixture generated")
