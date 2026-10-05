"""Generate pure quality contracts from actual Python models/service, no server.

Run from the repository root with python -B -m server-go.integration.playback_quality_fixture.
The only database is an in-memory SQLite stream_preferences table.
"""
from copy import deepcopy
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from pydantic import ValidationError

from fastapi import HTTPException
from sqlalchemy import create_engine
from sqlalchemy.orm import Session

from core.models import StreamPreference
from core.stream_quality import Context, Preferences, QualityService, decide

PROFILE = "12345678-1234-5678-abcd-1234567890ab"
OTHER = "87654321-4321-8765-abcd-1234567890ab"
decisions = []
preferences = []
for value in ({}, {"mode": "original"}, {"custom_kbps": 128.0}, {"metered_kbps": 192.0},
              {"metered_kbps": False}, {"bluetooth_kbps": 0}, {"custom_kbps": 0},
              {"mode": None}, {"mode": "bad"}, {"metered_kbps": "192"},
              {"metered_kbps": True}, {"extra": 1}, None):
    case = {"input": value}
    try:
        case["expected"] = Preferences.model_validate(value).model_dump(mode="json")
    except ValidationError:
        case["invalid"] = True
    preferences.append(case)


def decision(name, tags, prefs=None, context=None, override=None, size="12000000"):
    selected = Preferences.model_validate(prefs or {})
    normalized = Context.model_validate({"profile_id": PROFILE, **context}) if context is not None else None
    case = {"name": name, "asset": {"tags": tags, "size": size},
            "preferences": selected.model_dump(mode="json"),
            "context": normalized.model_dump(mode="json") if normalized else None,
            "override": override or 0}
    try:
        case["expected"] = decide(SimpleNamespace(tags=tags, size=size), selected, normalized, override)
    except HTTPException as error:
        case["error_status"], case["error_detail"] = error.status_code, error.detail
    decisions.append(case)


for mode in ("auto", "original", "custom"):
    for network in ("unknown", "metered", "unmetered"):
        for route, verified in (("unknown", False), ("bluetooth", False), ("bluetooth", True), ("usb", True)):
            for bitrate in (0, 128000, 192000, 320000, 900000):
                decision(f"{mode}/{network}/{route}/{verified}/{bitrate}",
                         {"codec": "FLAC", "sample_rate": 96000, "bit_depth": 24,
                          "channels": 6, "duration": 120, "bitrate": bitrate},
                         {"mode": mode}, {"network": network, "route": route, "route_verified": verified})
for cap in (8, 63, 64, 95, 96, 127, 128, 159, 160, 191, 192, 255, 256, 319, 320, 100000):
    for rate in (8000, 16000, 22050, 32000, 44100, 192000):
        decision(f"adapter cap/{cap}/{rate}",
                 {"codec": "PCM", "sample_rate": rate, "duration": 30, "channels": 1},
                 {"metered_kbps": 0}, {"max_stream_kbps": cap})
for max_rate, os_rate, verified in ((48000, None, True), (96000, 44100, True), (44100, 48000, True),
                                    (48000, 44100, False), (None, 48000, True)):
    for depth in (None, 0, 16, 24, 32):
        decision(f"PCM ceiling/{max_rate}/{os_rate}/{verified}/{depth}",
                 {"codec": "FLAC", "sample_rate": 192000, "bit_depth": depth, "duration": 30},
                 {"metered_kbps": 0}, {"max_sample_rate": max_rate, "os_sample_rate": os_rate,
                                       "route_verified": verified})
for bitrate in (127500, 128500, 129500, 0, None):
    decision(f"round half-even/{bitrate}", {"bitrate": bitrate}, {"mode": "original"})
decision("unknown duration and tags", {}, context={})
decision("codec header override beats embedded-cover estimate",
         {"codec": "MP3", "sample_rate": 44100, "duration": 30}, context={}, override=128000)
decision("zero header override falls through", {"codec": "MP3", "sample_rate": 44100, "duration": 30}, context={}, override=0)
decision("explicit network preference", {"bitrate": 900000, "sample_rate": 44100},
         {"network_mode": "unmetered"}, {"network": "metered"})
decision("bluetooth codec metadata supplies no cap", {"bitrate": 900000, "sample_rate": 44100},
         {"metered_kbps": 0, "bluetooth_kbps": 0},
         {"route": "bluetooth", "route_verified": True, "bluetooth_codec": "LDAC",
          "bluetooth_sample_rate": 96000, "bluetooth_bit_depth": 24})

