import hashlib
import shutil
from datetime import datetime, timedelta, timezone
from uuid import uuid4

import httpx
import pytest
from mutagen.id3 import TIT2
from mutagen.wave import WAVE
from sqlalchemy import select

from core.models import FileAsset
from core.providers import NavidromeAdapter
from core.rules import Rule, evaluate, validate_tree
from conftest import make_song


def cond(field, op, value=None):
    return {"kind": "condition", "field": field, "op": op, "value": value}


def catalog(client, **kwargs):
    response = client.post("/api/catalog/query", json=kwargs)
    assert response.status_code == 200, response.text
    return response.json()


def test_nested_filters_unicode_and_missing():
    rule = Rule.model_validate({"kind": "all", "children": [
        {"kind": "any", "children": [cond("genre", "contains", "Anime"), cond("genre", "contains", "J-Pop")]},
        cond("year", "gte", 2000),
        {"kind": "not", "children": [cond("user.vocal", "eq", "instrumental")]},
    ]})
    assert evaluate(rule, {"genre": ["anime"], "year": 2020, "user.vocal": ["female"]}) is True
    assert evaluate(rule, {"genre": ["Anime"], "year": 2020}) is None
    assert evaluate(Rule.model_validate(cond("artist", "eq", "ＡＩＭＥＲ")), {"artist": ["Aimer"]}) is True
    assert evaluate(Rule.model_validate(cond("year", "missing")), {}) is True
    with pytest.raises(ValueError):
        Rule.model_validate(cond("year", "gte", "DROP TABLE"))


def test_rule_depth_bound():
    value = cond("genre", "eq", "Anime")
    for _ in range(10):
        value = {"kind": "not", "children": [value]}
    with pytest.raises(ValueError):
        validate_tree(Rule.model_validate(value))


def test_media_range_tickets_expiry_and_revocation(environment):
    from core.media import issue_ticket
    client, root, library, _ = environment
    make_song(root / "one.wav")
    client.post(f"/api/libraries/{library}/scan")
    asset = catalog(client)["items"][0]["id"]
    scoped = client.post('/api/tokens', json={'user_id': 'listener', 'library_ids': [library]}).json()
    ticket = client.post(f'/api/assets/{asset}/playback-ticket', headers={'Authorization': f"Bearer {scoped['token']}"}).json()['url']
    result = client.get(ticket, headers={'Range': 'bytes=0-15', 'Authorization': ''})
    assert result.status_code == 206
    assert result.content == (root / 'one.wav').read_bytes()[:16]
    assert result.headers['cache-control'] == 'private, no-store'
    assert client.get(ticket[:-1] + ('a' if ticket[-1] != 'a' else 'b')).status_code == 401
    expired = issue_ticket('owner-secret-token-for-tests', asset, 'test', ttl=-1)
    assert client.get(f'/api/media/{asset}?ticket={expired}').status_code == 401
    client.delete(f"/api/tokens/{scoped['id']}")
    assert client.get(ticket).status_code == 403
    assert client.post(f'/api/assets/{asset}/playback-ticket', headers={'Authorization': ''}).status_code == 401
    current = client.post(f'/api/assets/{asset}/playback-ticket').json()['url']
    root.rename(root.with_name('nas-unmounted'))
    root.mkdir()
    assert client.get(current).status_code == 409


def test_navidrome_state_provenance_and_source_ambiguity(environment):
    from core.sync import sync_state, INSTANCE
    from core.models import ProviderMapping
    client, root, library, app = environment
    make_song(root / 'one.wav')
    make_song(root / 'two.wav', title='Second')
    client.post(f'/api/libraries/{library}/scan')
    class Source:
        def songs(self):
            return iter([
                {'id': 'remote-1', 'path': 'one.wav', 'starred': '2026-01-01', 'userRating': 5, 'playCount': 7},
                {'id': 'ambiguous-1', 'path': 'two.wav'},
                {'id': 'ambiguous-2', 'path': 'two.wav'},
                {'id': 'unmatched', 'path': '../one.wav'},
            ])
    with app.state.factory() as db:
        report = sync_state(db, Source(), library, 'owner')
        assert report['mapped'] == 1 and report['ambiguous'] == 3
        mapping = db.scalar(select(ProviderMapping).where(ProviderMapping.instance == INSTANCE))
        asset_id = mapping.asset_id
    rows = catalog(client, rule=cond('favorite', 'eq', True))['items']
    assert len(rows) == 1
    assert rows[0]['metadata']['rating'] == 5
    assert rows[0]['metadata']['navidrome_play_count'] == 7
    assert rows[0]['metadata']['play_count'] == 0
    provenance = client.get(f'/api/assets/{asset_id}/provenance').json()
    assert provenance['navidrome_user_state']['values']['rating'] == 5
    scoped = client.post('/api/tokens', json={'user_id': 'guest', 'library_ids': [library]}).json()
    result = client.post('/api/catalog/query', json={'rule': cond('favorite', 'eq', True)}, headers={'Authorization': f"Bearer {scoped['token']}"})
    assert result.json()['total'] == 0


