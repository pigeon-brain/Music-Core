"""Production offline manifest endpoint with bounded synthetic SQL snapshots."""
from copy import deepcopy
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from fastapi import FastAPI, HTTPException
from fastapi.testclient import TestClient
from pydantic import ValidationError

from core.models import CoreUserState, FileAsset, Library, RemoteAsset, RemoteOriginal, RemoteSource
from core.offline import ManifestInput, install_offline_routes
from core.remote_offline import FRESH_SECONDS, RemoteOfflineCache


NOW = 10_000_000.25
IDS = [f"00000000-0000-4000-8000-{i:012d}" for i in range(1, 11)]
OWNER = "synthetic-owner"
LIB = "synthetic-library"
REMOTE_LIB = "synthetic-remote-library"
MODELS = {FileAsset: "assets", Library: "libraries", RemoteAsset: "remotes",
          RemoteOriginal: "verified", RemoteSource: "sources", CoreUserState: "states"}
base = {
    "catalog": [{"id": IDS[i], "library_id": LIB if i < 3 else REMOTE_LIB,
                 "recording_id": IDS[7] if i < 2 else IDS[i], "release_track_id": IDS[i], "release_id": IDS[8],
                 "available": i != 2, "path": "synthetic/private/path", "user_tags": {}, "user_tags_version": 0,
                 "metadata": {"title": "합성 🎵 " + str(i), "duration": 1.25,
                              "extension": {"unknown": True, "large": 9007199254740993}}}
                for i in range(6)],
    "assets": [{"id": IDS[i], "library_id": LIB if i < 3 else REMOTE_LIB, "relative_path": "synthetic.flac",
                "status": "available" if i != 2 else "unavailable", "size": str(100 + i), "mtime_ns": "123",
                "content_hash": str(i + 1) * 64} for i in range(6)],
    "libraries": [{"id": LIB, "status": "available"}, {"id": REMOTE_LIB, "status": "available"}],
    "remotes": [{"asset_id": IDS[i], "source_id": REMOTE_LIB, "external_id": "synthetic-" + str(i),
                 "revision": "synthetic-revision"} for i in range(3, 6)],
    "verified": [{"asset_id": IDS[3], "source_revision": "synthetic-revision", "source_generation": 7,
                  "sha256": "a" * 64, "size": 123456789, "verified_at": NOW}],
    "sources": [{"library_id": REMOTE_LIB, "generation": 7, "enabled": True}],
    "states": [],
    "playlist": None,
    "playlist_items": [],
}
cases = []


class DB:
    def __init__(self, snapshot, calls):
        self.snapshot, self.calls = snapshot, calls

    def scalars(self, statement):
        model = statement.column_descriptions[0]["entity"]
        table = MODELS[model]
        self.calls.append(table)
        selected = None
        for criterion in statement._where_criteria:
            bound = getattr(getattr(criterion, "right", None), "value", None)
            if isinstance(bound, (list, tuple, set)):
                selected = set(bound)
        key = "recording_id" if model is CoreUserState else "asset_id" if model in (RemoteAsset, RemoteOriginal) else "library_id" if model is RemoteSource else "id"
        return [SimpleNamespace(**deepcopy(row)) for row in self.snapshot[table]
                if (selected is None or row[key] in selected) and
                (model is not CoreUserState or row["user_id"] == OWNER)]

    def get(self, *_):
        raise AssertionError("manifest must use bounded batch snapshots")