operations = [
    {"session": "first", "generation": 1, "playback": "song-a", "at": 1000, "context": {"profile_id": PROFILE, "network": "metered"}},
    {"session": "first", "generation": 1, "playback": "song-a", "at": 1001, "stream": {"profile": None, "start": 3}},
    {"session": "first", "generation": 1, "playback": "song-b", "at": 1002, "read": True},
    {"session": "first", "generation": 1, "playback": "song-b", "at": 1003, "context": {"profile_id": PROFILE, "network": "unmetered"}},
    {"session": "first", "generation": 1, "playback": "song-b", "at": 1004, "stream": {"profile": {"codec": "mp3", "kbps": 128}, "start": 0}},
    {"session": "first", "generation": 2, "playback": "song-b", "at": 1005, "read": True},
    {"session": "second", "generation": 1, "playback": "song-b", "at": 1006, "read": True},
    {"session": "first", "generation": 1, "playback": "song-b", "at": 1123.999, "read": True},
    {"session": "first", "generation": 1, "playback": "song-b", "at": 1124, "read": True},
    {"session": "second", "generation": 1, "playback": "song-c", "at": 1124, "stream": {}},
    {"session": "first", "generation": 1, "playback": "song-b", "at": 1125, "read": True},
    {"session": "second", "generation": 1, "playback": "song-c", "at": 1243, "context": {"profile_id": OTHER}},
    {"session": "second", "generation": 1, "playback": "song-c", "at": 1244, "read": True},
    {"session": "second", "generation": 1, "playback": "song-c", "at": 1363, "read": True},
]
runtime_service = QualityService()
for operation in operations:
    row = SimpleNamespace(id=operation["session"], output_generation=operation["generation"], playback_id=operation["playback"])
    context = Context.model_validate(operation["context"]) if "context" in operation else None
    if context:
        operation["context"] = context.model_dump(mode="json")
    with patch("core.stream_quality.time.monotonic", return_value=operation["at"]):
        if not operation.get("read"):
            runtime_service.remember(row, context, deepcopy(operation.get("stream")))
        expected = deepcopy(runtime_service.runtime(row))
        expected.pop("at", None)
        if expected.get("stream", {}).get("playback_id") != row.playback_id:
            expected.pop("stream", None)
        operation["expected"] = expected

engine = create_engine("sqlite://")
StreamPreference.__table__.create(engine)
views = []
service_decisions = []
with Session(engine) as db:
    db.add(StreamPreference(owner_id="user", profile_id=PROFILE, version=7, preferences={"mode": "custom", "custom_kbps": 128}))
    db.add(StreamPreference(owner_id="user", profile_id=OTHER, version=3, preferences={"mode": "original"}))
    db.commit()
    for name, owner, output, context, stream, playback in (
        ("default empty", "user", None, None, None, "a"),
        ("output profile", "user", PROFILE, None, None, "a"),
        ("context overrides output", "user", OTHER, {"profile_id": PROFILE}, {"profile": None}, "a"),
        ("owner isolation", "other", PROFILE, {"profile_id": PROFILE}, None, "a"),
        ("stale playback hides stream", "user", PROFILE, {"profile_id": OTHER}, {"profile": {"codec": "mp3"}}, "b"),
    ):
        service = QualityService()
        row = SimpleNamespace(id=name, output_generation=1, playback_id="a", owner_id=owner, output_id=output)
        with patch("core.stream_quality.time.monotonic", return_value=1000):
            service.remember(row, Context.model_validate(context) if context else None, stream)
            row.playback_id = playback
            runtime = deepcopy(service.runtime(row)); runtime.pop("at", None)
            if runtime.get("stream", {}).get("playback_id") != playback:
                runtime.pop("stream", None)
            expected = service.view(db, row)
        selected_profile = runtime.get("context", {}).get("profile_id") or output or ""
        stored = db.get(StreamPreference, (owner, selected_profile))
        views.append({"name": name, "owner": owner, "output": output, "runtime": runtime,
                      "stored": {"version": stored.version, "preferences": stored.preferences} if stored else None,
                      "expected": expected, "queried_profile": selected_profile})
    for context in (None, {"profile_id": PROFILE, "network": "metered"}, {"profile_id": OTHER, "network": "metered"}):
        service = QualityService()
        row = SimpleNamespace(id="decision", output_generation=1, playback_id="a", owner_id="user", output_id=PROFILE)
        tags = {"codec": "FLAC", "bitrate": 1400000, "sample_rate": 96000, "duration": 60, "channels": 2}
        asset = SimpleNamespace(tags=tags, size="12000000", content_hash=None)
        normalized = Context.model_validate(context) if context else None
        with patch("core.stream_quality.time.monotonic", return_value=1000):
            expected = service.decision(db, row, asset, normalized)
        prefs = service.preferences(db, "user", context["profile_id"] if context else PROFILE)["preferences"]
        service_decisions.append({"asset": {"tags": tags, "size": asset.size}, "preferences": prefs,
                                  "context": normalized.model_dump(mode="json") if normalized else None,
                                  "expected": expected})
engine.dispose()

target = Path(__file__).resolve().parents[1] / "playback_quality_fixture.json"
target.write_text(json.dumps({"preferences": preferences, "decisions": decisions, "service_decisions": service_decisions, "runtime": operations, "views": views}, ensure_ascii=False, separators=(",", ":")) + "\n", encoding="utf-8")
print(f"Python quality fixture: {len(preferences)} stored preferences, {len(decisions)} decisions, {len(service_decisions)} service decisions, {len(operations)} runtime steps, {len(views)} views")
