"""Synthetic ranges and response headers through actual Python RemoteMedia."""
import asyncio
import json
import re
from pathlib import Path
from types import SimpleNamespace

import httpx
from fastapi import HTTPException
from core.remote_media import RemoteMedia


validations = []


def validate(name, status=200, headers=None, size=0, requested_range=""):
    headers = {"content-type": "audio/flac", **(headers or {})}
    response = httpx.Response(status, headers=httpx.Headers(headers, encoding="utf-8"))
    source = RemoteMedia(None, "synthetic-song", "synthetic-revision", size, "FLAC")
    case = {"name": name, "status": status, "headers": headers, "size": size, "range": requested_range}
    try:
        source.validate(response, requested_range)
        # The actual OriginalResponse.chunks chooses this body limit after
        # validate succeeds; validate itself deliberately returns None.
        if "content-length" in response.headers:
            expected = int(response.headers["content-length"])
        elif status == 206:
            bounds = re.fullmatch(r"bytes (\d+)-(\d+)/(\d+)", response.headers["content-range"])
            expected = int(bounds[2]) - int(bounds[1]) + 1
        else:
            expected = size or -1
        case["expected_body"] = expected
    except HTTPException as error:
        case["error"] = {"status": error.status_code, "message": error.detail}
    except Exception as error:
        case["python_error"] = type(error).__name__
    validations.append(case)


validate("full_unknown")
validate("full_known_without_length", size=4)
validate("full_length", headers={"content-length": "4"}, size=4)
validate("zero_length", headers={"content-length": "0"})
validate("leading_zero_length", headers={"content-length": "0004"}, size=4)
validate("range_ignored_full_body", headers={"content-length": "4"}, size=4, requested_range="bytes=1-2")
for mime in ("audio/", "AuDiO/FLAC; bitrate=lossless", "application/octet-stream", "application/ogg"):
    validate("mime_" + mime, headers={"content-type": mime})
for mime in ("", "audio", " audio/flac", "text/html", "application/json", "application/octet-stream "):
    validate("bad_mime_" + mime, headers={"content-type": mime})
for encoding in ("identity", "Identity", "gzip", "", "identity, gzip"):
    validate("encoding_" + encoding, headers={"content-encoding": encoding})
for length in ("", "-1", "+4", "4.0", " 4", "4 ", "1_000", str(16 << 30), str((16 << 30) + 1), "9" * 40, "٤", "⁴"):
    validate("length_" + length, headers={"content-length": length})
validate("full_changed_size", headers={"content-length": "3"}, size=4)
for status in (206, 301, 302, 401, 404, 416, 500):
    validate("status_" + str(status), status=status)
for name, value, request in (
    ("exact", "bytes 1-2/4", "bytes=1-2"),
    ("open", "bytes 1-3/4", "bytes=1-"),
    ("suffix", "bytes 2-3/4", "bytes=-2"),
    ("suffix_larger", "bytes 0-3/4", "bytes=-10"),
    ("clamped", "bytes 1-3/4", "bytes=1-99"),
    ("no_request", "bytes 1-2/4", ""),
    ("missing", "", "bytes=1-2"),
    ("unknown_total", "bytes 1-2/*", "bytes=1-2"),
    ("bad_unit", "Bytes 1-2/4", "bytes=1-2"),
    ("extra_space", "bytes  1-2/4", "bytes=1-2"),
    ("trailing", "bytes 1-2/4 ", "bytes=1-2"),
    ("reversed", "bytes 2-1/4", "bytes=2-1"),
    ("past_end", "bytes 1-4/4", "bytes=1-4"),
    ("wrong_returned_range", "bytes 0-1/4", "bytes=1-2"),
    ("zero_total", "bytes 0-0/0", "bytes=0-0"),
    ("unicode_decimal", "bytes ١-٢/٤", "bytes=1-2"),
    ("large_total_small_body", "bytes 0-0/999999999999999999999999", "bytes=0-0"),
):
    validate("partial_" + name, 206, {"content-range": value}, requested_range=request)
validate("partial_known_size", 206, {"content-range": "bytes 1-2/4", "content-length": "2"}, 4, "bytes=1-2")
validate("partial_changed_total", 206, {"content-range": "bytes 1-2/5"}, 4, "bytes=1-2")
validate("partial_changed_length", 206, {"content-range": "bytes 1-2/4", "content-length": "3"}, 4, "bytes=1-2")
validate("partial_zero_length", 206, {"content-range": "bytes 1-2/4", "content-length": "0"}, 4, "bytes=1-2")
validate("partial_bad_request_direct_validate", 206, {"content-range": "bytes 1-2/4"}, 4, "not-a-range")
validate("partial_body_over_absolute_cap", 206,
         {"content-range": f"bytes 0-{16 << 30}/{(16 << 30) + 1}"},
         requested_range=f"bytes=0-{16 << 30}")


async def range_case(value):
    calls = []

    def respond(request):
        calls.append(request.headers.get("range", ""))
        return httpx.Response(200, headers={"content-type": "audio/flac"}, content=b"")

    adapter = SimpleNamespace(url="http://synthetic.invalid", transport=httpx.MockTransport(respond),
                              _parameters=lambda values: values)
    source = RemoteMedia(adapter, "synthetic-song", "synthetic-revision", 0, "FLAC")
    scope = {"type": "http", "method": "HEAD", "path": "/synthetic", "headers": [(b"range", value.encode("utf-8"))],
             "asgi": {"version": "3.0", "spec_version": "2.4"}}
    emitted = []

    async def receive():
        return {"type": "http.disconnect"}

    async def send(message):
        emitted.append(message["type"])

    case = {"value": value}
    try:
        await source.response()(scope, receive, send)
        case["accepted"] = True
    except HTTPException as error:
        case["error"] = {"status": error.status_code, "message": error.detail}
    case["upstream_ranges"] = calls
    return case


async def main():
    ranges = ["", "bytes=0-0", "bytes=1-", "bytes=-1", "bytes=99-1", "bytes=-0",
              "bytes=01-002", "bytes=0-" + "9" * 92, "bytes=0-" + "9" * 93,
              "bytes=-", "bytes=", "Bytes=0-1", " bytes=0-1", "bytes=0-1 ",
              "bytes=0-1,2-3", "bytes=+1-2", "bytes=1.0-2", "bytes=١-٢"]
    output = {"validations": validations, "ranges": [await range_case(value) for value in ranges]}
    path = Path(__file__).resolve().parents[1] / "remote_media_fixture.json"
    path.write_text(json.dumps(output, ensure_ascii=False, separators=(",", ":")) + "\n", encoding="utf-8")
    print(json.dumps({"validation_cases": len(validations), "range_cases": len(ranges)}))


asyncio.run(main())