def run(name, ids=None, *, changes=None, playlist=False, catalog_missing=(), source_error=None,
        checked_error=None, now=NOW, malformed=False, malformed_size=False):
    snapshot = deepcopy(base)
    if changes:
        changes(snapshot)
    body = {"playlist_id": IDS[9]} if playlist else {"asset_ids": ids if ids is not None else IDS[:6]}
    calls, checked, adapters = [], [], []
    db = DB(snapshot, calls)

    def catalog(_db, actor, selected):
        assert actor.user_id == OWNER and len(selected) == len(set(selected))
        return [deepcopy(row) for row in reversed(snapshot["catalog"])
                if row["id"] in selected and row["id"] not in catalog_missing]

    def owned(_db, actor, selected):
        assert selected == IDS[9] and actor.user_id == OWNER
        if snapshot["playlist"] is None:
            raise HTTPException(404, "재생목록을 찾을 수 없습니다.")
        return SimpleNamespace(**deepcopy(snapshot["playlist"]))

    def adapter(source):
        adapters.append(source.library_id)
        if source_error:
            raise HTTPException(*source_error)
        return None

    def checked_original(asset, _db):
        checked.append(asset.id)
        if checked_error:
            raise HTTPException(*checked_error)
        return None

    app = FastAPI()
    install_offline_routes(app, lambda: SimpleNamespace(user_id=OWNER), lambda: db, None, catalog,
                           lambda *_: {"items": deepcopy(snapshot["playlist_items"])}, owned, None,
                           SimpleNamespace(adapter=adapter), None, RemoteOfflineCache.__new__(RemoteOfflineCache))
    assert next(route for route in app.routes if getattr(route, "path", "") == "/api/offline/manifest").endpoint.__name__ == "manifest"
    case = {"name": name, "body": body, "snapshot": snapshot, "now": now, "owner": OWNER,
            "catalog_missing": list(catalog_missing), "source_error": source_error, "checked_error": checked_error}
    with patch("core.offline.checked_original", side_effect=checked_original), patch("core.remote_offline.time.time", return_value=now):
        try:
            response = TestClient(app).post("/api/offline/manifest", json=body)
            case.update(status=response.status_code, response=response.json(),
                        headers={key: response.headers[key] for key in ("cache-control", "content-type") if key in response.headers})
        except (KeyError, TypeError, ValueError, AttributeError) as error:
            case["python_error"] = type(error).__name__
            case["malformed_size"] = malformed_size
            assert malformed, "unexpected synthetic contract exception"
    case.update(batch_calls=calls, checked=checked, adapters=adapters)
    cases.append(case)


run("mixed_default")
run("ordered_duplicates", [IDS[5], IDS[0], IDS[3], IDS[0], IDS[2], IDS[5], IDS[2], IDS[3]])
run("local_only", IDS[:2])
run("unavailable_only", [IDS[2], IDS[2]])
run("pending_only", [IDS[4], IDS[5], IDS[4]])
run("verified_only", [IDS[3], IDS[3]])
run("5000_duplicate_selection", [IDS[0]] * 5000)
run("missing_catalog_is_404", [IDS[0], IDS[8]], catalog_missing=[IDS[8]])
run("changed_local_original", IDS[:1], checked_error=(409, "原本 합성 오류"))
run("disabled_source_even_unavailable", [IDS[3]], source_error=(409, "이 음악 저장소의 연결이 꺼져 있습니다."),
    changes=lambda s: s["catalog"][3].update(available=False))
for label, changed in (("boundary", {"verified_at": NOW - FRESH_SECONDS}),
                       ("expired", {"verified_at": NOW - FRESH_SECONDS - .000001}),
                       ("future", {"verified_at": NOW + FRESH_SECONDS}),
                       ("wrong_generation", {"source_generation": 8}),
                       ("wrong_revision", {"source_revision": "old"}),
                       ("zero_size", {"size": 0}), ("invalid_hash", {"sha256": "A" * 64})):
    run("remote_" + label, [IDS[3], IDS[3]], changes=lambda s, changed=changed: s["verified"][0].update(changed))
run("remote_missing_verification", [IDS[3], IDS[3]], changes=lambda s: s.update(verified=[]))
for size in ("-1", "0", "9007199254740993", "18446744073709551615", " 1_024 ", "１２"):
    run("pending_size_" + size.strip(), [IDS[4], IDS[4]], changes=lambda s, size=size: s["assets"][4].update(size=size))
run("large_total_bytes", IDS[:2], changes=lambda s: [s["assets"][i].update(size="9223372036854775807") for i in range(2)])
run("local_negative_size_legacy", IDS[:1], changes=lambda s: s["assets"][0].update(size="-1"))
run("preferences_shared_recording", IDS[:2], changes=lambda s: s.update(states=[
    {"user_id": OWNER, "recording_id": IDS[7], "version": 2147483647,
     "values": {"title": "내 곡 🎶", "unknown": [None, True, 9007199254740993], "gain": -0.0}},
    {"user_id": "other-owner", "recording_id": IDS[7], "version": 999, "values": {"private": True}}]))
for label, favorite, rating in (("bool", True, 4), ("string_truthiness", "false", "4"), ("null", None, None),
                               ("finite_float", 0.0, 1.25), ("list_truthiness", [0], -2)):
    run("preferences_" + label, IDS[:1], changes=lambda s, favorite=favorite, rating=rating: s["catalog"][0]["metadata"].update(favorite=favorite, rating=rating))
