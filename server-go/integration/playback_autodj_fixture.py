"""Execute real AutoDJ/Configure/mix_balance with synthetic in-memory boundaries."""
from copy import deepcopy
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from fastapi import HTTPException
from pydantic import ValidationError
from core.autodj import AutoDJ, Configure
from core.discovery import Recipe
from core.mix_balance import counts_from, continuing_targets
from core.models import PlaybackSession, MixRecipe, PlaybackCommandReceipt
from core.playback import PlaybackService, _snapshot

NOW = 1000.0
UUIDS = [f"00000000-0000-4000-8000-{i:012d}" for i in range(1, 9)]
recipe = dict(id=UUIDS[3], owner_id="owner", name="곡 🎵 믹스", version=7,
              config={"sources": [{"name": "보관함", "weight": 2}, {"name": "음향", "kind": "sonic", "seed_asset_id": UUIDS[1], "weight": 1}]})
queue = [{"id": UUIDS[0], "asset_id": UUIDS[1], "extension": {"integer": 18446744073709551615}},
         {"id": UUIDS[2], "asset_id": UUIDS[4], "origin": {"kind": "selection"}}]
base = dict(id="session", owner_id="owner", name="세션", queue=queue, queue_version=5, repeat_mode="off", shuffled=False,
            ordered_ids=[], auto_dj=None, version=7, transport_revision=3, seek_revision=2, current_entry_id=UUIDS[0],
            desired_state="playing", desired_position=3.5, playback_id="playback-old", playback_started_at="old-stamp", listened_seconds=9.25,
            output_id="output", output_label="출력", output_generation=2, lease_digest="synthetic", lease_until=1015.0,
            report_sequence=8, reported_entry_id=UUIDS[0], reported_revision=3, reported_state="playing", reported_position=8.25,
            reported_at=999., reported_error=None, updated_at="old-stamp")
body_base = dict(command_id=UUIDS[5], expected_version=7, enabled=True, recipe_id=UUIDS[3])
actor = SimpleNamespace(user_id="owner", credential_digest="synthetic-actor-digest")
inputs, configurations, refills, errors, counts, targets, boundaries = [], [], [], [], [], [], []


class DB:
    def __init__(self, row, saved_recipe=None, fresh=None):
        self.row, self.recipe, self.fresh = row, saved_recipe, fresh
        self.values = None
        self.guard = None
        self.commits = 0
    def __enter__(self): return self
    def __exit__(self, *args): pass
    def get(self, kind, key):
        if kind is PlaybackSession: return self.row
        if kind is MixRecipe: return self.recipe
        if kind is PlaybackCommandReceipt: return None
        raise AssertionError(kind)
    def expire_all(self):
        if self.fresh is not None: self.row = self.fresh
    def execute(self, stmt):
        self.values = {column.key: deepcopy(value.value) for column, value in stmt._values.items()}
        self.guard = str(stmt.compile())
        return SimpleNamespace(rowcount=1)
    def commit(self): self.commits += 1
    def rollback(self): pass


def service():
    p = PlaybackService("synthetic-secret")
    p.clock = lambda: NOW
    p.owned = lambda db, actor, session_id, **kw: db.row
    p.assets = lambda db, actor, entries, **kw: {e["asset_id"]: (SimpleNamespace(id=e["asset_id"], tags={"title": "기준 🎵"}), None) for e in entries}
    return p


def add_input(name, changes=None, raw=None):
    value = deepcopy(body_base); value.update(changes or {})
    if raw is None: raw = json.dumps(value, ensure_ascii=False)
    case = {"name": name, "raw": raw}
    try:
        body = Configure.model_validate_json(raw)
        case["expected"] = body.model_dump(mode="json")
        case["digest"] = service().receipt(DB(None), SimpleNamespace(id="session"), body, "autodj")[1]
    except (ValidationError, ValueError): case["invalid"] = True
    inputs.append(case)