def test_navidrome_copy_preserves_order_duplicates_and_never_writes_source(environment, monkeypatch):
    from core.models import ProviderMapping
    from core.sync import INSTANCE
    client, root, library, app = environment
    make_song(root / 'one.wav')
    client.post(f'/api/libraries/{library}/scan')
    asset_id = catalog(client)['items'][0]['id']
    with app.state.factory() as db:
        db.add(ProviderMapping(instance=INSTANCE, external_id='song', asset_id=asset_id))
        db.commit()
    from fastapi.testclient import TestClient
    from core.api import create_app
    from core.settings import Settings
    calls = []
    source_entries = [{'id': 'song'}, {'id': 'song'}]
    def fake(self, method, parameters=None, **kwargs):
        calls.append(method)
        return {'playlist': {'name': 'Original', 'entry': source_entries}}
    monkeypatch.setattr(NavidromeAdapter, 'call', fake)
    configured = create_app(Settings(str(app.state.engine.url), 'owner-secret-token-for-tests', [root],
                                     navidrome_url='http://source.invalid'))
    with TestClient(configured, headers=dict(client.headers)) as controller:
        result = controller.post('/api/providers/navidrome/playlists/source/copy')
        assert result.status_code == 201
        assert result.json()['entries'] == [asset_id, asset_id]
        copied = result.json()['id']
        controller.delete(f'/api/playlists/{copied}?expected_version=1')
        assert calls == ['getPlaylist']
        source_entries.append({'id': 'unlinked'})
        assert controller.post('/api/providers/navidrome/playlists/source/copy').status_code == 409
        assert controller.get('/api/playlists').json() == []
    configured.state.engine.dispose()


def test_scan_is_read_only_move_keeps_ids_and_tags(environment):
    client, root, library, _ = environment
    song = root / "album" / "曲.wav"
    make_song(song)
    digest = hashlib.sha256(song.read_bytes()).hexdigest()
    report = client.post(f"/api/libraries/{library}/scan").json()
    assert report["added"] == 1
    before = catalog(client)["items"][0]
    assert hashlib.sha256(song.read_bytes()).hexdigest() == digest
    response = client.put(f"/api/assets/{before['id']}/user-tags", json={"values": {"mood": ["calm", "nostalgic"]}, "expected_version": 0})
    assert response.status_code == 200
    song.rename(root / "renamed.wav")
    assert client.post(f"/api/libraries/{library}/scan").json()["moved"] == 1
    after = catalog(client, rule=cond("user.mood", "eq", "calm"))["items"][0]
    assert (after["id"], after["recording_id"]) == (before["id"], before["recording_id"])
    audio = WAVE(root / "renamed.wav")
    audio.tags.add(TIT2(encoding=3, text="새 제목"))
    audio.save()
    client.post(f"/api/libraries/{library}/scan")
    latest = catalog(client, query="새 제목")["items"][0]
    assert latest["user_tags"]["mood"] == ["calm", "nostalgic"]
    assert latest["id"] == before["id"]


def test_outage_and_partial_scan_do_not_mark_tracks_missing(environment):
    client, root, library, app = environment
    make_song(root / "one.wav")
    make_song(root / "two.wav", title="second")
    client.post(f"/api/libraries/{library}/scan")
    moved_root = root.with_name("disconnected")
    root.rename(moved_root)
    report = client.post(f"/api/libraries/{library}/scan").json()
    assert report["status"] == "unavailable"
    assert catalog(client)["total"] == 2
    assert all(not song["available"] for song in catalog(client)["items"])
    with app.state.factory() as db:
        assert all(a.status == "available" for a in db.scalars(select(FileAsset)))
    moved_root.rename(root)
    (root / "one.wav").unlink()
    (root / "broken.wav").write_bytes(b"not music")
    assert client.post(f"/api/libraries/{library}/scan").json()["status"] == "partial"
    with app.state.factory() as db:
        assert all(a.status == "available" for a in db.scalars(select(FileAsset)))
    (root / "broken.wav").unlink()
    assert client.post(f"/api/libraries/{library}/scan").json()["missing"] == 1