for value in (0.0, -0.0, 1e-7, 1e20, 1e21, 1.2345678901234567):
    run("revision_float_" + repr(value), IDS[:1], changes=lambda s, value=value: s["catalog"][0]["metadata"]["extension"].update(float=value))


def playlist_snapshot(s, kind):
    s["playlist"] = {"id": IDS[9], "name": "합성 재생목록 🎵", "kind": kind, "version": 2147483647,
                     "entries": [{"id": "occurrence1", "asset_id": IDS[2], "extension": {"large": 9007199254740993}},
                                 {"id": "occurrence2", "asset_id": IDS[0]}, {"id": "occurrence3", "asset_id": IDS[0]}],
                     "rule": {"op": "AND", "rules": [{"field": "title", "operator": "contains", "value": "🎵"}]},
                     "sort_by": "title", "limit": 25}
    s["playlist_items"] = [deepcopy(s["catalog"][i]) for i in (2, 0, 0, 4)]


run("static_full_entries", playlist=True, changes=lambda s: playlist_snapshot(s, "STATIC"))
run("smart_definition_and_evaluated_order", playlist=True, changes=lambda s: playlist_snapshot(s, "SMART"))
run("empty_static", playlist=True, changes=lambda s: (playlist_snapshot(s, "STATIC"), s.update(playlist_items=[])))
run("empty_smart", playlist=True, changes=lambda s: (playlist_snapshot(s, "SMART"), s.update(playlist_items=[])))
run("missing_playlist", playlist=True)
run("malformed_missing_asset", IDS[:1], changes=lambda s: s.update(assets=[]), malformed=True)
run("malformed_missing_source", [IDS[3]], changes=lambda s: s.update(sources=[]), malformed=True)
run("malformed_invalid_pending_size", [IDS[4]], changes=lambda s: s["assets"][4].update(size="not-an-integer"),
    malformed=True, malformed_size=True)

validations = []
for name, body in (("empty", {}), ("empty_ids", {"asset_ids": []}), ("both_sources", {"asset_ids": IDS[:1], "playlist_id": IDS[9]}),
                   ("empty_ids_with_playlist", {"asset_ids": [], "playlist_id": IDS[9]}),
                   ("null_playlist_with_ids", {"asset_ids": IDS[:1], "playlist_id": None}),
                   ("canonical_ids", {"asset_ids": [IDS[0].replace("-", ""), "{" + IDS[1].upper() + "}"]}),
                   ("uppercase_and_urn", {"asset_ids": ["F1234567-89AB-4DEF-8123-456789ABCDEF",
                                                       "urn:uuid:f1234567-89ab-4def-8123-456789abcdef"]}),
                   ("duplicates", {"asset_ids": [IDS[0], IDS[0]]}),
                   ("exact_5000", {"asset_ids": [IDS[0]] * 5000}),
                   ("above_5000", {"asset_ids": [IDS[0]] * 5001}),
                   ("unknown_field", {"asset_ids": IDS[:1], "unknown": True}),
                   ("invalid_uuid", {"asset_ids": ["bad"]}), ("null_ids", {"asset_ids": None}),
                   ("string_ids", {"asset_ids": IDS[0]}), ("numeric_uuid", {"asset_ids": [123]}),
                   ("bad_playlist", {"playlist_id": "bad"}), ("empty_ids_null_playlist", {"asset_ids": [], "playlist_id": None})):
    case = {"name": name, "body": body}
    try:
        result = ManifestInput.model_validate(body)
        case.update(valid=True, normalized=result.model_dump(mode="json"))
    except ValidationError as error:
        case.update(valid=False, errors=[{"type": item["type"], "loc": list(item["loc"]), "msg": item["msg"]}
                                        for item in error.errors(include_url=False)])
    validations.append(case)

output = {"now": NOW, "cases": cases, "validations": validations}
Path(__file__).resolve().parents[1].joinpath("offline_manifest_fixture.json").write_text(
    json.dumps(output, ensure_ascii=False, separators=(",", ":"), allow_nan=False) + "\n", encoding="utf-8")
print(json.dumps({"manifest_cases": len(cases), "input_cases": len(validations),
                  "malformed_snapshots": sum("python_error" in case for case in cases)}))
