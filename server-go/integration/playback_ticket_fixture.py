"""Run real ticket/quality endpoints with synthetic storage and media boundaries.

Production endpoint locals are observed on return, so helper goldens come from
executed route code rather than a second implementation of its calculations.
"""
import base64
from copy import deepcopy
import hashlib
import json
from pathlib import Path
import sys
from types import SimpleNamespace
from unittest.mock import patch
from fastapi import FastAPI, HTTPException
from fastapi.testclient import TestClient
from core.playback import PlaybackService, install_playback_routes
from core.models import FileAsset, StreamPreference
from core.stream_quality import Context, QualityService

NOW = 1000.125
SECRET = "synthetic-ticket-secret"
LEASE = "synthetic-lease-token-only-for-fixture"
IDS = [f"00000000-0000-4000-8000-{i:012d}" for i in range(1, 12)]
entries = [{"id": IDS[i], "asset_id": IDS[i + 4], "extension": {"big": 18446744073709551615}} for i in range(4)]
row_base = dict(id=IDS[9], owner_id="synthetic-owner", name="세션", queue=entries, queue_version=3, repeat_mode="off", shuffled=False,
                ordered_ids=[], auto_dj=None, version=5, transport_revision=4, seek_revision=2, current_entry_id=IDS[0],
                desired_state="playing", desired_position=0, playback_id=IDS[8], playback_started_at="stamp", listened_seconds=0,
                output_id=IDS[10], output_label="출력", output_generation=2, lease_digest=hashlib.sha256(LEASE.encode()).hexdigest(), lease_until=1015.,
                report_sequence=1, reported_entry_id=IDS[0], reported_revision=4, reported_state="playing", reported_position=0,
                reported_at=999., reported_error=None, updated_at="stamp")
asset_base = {IDS[i + 4]: dict(id=IDS[i + 4], library_id="synthetic-library", size="18446744073709551615" if i == 0 else str(1000 + i),
                             content_hash=str(i + 1) * 64, mtime_ns="123", status="available",
                             tags={"title": "곡 🎵" + str(i), "duration": 123., "codec": "FLAC", "sample_rate": 96000,
                                   "bit_depth": 24, "bitrate": 300000, "channels": 2}) for i in range(4)}
actor = SimpleNamespace(user_id="synthetic-owner", credential_digest=hashlib.sha256(SECRET.encode()).hexdigest(), admin=True)
cases, starts, candidates, currents, resources = [], [], [], [], []


class DB:
    def __init__(self, assets, preferences): self.assets, self.preferences = assets, preferences
    def get(self, model, key):
        if model is FileAsset:
            value = self.assets.get(key)
            return SimpleNamespace(**deepcopy(value)) if value else None
        if model is StreamPreference:
            return SimpleNamespace(version=11 if key[1] == IDS[7] else 7, preferences=deepcopy(self.preferences))
        raise AssertionError(model)


def run(name, endpoint="ticket", row_changes=None, asset_changes=None, body_changes=None,
        preferences=None, before_context=None, before_stream=None, unavailable=None):
    row = deepcopy(row_base); row.update(deepcopy(row_changes or {}))
    assets = deepcopy(asset_base)
    for asset_id, changes in (asset_changes or {}).items():
        assets[asset_id].update(deepcopy(changes))
    body = {"generation": 2, "lease_token": LEASE}; body.update(deepcopy(body_changes or {}))
    settings = preferences or {}
    db = DB(assets, settings)
    p = PlaybackService(SECRET); p.clock = lambda: NOW; p.sources = SimpleNamespace()
    stored = SimpleNamespace(**row); p.owned = lambda *args, **kwargs: stored
    quality = QualityService(); p.quality = quality
    observed = {}; events = []

    def checked_original(asset, db):
        events.append({"kind": "checked_original", "asset_id": asset.id})
        if asset.id in (unavailable or {}): raise HTTPException(unavailable[asset.id], "합성 원본 오류")
        return None
    def resolve_playable(asset, db, sources):
        events.append({"kind": "resolve_playable", "asset_id": asset.id})
        if asset.id in (unavailable or {}): raise HTTPException(unavailable[asset.id], "합성 원본 오류")
        return None

    app = FastAPI()
    install_playback_routes(app, p, lambda: actor, lambda: db, None, None, None)
    route = next(r for r in app.routes if getattr(r, "path", "").endswith("/output/" + endpoint))
    original = route.dependant.call
    def wrapped(*args, **kwargs):
        def observe(frame, event, result):
            if event == "return" and frame.f_code is original.__code__:
                for key in ("current", "candidates", "start"):
                    if key in frame.f_locals: observed[key] = deepcopy(frame.f_locals[key])
            if event == "return" and frame.f_code.co_name == "resource" and frame.f_code.co_filename == original.__code__.co_filename and isinstance(result, dict):
                observed.setdefault("resources", []).append(deepcopy(result))
        previous = sys.getprofile(); sys.setprofile(observe)
        try: return original(*args, **kwargs)
        finally: sys.setprofile(previous)
    route.dependant.call = wrapped
    case = dict(name=name, endpoint=endpoint, row=row, assets=assets, body=body, preferences=settings, now=NOW,
                context_profile_id=IDS[7], output_profile_version=7, context_profile_version=11, unavailable=unavailable or {})
    with patch("core.media.time.time", return_value=NOW), patch("core.stream_quality.time.monotonic", return_value=NOW), \
         patch("core.playback.resolve_playable", side_effect=resolve_playable), patch("core.offline.checked_original", side_effect=checked_original), \
         patch("core.playback.media_revision", side_effect=lambda asset, db: asset.content_hash):
        if before_context is not None: quality.remember(stored, Context.model_validate(before_context))
        if before_stream is not None: quality.outputs.setdefault((stored.id, stored.output_generation), {"at": NOW})["stream"] = deepcopy(before_stream)
        case["runtime_before"] = deepcopy(quality.runtime(stored))
        try:
            response = TestClient(app).post(f"/api/playback/sessions/{row['id']}/output/{endpoint}", json=body)
            case.update(status=response.status_code, response=response.json())
            if response.status_code == 200 and endpoint == "ticket":
                ticket = response.json()["url"].split("?ticket=", 1)[1]
                payload = ticket.split(".", 1)[0]
                case["claims"] = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))
        except (TypeError, ValueError) as error:
            case.update(python_error=type(error).__name__, error=str(error))
        case["runtime_after"] = deepcopy(quality.runtime(stored))
        case["quality_after"] = deepcopy(quality.view(db, stored))
    case["events"] = events
    cases.append(case)
    if "current" in observed:
        currents.append(dict(name=name, row=row, expected=observed["current"], error=case.get("response", {}).get("detail") if observed["current"] is None else None))
    if "candidates" in observed:
        candidates.append(dict(name=name, row=row, expected=observed["candidates"]))
    if "start" in observed:
        asset = assets[observed["current"]["asset_id"]]
        starts.append(dict(name=name, start=body.get("start", 0), duration=asset["tags"].get("duration"), expected=observed["start"]))
    elif endpoint == "ticket" and "current" in observed and observed["current"]:
        asset = assets[observed["current"]["asset_id"]]
        if case.get("status") == 400:
            starts.append(dict(name=name, start=body.get("start", 0), duration=asset["tags"].get("duration"), status=400, error=case["response"]["detail"]))
    for resource in observed.get("resources", []):
        resources.append(dict(name=name, asset=assets[resource["asset_id"]], expected=resource))
    if case.get("python_error") and name.startswith("resource "):
        resources.append(dict(name=name, asset=assets[IDS[4]], python_error=case["python_error"]))


