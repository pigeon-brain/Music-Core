"""Actual PlaybackService.view contracts with synthetic assets/artists/quality.

No server, personal database, filesystem media, or network access is used.
"""
from copy import deepcopy
import json
from pathlib import Path
from types import SimpleNamespace

from core.playback import PlaybackService

NOW = 1000.0
entries = [
    {"id": "entry-a", "asset_id": "asset-a", "origin": {"kind": "selection", "evaluated_at": "stamp"},
     "extension": {"integer": 18446744073709551615, "text": "곡 🎵"}, "track": {"untrusted": True}},
    {"id": "entry-b", "asset_id": "asset-b", "origin": {"kind": "smart", "playlist_version": 5}},
    {"id": "entry-repeat", "asset_id": "asset-a", "origin": {"kind": "selection"}},
]
assets = {
    "asset-a": {"id": "asset-a", "library_id": "library-a", "metadata": {"title": "원본", "artist": ["raw"], "rating": 2,
                  "unknown": {"integer": 9007199254740993}, "artist_ids": ["raw-id"]}, "available": True},
    "asset-b": {"id": "asset-b", "library_id": "library-b", "metadata": {"title": "누락 원본", "composer": None}, "available": False},
}
artist_values = {
    "asset-a": {"artist": ["표기"], "album_artist": ["앨범 표기"], "composer": ["작곡"],
                "artist_ids": ["artist-id"], "album_artist_ids": ["album-id"], "composer_ids": ["composer-id"],
                "title": "must not override title", "rating": 5, "extra": True},
    "asset-b": {"artist": [], "composer": ["누락곡 작곡"]},
}
quality = {"version": 7, "preferences": {"mode": "original"}, "context": {"profile_id": "profile"},
           "stream": {"profile": None, "playback_id": "playback-a", "start": 3}}
base = dict(id="session", name="공유 세션", owner_id="user", queue=entries, queue_version=5, version=7,
            repeat_mode="off", shuffled=False, auto_dj=None, ordered_ids=[], current_entry_id="entry-a",
            playback_id="playback-a", transport_revision=3, seek_revision=2, desired_state="playing", desired_position=3.5,
            reported_entry_id="entry-a", reported_revision=3, reported_state="playing", reported_position=8.25,
            reported_at=999.0, report_sequence=9, reported_error="network", output_id="output",
            output_label="출력", output_generation=2, lease_digest="synthetic-digest", lease_until=1015.0, updated_at="stamp")
cases = []


class ArtistDB:
    def execute(self, statement):
        ids = next(iter(statement.compile().params.values()))
        return [(asset_id, deepcopy(artist_values[asset_id])) for asset_id in ids if asset_id in artist_values]


def add(name, changes=None, known_version=None, known_queue_version=None):
    state = deepcopy(base)
    state.update(deepcopy(changes or {}))
    service = PlaybackService("synthetic-secret")
    service.clock = lambda: NOW
    loaded = []

    def mock_assets(db, actor, entries, **kwargs):
        loaded.extend(entry["asset_id"] for entry in entries)
        selected = {}
        for entry in entries:
            value = assets[entry["asset_id"]]
            asset = SimpleNamespace(id=value["id"], library_id=value["library_id"], tags=deepcopy(value["metadata"]),
                                    status="available" if value["available"] else "missing")
            selected[asset.id] = (asset, SimpleNamespace(status="available"))
        return selected

    service.assets = mock_assets
    service.quality = SimpleNamespace(view=lambda db, row: deepcopy(quality))
    case = {"name": name, "row": state, "known_version": known_version, "known_queue_version": known_queue_version,
            "assets": assets, "artist_values": artist_values, "quality": quality, "now": NOW}
    try:
        case["expected"] = service.view(ArtistDB(), SimpleNamespace(user_id="user"), SimpleNamespace(**state), known_version, known_queue_version)
    except (ValueError, KeyError, TypeError) as error:
        case["error"] = str(error)
    case["loaded_assets"] = loaded
    cases.append(case)


