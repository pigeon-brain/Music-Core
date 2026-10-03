"""Import Navidrome state without sending writes to Navidrome or NAS tags."""
import unicodedata
from collections import defaultdict
from pathlib import PurePosixPath

from sqlalchemy import select

from .models import FileAsset, ProviderMapping, ProviderUserState, now

INSTANCE = "navidrome-primary"


def path_key(raw):
    text = unicodedata.normalize("NFC", str(raw).replace("\\", "/"))
    path = PurePosixPath(text)
    if not text.strip() or path.as_posix() == "." or path.is_absolute() or ".." in path.parts:
        return None
    return path.as_posix()


def user_state(song):
    return {"favorite": bool(song.get("starred")), "rating": song.get("userRating"),
            "navidrome_play_count": song.get("playCount", 0), "navidrome_last_played": song.get("played")}


def source_path_key(raw, provider_root=""):
    path = PurePosixPath(str(raw).replace("\\", "/"))
    if path.is_absolute():
        root = PurePosixPath(provider_root)
        if not provider_root or not root.is_absolute() or ".." in root.parts:
            return None
        try:
            path = path.relative_to(root)
        except ValueError:
            return None
    return path_key(path.as_posix())


def sync_state(db, adapter, library_id, user_id, verify_duplicate_paths=False, provider_root=""):
    assets = list(db.scalars(select(FileAsset).where(FileAsset.library_id == library_id)))
    by_path = defaultdict(list)
    by_id = {a.id: a for a in assets}
    for asset in assets:
        by_path[path_key(asset.relative_path)].append(asset)
    mappings = {m.external_id: m for m in db.scalars(select(ProviderMapping).where(ProviderMapping.instance == INSTANCE))}
    result = {"mapped": 0, "unmatched": 0, "ambiguous": 0, "states_updated": 0,
              "verified_aliases": 0, "state_conflicts": 0, "content_mismatches": 0, "navidrome_writes": 0}
    songs = list(adapter.songs())
    source_paths = defaultdict(list)
    for song in songs:
        source_paths[source_path_key(song.get("path", ""), provider_root)].append(song)
    verified, blocked = {}, set()
    for key, group in source_paths.items():
        if key is None or len(group) < 2:
            continue
        # Never pick one duplicate's rating/count or silently merge their states.
        if any(user_state(song) != user_state(group[0]) for song in group[1:]):
            blocked.update(song["id"] for song in group)
            result["state_conflicts"] += len(group)
            continue
        if all(song["id"] in mappings for song in group) or not verify_duplicate_paths:
            continue
        candidates = by_path.get(key, [])
        if len(candidates) != 1 or candidates[0].status != "available":
            continue
        asset = candidates[0]
        if any(song["id"] in mappings and mappings[song["id"]].asset_id != asset.id for song in group):
            continue
        if all(adapter.original_matches(song["id"], asset.size, asset.content_hash) for song in group):
            verified.update((song["id"], asset) for song in group)
            result["verified_aliases"] += len(group)
        else:
            blocked.update(song["id"] for song in group)
            result["content_mismatches"] += len(group)

    resolved = defaultdict(list)
    for song in songs:
        if song["id"] in blocked:
            result["ambiguous"] += 1
            continue
        mapping = mappings.get(song["id"])
        if mapping:
            asset = by_id.get(mapping.asset_id)
            if asset is None:
                result["unmatched"] += 1
                continue
        else:
            key = source_path_key(song.get("path", ""), provider_root)
            if song["id"] in verified:
                asset = verified[song["id"]]
            elif key is None or len(source_paths[key]) != 1:
                result["ambiguous"] += 1
                continue
            else:
                candidates = by_path.get(key, [])
                if len(candidates) != 1:
                    result["ambiguous" if len(candidates) > 1 else "unmatched"] += 1
                    continue
                asset = candidates[0]
        resolved[asset.id].append((song, mapping, asset))

    for asset_id, group in resolved.items():
        values = user_state(group[0][0])
        if any(user_state(song) != values for song, _, _ in group[1:]):
            result["state_conflicts"] += len(group)
            result["ambiguous"] += len(group)
            continue
        for song, mapping, asset in group:
            if mapping is None:
                method = "verified_original_alias" if song["id"] in verified else "unique_relative_path"
                db.add(ProviderMapping(instance=INSTANCE, external_id=song["id"], asset_id=asset_id, method=method))
                result["mapped"] += 1
        state = db.get(ProviderUserState, (INSTANCE, user_id, asset.id))
        if state is None:
            db.add(ProviderUserState(instance=INSTANCE, user_id=user_id, asset_id=asset.id, values=values))
        else:
            state.values, state.fetched_at = values, now()
        result["states_updated"] += len(group)
    # A failed or interrupted provider read rolls back the entire snapshot.
    db.commit()
    return result