add_input("defaults")
add_input("disabled", {"enabled": False, "recipe_id": None})
add_input("coercion", {"enabled": "yes", "expected_version": "9007199254740993", "target": "40", "low_water": 2.0})
add_input("UUID formats", {"command_id": UUIDS[5].replace("-", ""), "recipe_id": "{" + UUIDS[3] + "}"})
for mode in ("current", "queue_tail", "fixed", "CURRENT", None): add_input("mode " + str(mode), {"sonic_seed_mode": mode})
for field, values in (("enabled", (None, 2, "bad", 1, 0)), ("expected_version", (0, -1, 1.5, True, None)),
                      ("target", (1, 2, 100, 101, 2.5, None)), ("low_water", (-1, 0, 30, 31, None)),
                      ("command_id", (None, "bad")), ("recipe_id", ("bad", 123))):
    for value in values: add_input(f"{field} {value}", {field: value})
add_input("extra forbidden", {"unknown": True})
for field in ("command_id", "expected_version", "enabled"):
    v = deepcopy(body_base); del v[field]; add_input("missing " + field, raw=json.dumps(v))
for raw in ("null", "[]", "{}", "{broken", '{"command_id":"\\ud800"}'):
    add_input("malformed " + raw, raw=raw)


def add_config(name, row_changes=None, body_changes=None, recipe_changes=None, missing=False):
    row = deepcopy(base); row.update(deepcopy(row_changes or {}))
    request = deepcopy(body_base); request.update(body_changes or {}); body = Configure.model_validate(request)
    saved = deepcopy(recipe); saved.update(deepcopy(recipe_changes or {}))
    db = DB(SimpleNamespace(**row), None if missing else SimpleNamespace(**saved))
    p = service(); captured = {}
    p.commit_command = lambda db, actor, row, state, *args: captured.update(state=deepcopy(state))
    d = SimpleNamespace(references=lambda db, actor, settings: captured.update(reference=settings.model_dump(mode="json")))
    auto = AutoDJ(lambda: db, p, d, None)
    case = dict(name=name, row=row, body=body.model_dump(mode="json"), recipe=None if missing else saved, now=NOW)
    try:
        auto.configure(db, actor, row["id"], body)
        case["expected"] = captured["state"]; case["reference"] = captured.get("reference")
    except HTTPException as error:
        case.update(status=error.status_code, error=error.detail)
    except (ValidationError, ValueError) as error: case["invalid_recipe"] = True
    configurations.append(case)


add_config("enable preserves raw recipe")
add_config("current sonic", body_changes={"sonic_seed_mode": "current"})
add_config("tail sonic", body_changes={"sonic_seed_mode": "queue_tail"})
add_config("disable empty config", body_changes={"enabled": False})
config = configurations[0]["expected"]["auto_dj"]
config_with_wait = deepcopy(config)
config_with_wait["continuation"] = dict(entry_id=UUIDS[2], playback_id="playback-old", transport_revision=3, output_generation=2, expires_at=1008.)
add_config("disable preserves unknown", row_changes={"auto_dj": {**config_with_wait, "custom": {"large": 9007199254740993}}}, body_changes={"enabled": False})
add_config("version conflict", body_changes={"expected_version": 8})
add_config("repeat conflict", row_changes={"repeat_mode": "one"})
add_config("shuffle conflict", row_changes={"shuffled": True})
add_config("empty queue", row_changes={"queue": []})
add_config("bad low water", body_changes={"target": 4, "low_water": 4})
add_config("missing recipe", missing=True)
add_config("no recipe selected", body_changes={"recipe_id": None})
add_config("foreign recipe", recipe_changes={"owner_id": "other"})
add_config("sonic required", body_changes={"sonic_seed_mode": "current"}, recipe_changes={"config": {"sources": [{"name": "보관함"}]}})
add_config("invalid saved recipe", recipe_changes={"config": {"sources": []}})

preview_base = {"items": [{"track": {"id": UUIDS[6]}, "reason": "이유 🎵", "method": "library", "source_index": 0},
                          {"track": {"id": UUIDS[7]}, "reason": "가까움", "method": "sonic", "source_index": 1, "similarity": .75}],
                "sources": [{"name": "보관함", "selected": 1, "requested": 2}, {"name": "음향", "selected": 1, "requested": 1}],
                "warnings": [], "shortfall": 1}


