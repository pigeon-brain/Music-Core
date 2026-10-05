"""Actual artwork HTTP routes over synthetic in-memory boundary snapshots.

Normal route: compile api.create_app's unmodified nested artwork FunctionDef.
Offline route: call production install_offline_routes. No create_app/lifespan,
database, network, music files, settings or installation cache are opened.
Pillow only creates tiny synthetic images in memory; original_artwork remains
the actual production validator. Cache/render/source/filesystem boundaries are
fakes, not a claim of native decoder/transport/filesystem validation.
"""
import ast
import base64
from copy import deepcopy
import gzip
import hashlib
from io import BytesIO
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from fastapi import FastAPI, HTTPException
from fastapi.testclient import TestClient
from PIL import Image

from core import api
from core.models import RemoteAsset, RemoteOriginal, RemoteSource
from core.offline import install_offline_routes
from core.remote_offline import RemoteOfflineCache


ASSET = "00000000-0000-4000-8000-000000001001"
LIBRARY = "00000000-0000-4000-8000-000000002001"
OWNER = "synthetic-artwork-owner 🎵"
AUDIO_HASH = "a" * 64
REMOTE_HASH = "b" * 64
CASES = []


def image(format, color, size=(3, 2)):
    with BytesIO() as data:
        Image.new("RGB", size, color).save(data, format=format)
        return data.getvalue()


IMAGES = {
    "local_original": (image("PNG", (90, 30, 10)), "image/png"),
    "remote_original": (image("JPEG", (30, 90, 10)), "image/jpeg"),
    "override": (image("WEBP", (10, 30, 90)), "image/webp"),
    "local_384": (image("WEBP", (120, 30, 10)), "image/webp"),
    "local_960": (image("WEBP", (150, 30, 10)), "image/webp"),
    "remote_384": (image("WEBP", (30, 120, 10)), "image/webp"),
    "remote_960": (image("WEBP", (30, 150, 10)), "image/webp"),
    "override_384": (image("WEBP", (10, 30, 120)), "image/webp"),
    "override_960": (image("WEBP", (10, 30, 150)), "image/webp"),
    "invalid_original": (b"synthetic unsupported original", "image/png"),
}


def selected(name):
    return IMAGES[name] if name is not None else None


def snapshot(**changes):
    result = {
        "asset": {"id": ASSET, "library_id": LIBRARY, "relative_path": "synthetic.flac",
                  "status": "available", "content_hash": AUDIO_HASH},
        "library": {"id": LIBRARY, "root": "synthetic-library", "root_identity": "synthetic", "status": "ready"},
        "remote": None,
        "source": {"library_id": LIBRARY, "generation": 7, "enabled": True},
        "verified": {"asset_id": ASSET, "source_revision": "synthetic-revision", "source_generation": 7,
                     "sha256": REMOTE_HASH, "size": 4, "verified_at": 0},
        "row_missing": False, "hidden": False, "embedded": True, "override": None,
        "local_art": {"0": "local_original", "384": "local_384", "960": "local_960"},
        "remote_art": {"0": "remote_original", "384": "remote_384", "960": "remote_960"},
        "rendered_override": {"384": "override_384", "960": "override_960"},
        "resolve_error": None, "checked_error": None, "source_error": None, "remote_error": None,
    }
    result.update(deepcopy(changes))
    return result


def actor(**changes):
    result = {"user_id": OWNER, "admin": False, "library_ids": [LIBRARY]}
    result.update(changes)
    return result


class BoundaryDB:
    def __init__(self, state, calls):
        self.state, self.calls = state, calls

    def execute(self, statement):
        self.calls.append({"kind": "joined_artwork_read"})
        # Compile the actual SQLAlchemy statement to prove the route still asks
        # for its real models/joins. We do not execute SQL or mirror its logic.
        assert "artwork_overrides" in str(statement) and "artwork_states" in str(statement)
        if self.state["row_missing"]:
            return SimpleNamespace(first=lambda: None)
        override = selected(self.state["override"])[0] if self.state["override"] else None
        row = (SimpleNamespace(**self.state["asset"]), SimpleNamespace(**self.state["library"]),
               SimpleNamespace(**self.state["remote"]) if self.state["remote"] else None,
               self.state["hidden"], self.state["embedded"],
               override, hashlib.sha256(override).hexdigest() if override else None)
        return SimpleNamespace(first=lambda: row)

    def get(self, model, identity):
        self.calls.append({"kind": "db_get", "model": model.__name__})
        key = {RemoteAsset: "remote", RemoteSource: "source", RemoteOriginal: "verified"}[model]
        value = self.state[key]
        return SimpleNamespace(**deepcopy(value)) if value is not None else None


