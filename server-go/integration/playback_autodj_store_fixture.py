"""Actual AutoDJ.configure + PlaybackService receipt/commit with synthetic DB."""
from copy import deepcopy
import json
from pathlib import Path
from types import SimpleNamespace
from fastapi import HTTPException
from sqlalchemy.exc import IntegrityError
from core.autodj import AutoDJ, Configure
from core.discovery import Discovery
from core.models import MixRecipe, PlaybackCommandReceipt
from core.playback import PlaybackService, _snapshot

NOW = 1000.0
IDS = [f"00000000-0000-4000-8000-{i:012d}" for i in range(1, 13)]
base = dict(id=IDS[0], owner_id="owner", name="합성 큐", queue=[{"id": IDS[1], "asset_id": IDS[2], "custom": {"large": 18446744073709551615}}],
            queue_version=4, version=7, repeat_mode="off", shuffled=False, auto_dj=None, ordered_ids=[], current_entry_id=IDS[1],
            desired_state="paused", desired_position=3., playback_id=IDS[3], playback_started_at="old", listened_seconds=7.,
            output_id=None, output_label=None, output_generation=2, lease_digest=None, lease_until=None, report_sequence=5,
            reported_entry_id=IDS[1], reported_revision=3, reported_state="paused", reported_position=6., reported_at=999.,
            reported_error=None, transport_revision=3, seek_revision=2, updated_at="old")
recipe_base = dict(id=IDS[4], owner_id="owner", name="원래 🎵 믹스", version=6,
                   config={"sources": [{"name": "전체", "weight": 2}, {"name": "목록", "kind": "playlist", "playlist_id": IDS[5]},
                                       {"name": "음향", "kind": "sonic", "seed_asset_id": IDS[6]}], "exclude_asset_ids": [IDS[7]]})
actor_base = dict(user_id="owner", credential_digest="synthetic-configure-actor-digest", library_ids=[IDS[8]], admin=False)
assets_base = {IDS[2]: {"library_id": IDS[8], "status": "available"}, IDS[6]: {"library_id": IDS[8], "status": "missing"}}
playlists_base = {IDS[5]: {"owner_id": "owner"}}
body_base = dict(command_id=IDS[10], expected_version=7, enabled=True, recipe_id=IDS[4])
cases = []


class DB:
    def __init__(self, row, recipe, saved, events, receipt_failure=False):
        self.row, self.recipe, self.saved, self.events = SimpleNamespace(**deepcopy(row)), recipe, saved, events
        self.pending, self.new_receipt, self.receipt_failure = None, None, receipt_failure
    def __enter__(self): return self
    def __exit__(self, kind, *args):
        if kind: self.rollback()
    def get(self, model, key):
        if model is MixRecipe:
            self.events.append("recipe_read")
            return SimpleNamespace(**deepcopy(self.recipe)) if self.recipe is not None else None
        if model is PlaybackCommandReceipt:
            self.events.append("receipt_read")
            return SimpleNamespace(**deepcopy(self.saved)) if self.saved else None
        raise AssertionError(model)
    def execute(self, stmt):
        self.events.append("update")
        self.pending = {column.key: deepcopy(value.value) for column, value in stmt._values.items()}
        return SimpleNamespace(rowcount=1)
    def add(self, receipt):
        self.events.append("receipt_insert")
        self.new_receipt = dict(request_hash=receipt.request_hash, result=deepcopy(receipt.result))
    def commit(self):
        self.events.append("commit")
        if self.receipt_failure: raise IntegrityError("synthetic receipt", {}, Exception("synthetic constraint"))
        for key, value in (self.pending or {}).items(): setattr(self.row, key, deepcopy(value))
        self.saved = self.new_receipt
        self.pending = None
    def rollback(self):
        self.events.append("rollback"); self.pending = self.new_receipt = None
    def expire_all(self):
        self.events.append("expire"); self.row = SimpleNamespace(**_snapshot(self.row))