add("full raw metadata and duplicate occurrences")
for known_version, known_queue_version in ((7, None), (6, None), (None, 5), (None, 4), (7, 4), (6, 5)):
    add(f"hints {known_version}/{known_queue_version}", known_version=known_version, known_queue_version=known_queue_version)
add("empty queue", {"queue": [], "current_entry_id": None, "reported_entry_id": None})
add("empty queue condensed", {"queue": [], "current_entry_id": None}, known_queue_version=5)
add("unknown current", {"current_entry_id": "gone"})
add("unknown current condensed", {"current_entry_id": "gone"}, known_version=7)
for field, values in (("output_id", (None, "")), ("lease_digest", (None, "")), ("lease_until", (None, 0, NOW, NOW - 1, NOW + .001))):
    for value in values:
        add(f"connection {field}={value}", {field: value})
for state in ("loading", "playing", "paused", "stopped", "ended", "blocked", "error", "interrupted"):
    add(f"reported state {state}", {"reported_state": state})
    add(f"stale reported state {state}", {"reported_state": state, "reported_revision": 2})
add("entry mismatch", {"reported_entry_id": "entry-b"})
add("desired state does not prove output", {"desired_state": "paused", "reported_state": "playing"})
add("offline acknowledged still exposes reported position/error", {"lease_until": NOW - 1})
add("empty AutoDJ", {"auto_dj": {}})
dj = {"enabled": True, "recipe_id": "recipe", "recipe_name": "믹스", "recipe_version": 2, "target": 20, "low_water": 5,
      "message": "waiting", "added": 100, "last_fill": "stamp", "last_seed": {"asset_id": "asset-a"},
      "recipe": {"sources": [{"name": "one"}, {"name": "two", "weight": 25}]},
      "distribution": {"version": 1, "counts": [9007199254740993, 18446744073709551615], "since": "stamp"},
      "credential_digest": "synthetic-private", "private_extension": True,
      "continuation": {"entry_id": "entry-repeat", "playback_id": "playback-a", "transport_revision": 3,
                       "output_generation": 2, "expires_at": NOW + 60}}
waiting = {"auto_dj": dj, "current_entry_id": "entry-repeat", "desired_state": "stopped"}
add("AutoDJ live wait and huge distribution", waiting)
for key, value in (("desired_state", "playing"), ("repeat_mode", "all"), ("shuffled", True), ("lease_until", NOW),
                   ("current_entry_id", "entry-a"), ("output_generation", 3), ("transport_revision", 4), ("playback_id", "new-playback")):
    add(f"AutoDJ fence {key}", {**waiting, key: value})
for key, value in (("expires_at", NOW), ("entry_id", "wrong"), ("playback_id", "wrong"), ("output_generation", 3), ("transport_revision", 4)):
    changed = deepcopy(dj)
    changed["continuation"][key] = value
    add(f"AutoDJ continuation {key}", {**waiting, "auto_dj": changed})
for config in ({"enabled": False}, {"enabled": False, "continuation": {"expires_at": NOW + 60}}, {"enabled": True},
               {"enabled": True, "sonic_seed_mode": None}, {"enabled": True, "sonic_seed_mode": "queue_tail"}):
    add(f"AutoDJ minimal {len(cases)}", {"auto_dj": config})
for counts in ([1], [True, 2], [-1, 2], [1.0, 2], ["1", 2], None):
    changed = deepcopy(dj)
    changed["distribution"]["counts"] = counts
    add(f"AutoDJ invalid counts {counts!r}", {"auto_dj": changed})
for version in (2, "1", None, True, 1.0):
    changed = deepcopy(dj)
    changed["distribution"]["version"] = version
    add(f"AutoDJ distribution version {version!r}", {"auto_dj": changed})

target = Path(__file__).resolve().parents[1] / "playback_view_fixture.json"
target.write_text(json.dumps(cases, ensure_ascii=False, separators=(",", ":")) + "\n", encoding="utf-8")
print(f"Python PlaybackService.view fixture: {len(cases)} cases, {sum('error' in case for case in cases)} errors")