def artwork_node():
    source = Path(api.__file__).read_text(encoding="utf-8")
    tree = ast.parse(source, filename=str(api.__file__))
    create = next(node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name == "create_app")
    return next(node for node in create.body if isinstance(node, ast.FunctionDef) and node.name == "artwork")


def run(name, *, mode="normal", method="GET", size=None, user=None, state=None,
        if_none_match=None, revision=None, asset_id=ASSET, auth_error=None):
    state = deepcopy(state or snapshot())
    user = deepcopy(user or actor())
    calls = []
    db = BoundaryDB(state, calls)

    def auth():
        if auth_error:
            raise HTTPException(*auth_error)
        return SimpleNamespace(**user)

    def resolve(asset, _db):
        calls.append({"kind": "resolve_local"})
        if state["resolve_error"]:
            raise HTTPException(*state["resolve_error"])
        return Path("synthetic.flac")

    def checked(asset, _db):
        calls.append({"kind": "checked_local"})
        if state["checked_error"]:
            raise HTTPException(*state["checked_error"])
        return Path("synthetic.flac")

    def local_original(_path):
        calls.append({"kind": "local_original"})
        return selected(state["local_art"]["0"])

    def local_thumbnail(path, edge, **kwargs):
        calls.append({"kind": "local_cache", "size": edge, **kwargs})
        return selected(state["local_art"][str(edge)])

    def override_cached(key, render):
        calls.append({"kind": "override_cache", "key": list(key)})
        return render()

    def renderer(art, edge):
        assert art == selected(state["override"])
        calls.append({"kind": "override_render", "size": edge})
        return selected(state["rendered_override"][str(edge)])

    def remote_art(asset, _db, edge):
        calls.append({"kind": "remote_art", "size": edge})
        if state["remote_error"]:
            raise HTTPException(*state["remote_error"])
        return selected(state["remote_art"][str(edge)])

    def accessible(_db, current, identity):
        calls.append({"kind": "accessible_asset"})
        if state["row_missing"] or identity != ASSET or (not current.admin and LIBRARY not in current.library_ids):
            raise HTTPException(404, "곡을 찾을 수 없습니다.")
        return SimpleNamespace(**state["asset"])

    def adapter(source):
        calls.append({"kind": "source_adapter"})
        if state["source_error"]:
            raise HTTPException(*state["source_error"])
        return None

    app = FastAPI()
    remote_artwork = SimpleNamespace(get=remote_art)
    if mode == "normal":
        namespace = dict(vars(api), app=app, auth=auth, session=lambda: db, resolve_asset=resolve,
                         thumbnail_cache=SimpleNamespace(get=local_thumbnail, _get=override_cached),
                         artwork_renderer=renderer, remote_artwork=remote_artwork)
        exec(compile(ast.Module(body=[artwork_node()], type_ignores=[]), str(api.__file__), "exec"), namespace)
        path = f"/api/assets/{asset_id}/artwork"
        parameters = {} if size is None else {"size": size}
    else:
        install_offline_routes(app, auth, lambda: db, accessible, None, None, None, None,
                               SimpleNamespace(adapter=adapter), remote_artwork,
                               RemoteOfflineCache.__new__(RemoteOfflineCache))
        path = f"/api/offline/assets/{asset_id}/artwork"
        parameters = {"revision": revision if revision is not None else REMOTE_HASH if state["remote"] else AUDIO_HASH}
        if size is not None:
            parameters["size"] = size  # Undeclared query keys must not resize offline local art.
    headers = {} if if_none_match is None else {"If-None-Match": if_none_match}
    with patch("core.offline.checked_original", side_effect=checked), patch("core.offline.artwork_for", side_effect=local_original):
        with TestClient(app) as client:
            response = client.request(method, path, params=parameters, headers=headers)
    case = {"name": name, "mode": mode, "method": method, "path": path, "query": parameters,
            "request_headers": headers, "actor": user, "snapshot": state, "auth_error": auth_error,
            "status": response.status_code, "headers": dict(response.headers),
            "body_base64": base64.b64encode(response.content).decode("ascii"), "calls": calls}
    CASES.append(case)
    return case