def add_refill(name, changes=None, fresh_changes=None, preview_changes=None):
    row = deepcopy(base); row["auto_dj"] = deepcopy(config); row.update(deepcopy(changes or {}))
    preview = deepcopy(preview_base); preview.update(deepcopy(preview_changes or {}))
    fresh = deepcopy(row); fresh.update(deepcopy(fresh_changes or {}))
    db = DB(SimpleNamespace(**row), fresh=SimpleNamespace(**fresh)); p = service(); captured = {}
    def do_preview(db, actor, request, **kw):
        captured.update(settings=request.recipe.model_dump(mode="json"), targets=kw["source_targets"], recent=[str(i) for i in request.recent_asset_ids], exclude=kw["exclude_assets"])
        return deepcopy(preview)
    auto = AutoDJ(lambda: db, p, SimpleNamespace(preview=do_preview), lambda db, owner, digest: actor)
    ids = iter(["new-entry-1", "new-entry-2", "new-playback"])
    case = dict(name=name, row=row, fresh=fresh, preview=preview, now=NOW, seed_title="기준 🎵")
    with patch("core.autodj.uid", side_effect=lambda: next(ids)), patch("core.playback.uid", side_effect=lambda: next(ids)):
        auto.refill("session")
    case["plan"] = captured or None
    case["expected"] = {**fresh, **db.values} if db.values is not None else None
    case["guard"] = db.guard
    refills.append(case)


add_refill("playing append and deficit")
add_refill("legacy counts", {"auto_dj": {k: v for k, v in config.items() if k != "distribution"}})
add_refill("huge committed counts", {"auto_dj": {**config, "added": 18446744073709551615, "distribution": {"version": 1, "counts": [9007199254740993, 9007199254740994], "since": "old"}}})
for mode in ("current", "queue_tail"):
    add_refill("seed " + mode, {"auto_dj": {**config, "sonic_seed_mode": mode}})
waiting = {"auto_dj": config_with_wait, "current_entry_id": UUIDS[2], "desired_state": "stopped"}
add_refill("waiting selects first added", waiting)
for changes in ({"version": 8}, {"lease_until": NOW}, {"desired_state": "paused"}, {"output_id": None}):
    add_refill("fresh discard " + str(changes), fresh_changes=changes)
for field in ("output_generation", "transport_revision", "playback_id", "current_entry_id"):
    add_refill("waiting binding " + field, waiting, {field: "changed" if field in ("playback_id", "current_entry_id") else 99})
add_refill("waiting expiry boundary", waiting, {"auto_dj": {**config_with_wait, "continuation": {**config_with_wait["continuation"], "expires_at": NOW}}})
big_wait = deepcopy(waiting)
big_wait["transport_revision"] = big_wait["auto_dj"]["continuation"]["transport_revision"] = 9007199254740993
big_wait["output_generation"] = big_wait["auto_dj"]["continuation"]["output_generation"] = 18446744073709551615
add_refill("waiting exact large binding", big_wait)
add_refill("waiting adjacent large generation", big_wait, {"output_generation": 18446744073709551614})
for changes in ({"auto_dj": None}, {"lease_until": NOW}, {"desired_state": "paused"}, {"current_entry_id": "missing"},
                {"auto_dj": {**config, "low_water": 0}}): add_refill("initial skip " + str(changes)[:40], changes)
add_refill("repeat error", {"repeat_mode": "all"})
add_refill("malformed counts error", {"auto_dj": {**config, "distribution": {"version": 1, "counts": [True, 0]}}})
add_refill("empty candidates before fresh fence", fresh_changes={"version": 8}, preview_changes={"items": [], "warnings": ["경고 🎵" * 60]})
add_refill("Unicode deficit cutoff", preview_changes={"sources": [{"name": "소스 🎵" * 60, "selected": 0, "requested": 99}]})
long_queue = [{"id": f"history-{i}", "asset_id": UUIDS[1], "custom": i} for i in range(1007)] + deepcopy(queue)
add_refill("retain thousand history", {"queue": long_queue, "current_entry_id": UUIDS[0]})
large_queue = [deepcopy(queue[0])] + [{"id": f"future-{i}", "asset_id": UUIDS[1]} for i in range(4999)]
add_refill("queue cap", {"queue": large_queue, "auto_dj": {**config, "low_water": 9999, "target": 5000}})