context = {"profile_id": IDS[7], "network": "metered", "route": "usb"}
run("legacy original")
run("original nonzero seek omitted", body_changes={"start": 12.3455})
run("explicit conversion", body_changes={"context": context, "start": 12.3455})
run("remembered conversion", before_context=context, body_changes={"start": 12.3455})
run("explicit original remembers stream", body_changes={"context": context, "start": 12.3455}, preferences={"mode": "original"})
run("quality preserves existing stream", endpoint="quality", body_changes={"context": context},
    before_stream={"profile": None, "start": 0, "playback_id": IDS[8], "marker": "keep"})
run("quality hides stale playback stream", endpoint="quality", before_context=context,
    before_stream={"profile": None, "start": 0, "playback_id": "old-playback"})
run("quality does not resolve unavailable current", endpoint="quality", unavailable={IDS[4]: 409}, body_changes={"context": context})
run("ticket rejects unavailable current", unavailable={IDS[4]: 409})
run("next unavailable does not block current", unavailable={IDS[5]: 409})
run("no current", row_changes={"current_entry_id": None})
run("unknown current", row_changes={"current_entry_id": "missing"})
run("empty queue", row_changes={"queue": [], "current_entry_id": None})
run("expired lease", row_changes={"lease_until": NOW})
run("wrong generation", body_changes={"generation": 3})
for repeat in ("off", "one", "all"):
    for shuffled in (False, True):
        for index in (0, 2, 3):
            run(f"candidates {repeat}/{shuffled}/{index}", row_changes={"repeat_mode": repeat, "shuffled": shuffled, "current_entry_id": IDS[index]})
run("single entry wrap", row_changes={"queue": entries[:1], "repeat_mode": "all"})
run("duplicate asset occurrence suppresses cache", row_changes={"queue": [entries[0], {"id": "repeat", "asset_id": IDS[4]}, entries[1]]})
run("current no hash has no cache", asset_changes={IDS[4]: {"content_hash": None}})
run("next no hash still resource", asset_changes={IDS[5]: {"content_hash": None}})
run("next empty hash still resource", asset_changes={IDS[5]: {"content_hash": ""}})
run("following quality requires conversion", before_context={**context, "network": "unmetered"},
    asset_changes={IDS[4]: {"tags": {**asset_base[IDS[4]]["tags"], "bitrate": 100000}}}, preferences={"unmetered_kbps": 192})
for start in (0, .0005, .0015, .0025, 1.2345, 1.2355, 1.2365, 12.3455, 122.9, 123., 123.001, 86400):
    run("round " + str(start), body_changes={"context": context, "start": start})
for duration, start in ((None, 1.2345), (0, 1.2355), (.01, 0), (.1, .1), (.1001, .1), (-1, 0), (True, .9), (False, 1.2345)):
    run(f"duration {duration}/{start}", asset_changes={IDS[4]: {"tags": {**asset_base[IDS[4]]["tags"], "duration": duration}}}, body_changes={"context": context, "start": start})
for size in ("0", "9007199254740993", "18446744073709551615", "00042", "-1", "+42", " 42 ", "1_000", "1.0", "bad", "１２", "١_٢", "-１２", "1__0"):
    run("resource " + size, asset_changes={IDS[4]: {"size": size}})

result = dict(cases=cases, starts=starts, candidates=candidates, currents=currents, resources=resources)
Path(__file__).resolve().parents[1].joinpath("playback_ticket_fixture.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
print(json.dumps({key: len(value) for key, value in result.items()}))