def remote_state(**changes):
    return snapshot(remote={"asset_id": ASSET, "source_id": LIBRARY, "external_id": "synthetic external 🎵",
                            "revision": "synthetic-revision"}, **changes)


for edge in (None, 0, 384, 960):
    label = "default" if edge is None else str(edge)
    run("normal_local_" + label, size=edge)
    run("normal_remote_" + label, size=edge, state=remote_state())
    run("normal_override_" + label, size=edge, state=snapshot(override="override"))

for edge in (384, 960):
    baseline = next(case for case in CASES if case["name"] == "normal_local_" + str(edge))
    etag = baseline["headers"]["etag"]
    for label, condition in (("exact", etag), ("weak", "W/" + etag), ("comma", ' "other" , W/' + etag + ' , "third"'),
                             ("wildcard", "*"), ("comma_wildcard", '"other", *'), ("mismatch", '"other"'),
                             ("lowercase_weak", "w/" + etag)):
        run("normal_conditional_" + str(edge) + "_" + label, size=edge, if_none_match=condition)
    run("normal_other_user_" + str(edge), size=edge, user=actor(user_id="synthetic-other"))
run("normal_original_ignores_conditional", size=0, if_none_match="*")
for edge in (0, 384, 960):
    run("normal_hidden_" + str(edge), size=edge, state=snapshot(hidden=True, override="override"), if_none_match="*")
    run("normal_missing_art_" + str(edge), size=edge, state=snapshot(local_art={"0": None, "384": None, "960": None}))
    run("normal_remote_hidden_disabled_" + str(edge), size=edge, state=remote_state(hidden=True, source_error=(409, "합성 source disabled")))
run("normal_override_bypasses_mount", state=snapshot(override="override", resolve_error=(409, "합성 mount error")))
run("normal_hidden_bypasses_mount", size=384, state=snapshot(hidden=True, resolve_error=(409, "합성 mount error")))
run("normal_original_invalid_header_422", state=snapshot(local_art={"0": "invalid_original", "384": "local_384", "960": "local_960"}))
run("normal_override_original_invalid_header_422", state=snapshot(override="invalid_original"))
run("normal_thumbnail_render_missing", size=384, state=snapshot(override="override", rendered_override={"384": None, "960": "override_960"}))
run("normal_no_embedded_hint", size=384, state=snapshot(embedded=False))
run("normal_mount_error_even_conditional", size=384, if_none_match="*", state=snapshot(resolve_error=(409, "합성 mount error")))
run("normal_missing_row_404", state=snapshot(row_missing=True))
run("normal_foreign_library_404", size=384, user=actor(library_ids=[]), if_none_match="*")
run("normal_admin_ignores_scope", user=actor(admin=True, library_ids=[]))
run("normal_auth_revoked_401", auth_error=(401, "합성 token revoked"))
run("normal_HEAD_405", method="HEAD")
for value in (1, 385, 959, 961, -1, "bad", "384.5"):
    run("normal_invalid_size_" + str(value), size=value)
run("normal_leading_zero_size", size="0384")

for mode in ("local", "remote"):
    current = snapshot() if mode == "local" else remote_state()
    for method in ("GET", "HEAD"):
        run("offline_" + mode + "_" + method, mode="offline", method=method, state=current)
        run("offline_" + mode + "_hidden_override_ignored_" + method, mode="offline", method=method,
            state=dict(current, hidden=True, override="override"))
        run("offline_" + mode + "_missing_art_" + method, mode="offline", method=method,
            state=dict(current, local_art={"0": None, "384": None, "960": None}, remote_art={"0": None, "384": None, "960": None}))
    baseline = next(case for case in CASES if case["name"] == "offline_" + mode + "_GET")
    run("offline_" + mode + "_conditional_ignored", mode="offline", state=current, if_none_match=baseline["headers"]["etag"])
    run("offline_" + mode + "_size_query_ignored", mode="offline", state=current, size=384)
    run("offline_" + mode + "_wrong_hash_409", mode="offline", state=current, revision="c" * 64)

run("offline_pending_remote_409", mode="offline", state=remote_state(verified=None))
for key, value in (("source_generation", 8), ("source_revision", "old"), ("size", 0), ("sha256", "A" * 64)):
    verified = snapshot()["verified"]
    verified[key] = value
    run("offline_remote_invalid_verified_" + key, mode="offline", state=remote_state(verified=verified))