def add_boundary(stage, status):
    row = deepcopy(base); row["auto_dj"] = deepcopy(config_with_wait)
    db = DB(SimpleNamespace(**row)); p = service(); events = []
    def resolve(db, owner, digest):
        events.append("resolve")
        if stage == "initial" or (stage == "reauthorize" and events.count("resolve") == 2):
            raise HTTPException(status, "synthetic failure")
        return actor
    def assets(db, actor, entries, **kw):
        events.append("assets require_available=" + str(kw.get("require_available")))
        raise HTTPException(status, "synthetic failure")
    if stage == "added_assets": p.assets = assets
    def preview(*args, **kwargs): events.append("preview"); return deepcopy(preview_base)
    auto = AutoDJ(lambda: db, p, SimpleNamespace(preview=preview), resolve)
    case = dict(stage=stage, status=status, row=row, now=NOW)
    try: auto.refill("session")
    except HTTPException as error: case["raised_status"] = error.status_code
    case.update(events=events, expected={**row, **db.values} if db.values is not None else None)
    if stage in ("initial", "reauthorize"):
        case["message"] = "AutoDJ 접근 권한이 만료됐습니다." if stage == "reauthorize" else "접근 권한 또는 저장된 믹스의 연결을 확인하세요."
        case["disable"] = stage == "reauthorize" or status in (401, 403, 404)
    boundaries.append(case)


for status in (401, 403, 404, 409, 500): add_boundary("initial", status)
for status in (401, 403, 409): add_boundary("reauthorize", status)
add_boundary("added_assets", 409)

for disable in (False, True):
    for message in ("연결 실패", "남은 곡 수를 확인합니다."):
        row = deepcopy(base); row["auto_dj"] = deepcopy(config_with_wait)
        db = DB(SimpleNamespace(**row)); auto = AutoDJ(lambda: db, service(), None, None)
        auto.record_error(db, db.row, message, disable)
        errors.append(dict(row=row, message=message, disable=disable, now=NOW, expected={**row, **db.values} if db.values else None))

for balance in (None, {"version": 1, "counts": [0, 7]}, {"version": True, "counts": [0, 7]},
                {"version": 1.0, "counts": [0, 7]}, {"version": 2, "counts": [0, 7]}, {"version": 1, "counts": [True, 0]},
                {"version": 1, "counts": [1.0, 0]}, {"version": 1, "counts": [-1, 0]}, {"version": 1, "counts": [1]},
                {"version": 1, "counts": [18446744073709551615, 9007199254740993]}):
    case = dict(config={"distribution": balance}, size=2)
    try: case["expected"] = counts_from(case["config"], 2)
    except ValueError as error: case["error"] = str(error)
    counts.append(case)
for weights, selected in (([1, 1], [0, 0]), ([2, 1], [0, 0]), ([2, 1], [0, 100]), ([2, 1], [100, 0]),
                          ([3, 2, 1], [9007199254740993, 18446744073709551615, 0]),
                          ([18446744073709551615, 9007199254740993], [9, 20]), ([True, 1], [0, 0]),
                          ([1.0, 1], [0, 0]), ([0, 1], [0, 0]), ([1], [0, 0]), ([], []), ([1], [False]), ([1], [-1])):
    for count in (0, 1, 2, 7, 20, -1):
        case = dict(weights=weights, selected=selected, count=count)
        try: case["expected"] = continuing_targets(weights, count, selected)
        except ValueError as error: case["error"] = str(error)
        targets.append(case)

result = dict(inputs=inputs, configurations=configurations, refills=refills, errors=errors, counts=counts, targets=targets, boundaries=boundaries)
Path(__file__).resolve().parents[1].joinpath("playback_autodj_fixture.json").write_text(json.dumps(result, ensure_ascii=False, separators=(",", ":")), encoding="utf-8")
print(json.dumps({key: len(value) for key, value in result.items()}))