def test_ambiguous_duplicate_files_are_not_merged(environment):
    client, root, library, _ = environment
    make_song(root / "a.wav")
    shutil.copyfile(root / "a.wav", root / "b.wav")
    client.post(f"/api/libraries/{library}/scan")
    previous = {r["id"] for r in catalog(client)["items"]}
    (root / "a.wav").rename(root / "c.wav")
    (root / "b.wav").rename(root / "d.wav")
    report = client.post(f"/api/libraries/{library}/scan").json()
    assert report["moved"] == 0 and report["added"] == 2
    current = {r["id"] for r in catalog(client, include_unavailable=False)["items"]}
    assert previous.isdisjoint(current)


def test_acl_token_revocation_and_playlist_conflicts(environment):
    client, root, library, _ = environment
    make_song(root / "one.wav")
    client.post(f"/api/libraries/{library}/scan")
    asset = catalog(client)["items"][0]
    body = {"name": "Anime", "kind": "SMART", "rule": cond("genre", "eq", "Anime")}
    saved = client.post("/api/playlists", json=body).json()
    assert client.get(f"/api/playlists/{saved['id']}/items").json()["total"] == 1
    assert client.put(f"/api/playlists/{saved['id']}", json={**body, "expected_version": 1}).status_code == 200
    assert client.put(f"/api/playlists/{saved['id']}", json={**body, "expected_version": 1}).status_code == 409
    token = client.post("/api/tokens", json={"user_id": "guest", "library_ids": []}).json()
    owner_header = client.headers["Authorization"]
    client.headers["Authorization"] = "Bearer " + token["token"]
    assert catalog(client)["total"] == 0
    assert client.get(f"/api/assets/{asset['id']}/provenance").status_code == 404
    assert client.get(f"/api/playlists/{saved['id']}/items").status_code == 404
    assert client.post(f"/api/libraries/{library}/scan").status_code == 403
    client.headers["Authorization"] = owner_header
    client.delete(f"/api/tokens/{token['id']}")
    client.headers["Authorization"] = "Bearer " + token["token"]
    assert client.get("/api/status").status_code == 401


def test_static_order_duplicates_and_event_idempotency(environment):
    client, root, library, _ = environment
    make_song(root / "one.wav")
    client.post(f"/api/libraries/{library}/scan")
    asset = catalog(client)["items"][0]
    saved = client.post("/api/playlists", json={"name": "repeat", "kind": "STATIC", "entries": [asset["id"], asset["id"]]}).json()
    result = client.get(f"/api/playlists/{saved['id']}/items").json()
    assert [r["id"] for r in result["items"]] == [asset["id"], asset["id"]]
    event = {"event_id": str(uuid4()), "asset_id": asset["id"], "source": "test-endpoint", "session_id": "session-1",
             "played_at": (datetime.now(timezone.utc) - timedelta(minutes=1)).isoformat(), "listened_seconds": 10}
    assert client.post("/api/history", json=event).json()["duplicate"] is False
    assert client.post("/api/history", json=event).json()["duplicate"] is True
    assert catalog(client)["items"][0]["metadata"]["play_count"] == 1
    assert client.post("/api/history", json={**event, "session_id": "other"}).status_code == 409


def test_navidrome_probe_uses_token_and_never_writes():
    from urllib.parse import parse_qs
    called = []
    def respond(request):
        params = parse_qs(request.content.decode())
        assert params["t"][0] == hashlib.md5(("password" + params["s"][0]).encode()).hexdigest()
        assert "p" not in params
        method = request.url.path.split('/')[-1]
        called.append(method)
        assert method in {"ping.view", "getPlaylists.view"}
        return httpx.Response(200, json={"subsonic-response": {"status": "ok", "serverVersion": "test", "playlists": {"playlist": []}}})
    result = NavidromeAdapter("https://music.invalid", "listener", "password", httpx.MockTransport(respond)).probe()
    assert result["connected"] and result["writes_performed"] is False
    assert called == ["ping.view", "getPlaylists.view"]