run("offline_remote_source_disabled_409", mode="offline", state=remote_state(source_error=(409, "합성 source disabled")))
run("offline_remote_provider_error_502", mode="offline", state=remote_state(remote_error=(502, "합성 provider error")))
run("offline_local_changed_409", mode="offline", state=snapshot(checked_error=(409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요.")))
run("offline_local_changed_before_hash_409", mode="offline", revision="c" * 64,
    state=snapshot(checked_error=(409, "원본이 변경됐습니다. 스캔 후 다운로드를 갱신하세요.")))
run("offline_foreign_library_404", mode="offline", user=actor(library_ids=[]))
run("offline_missing_asset_404", mode="offline", state=snapshot(row_missing=True))
run("offline_admin_ignores_scope", mode="offline", user=actor(admin=True, library_ids=[]))
run("offline_auth_revoked_401", mode="offline", auth_error=(401, "합성 token revoked"))
run("offline_invalid_uuid_422", mode="offline", asset_id="bad")
run("offline_invalid_revision_422", mode="offline", revision="BAD")


def verify():
    by_name = {case["name"]: case for case in CASES}
    assert by_name["normal_HEAD_405"]["status"] == 405
    assert by_name["normal_original_invalid_header_422"]["status"] == 422
    for case in CASES:
        raw = base64.b64decode(case["body_base64"])
        headers = case["headers"]
        if case["status"] == 200:
            if case["mode"] == "offline":
                if case["method"] == "GET":
                    digest = hashlib.sha256(raw).hexdigest()
                    assert headers["x-content-sha256"] == digest and headers["etag"] == '"' + digest + '"'
                else:
                    assert not raw and int(headers["content-length"]) > 0
            elif case["query"].get("size", 0) in (0, None):
                assert "etag" not in headers and headers["cache-control"] == "private, no-store"
                assert headers["vary"] == "Authorization, X-Music-User" and headers["x-content-type-options"] == "nosniff"
            else:
                digest = hashlib.sha256(case["actor"]["user_id"].encode() + b"\0" + raw).hexdigest()
                assert headers["etag"] == '"' + digest + '"'
                assert headers["cache-control"] == "private, no-cache" and headers["vary"] == "Authorization, X-Music-User"
        if case["status"] in (204, 304):
            assert not raw
        if case["status"] == 304:
            assert "content-type" not in headers and "content-length" not in headers
            assert headers["cache-control"] == "private, no-cache" and headers["x-content-type-options"] == "nosniff"
    assert by_name["normal_other_user_384"]["headers"]["etag"] != by_name["normal_local_384"]["headers"]["etag"]
    for mode in ("local", "remote"):
        for method in ("GET", "HEAD"):
            original = by_name["offline_" + mode + "_" + method]
            ignored = by_name["offline_" + mode + "_hidden_override_ignored_" + method]
            assert original["headers"] == ignored["headers"] and original["body_base64"] == ignored["body_base64"]


verify()
output = {
    "schema": 1,
    "production_routes": ["core/api.py:create_app.artwork", "core/offline.py:install_offline_routes.artwork"],
    "boundaries": ["DB joined read/get", "accessible_asset", "source adapter", "local path/checked original",
                   "thumbnail cache", "override renderer", "remote artwork", "artwork_for"],
    "omitted": ["real PostgreSQL/auth token resolver", "source HTTP transport/cancellation", "filesystem/embedded art extraction",
                "real thumbnail cache/decoder", "32MiB/20MP original image admission", "server middleware/compression"],
    "images": {key: {"mime": mime, "base64": base64.b64encode(data).decode("ascii"),
                     "sha256": hashlib.sha256(data).hexdigest()} for key, (data, mime) in IMAGES.items()},
    "cases": CASES,
}
destination = Path(__file__).resolve().parents[1] / "artwork_http_fixture.json.gz"
raw = json.dumps(output, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode()
destination.write_bytes(gzip.compress(raw, mtime=0))
print(json.dumps({"http_cases": len(CASES), "normal": sum(case["mode"] == "normal" for case in CASES),
                  "offline": sum(case["mode"] == "offline" for case in CASES), "json_bytes": len(raw),
                  "gzip_bytes": destination.stat().st_size}))