def add(name, row_changes=None, body_changes=None, recipe_changes=None, missing_recipe=False,
        actor_changes=None, asset_changes=None, playlist_changes=None, saved=None, saved_wrong_hash=False, receipt_failure=False):
    row = deepcopy(base); row.update(deepcopy(row_changes or {}))
    recipe = deepcopy(recipe_base); recipe.update(deepcopy(recipe_changes or {})); recipe = None if missing_recipe else recipe
    actor = deepcopy(actor_base); actor.update(deepcopy(actor_changes or {}))
    assets = deepcopy(assets_base); assets.update(deepcopy(asset_changes or {}))
    playlists = deepcopy(playlists_base); playlists.update(deepcopy(playlist_changes or {}))
    request = deepcopy(body_base); request.update(deepcopy(body_changes or {})); body = Configure.model_validate(request)
    events = []; db = DB(row, recipe, None, events, receipt_failure)
    p = PlaybackService("synthetic-configure-secret"); p.clock = lambda: NOW
    def owned(db, who, session_id, **kwargs):
        events.append("owned")
        if db.row.owner_id != who.user_id: raise HTTPException(404, "재생 세션을 찾을 수 없습니다.")
        for entry in db.row.queue:
            asset = assets.get(entry["asset_id"])
            if not asset or (not who.admin and asset["library_id"] not in who.library_ids):
                raise HTTPException(403, "이 세션의 음악에 접근할 권한이 없습니다.")
        return db.row
    def owned_playlist(db, who, playlist_id):
        events.append("playlist_reference")
        item = playlists.get(playlist_id)
        if not item or item["owner_id"] != who.user_id: raise HTTPException(404, "재생 목록을 찾을 수 없습니다.")
        return item
    def accessible_asset(db, who, asset_id):
        events.append("sonic_reference")
        asset = assets.get(asset_id)
        if not asset or (not who.admin and asset["library_id"] not in who.library_ids): raise HTTPException(404, "곡을 찾을 수 없습니다.")
        return asset
    p.owned, p.view = owned, lambda db, actor, row, **kwargs: _snapshot(row)
    request_hash = p.receipt(db, db.row, body, "autodj")[1]
    if saved:
        db.saved = dict(request_hash="wrong-hash" if saved_wrong_hash else request_hash, result=deepcopy(saved))
    events.clear()
    # authenticate gives administrators every current library in Go.
    if actor["admin"]: actor["library_ids"] = list({value["library_id"] for value in assets.values() if value})
    case = dict(name=name, row=row, recipe=recipe, actor=actor, assets=assets, playlists=playlists,
                body=body.model_dump(mode="json"), request_hash=request_hash, saved=deepcopy(db.saved), now=NOW, receipt_failure=receipt_failure)
    auto = AutoDJ(None, p, Discovery(None, None, owned_playlist, accessible_asset, None), None)
    try:
        with db:
            response = auto.configure(db, SimpleNamespace(**actor), row["id"], body)
        case["expected"] = response
    except HTTPException as error:
        case.update(status=error.status_code, error=error.detail)
    except Exception as error:
        case["python_error"] = type(error).__name__
    case["stored"] = _snapshot(db.row)
    case["events"] = deepcopy(events)
    case["store_events"] = events[:events.index("commit")] if "commit" in events else events[:events.index("rollback")] if "rollback" in events else events
    cases.append(case)


add("enable no lease and unavailable seed")
add("current seed mode", body_changes={"sonic_seed_mode": "current"})
add("queue tail seed mode", body_changes={"sonic_seed_mode": "queue_tail"})
enabled = deepcopy(cases[0]["stored"]["auto_dj"])
enabled["custom"] = {"large": 18446744073709551615}
enabled["distribution"]["counts"] = [5, 3, 2]
enabled["added"] = 10
enabled["continuation"] = dict(entry_id=IDS[1], playback_id=IDS[3], transport_revision=3, output_generation=2, expires_at=1060.)
add("disable preserves private snapshot and drops continuation", row_changes={"auto_dj": enabled}, body_changes={"enabled": False})
add("disable null config and empty queue", row_changes={"queue": [], "current_entry_id": None}, body_changes={"enabled": False, "recipe_id": None})
receipt = {"command_id": IDS[10], "action": "autodj", "applied_version": 8}
add("replay live version before recipe checks", row_changes={"version": 12, "auto_dj": enabled, "repeat_mode": "all"}, saved=receipt, missing_recipe=True)
add("replay preserves original credential", row_changes={"version": 12, "auto_dj": enabled}, saved=receipt,
    actor_changes={"credential_digest": "synthetic-new-credential-digest"}, playlist_changes={IDS[5]: None}, asset_changes={IDS[6]: None})
add("receipt hash conflict", saved=receipt, saved_wrong_hash=True)
add("version conflict before recipe", body_changes={"expected_version": 6}, missing_recipe=True)
add("large unmatched version", body_changes={"expected_version": 18446744073709551615})
add("repeat before missing recipe", row_changes={"repeat_mode": "all"}, missing_recipe=True)
add("shuffle before missing recipe", row_changes={"shuffled": True}, missing_recipe=True)
add("empty before missing recipe", row_changes={"queue": []}, missing_recipe=True)
add("low water before missing recipe", body_changes={"target": 4, "low_water": 4}, missing_recipe=True)
add("missing recipe", missing_recipe=True)
add("null recipe id", body_changes={"recipe_id": None})
add("foreign recipe", recipe_changes={"owner_id": "foreign"})
add("missing playlist", playlist_changes={IDS[5]: None})
add("foreign playlist", playlist_changes={IDS[5]: {"owner_id": "foreign"}})
add("missing sonic asset", asset_changes={IDS[6]: None})
add("forbidden sonic library", asset_changes={IDS[6]: {"library_id": IDS[9], "status": "available"}})
add("admin grants other sonic library", actor_changes={"admin": True}, asset_changes={IDS[6]: {"library_id": IDS[9], "status": "missing"}})
add("admin does not bypass playlist owner", actor_changes={"admin": True}, playlist_changes={IDS[5]: {"owner_id": "foreign"}})
add("foreign session", actor_changes={"user_id": "foreign"})
add("queue permission before replay", saved=receipt, actor_changes={"library_ids": []})
add("queue missing before replay", saved=receipt, asset_changes={IDS[2]: None})
add("sonic mode requires sonic source", body_changes={"sonic_seed_mode": "current"}, recipe_changes={"config": {"sources": [{"name": "전체"}]}})
add("receipt commit failure rolls back state", receipt_failure=True)

Path(__file__).resolve().parents[1].joinpath("playback_autodj_store_fixture.json").write_text(json.dumps(cases, ensure_ascii=False, indent=2), encoding="utf-8")
print(json.dumps({"configure_cases": len(cases)}))
