import hashlib
import io
import time
import wave
from urllib.parse import parse_qs
from uuid import uuid4

import httpx
import pytest
from PIL import Image
from sqlalchemy import select

from core.models import FileAsset, Library, PlaylistReceipt, ProviderUserState, RemoteAsset, RemoteOriginal, RemoteSource, SourcePlaylistLink, StateImport
from test_playback import changed, claim


class Upstream:
    def __init__(self):
        output = io.BytesIO()
        with wave.open(output, 'wb') as audio:
            audio.setnchannels(1)
            audio.setsampwidth(2)
            audio.setframerate(8000)
            audio.writeframes(b'\x00\x00' * 8000)
        self.audio = output.getvalue()
        cover = io.BytesIO()
        Image.new('RGB', (8, 8), 'red').save(cover, 'PNG')
        self.cover = cover.getvalue()
        self.songs = [{'id': 'remote-1', 'albumId': 'album-1', 'title': 'Song', 'album': 'Remote album',
            'artist': 'A & B', 'artists': [{'name': 'A'}, {'name': 'B'}], 'size': len(self.audio),
            'duration': 1, 'suffix': 'wav', 'bitRate': 128, 'samplingRate': 8000,
            'channelCount': 1, 'bitDepth': 16, 'coverArt': 'cover-1', 'userRating': 5, 'starred': 'private'}]
        self.fail = False
        self.requests = []
        self.playlist_entries = ['remote-1', 'remote-1', 'missing-1']
        self.playlist_name = 'Source favorites'
        self.playlist_changed = '2026-10-02T00:00:00Z'

    def __call__(self, request):
        params = {k: v[0] for k, v in parse_qs(request.content.decode(), keep_blank_values=True).items()}
        method = request.url.path.split('/')[-1].removesuffix('.view')
        self.requests.append((method, params, dict(request.headers)))
        assert request.method == 'POST' and not request.url.query
        assert 'p' not in params and 'password' not in params
        if method == 'search3':
            offset = int(params.get('songOffset', 0))
            if self.fail and offset:
                return httpx.Response(503)
            body = {'searchResult3': {'song': [] if offset else self.songs}}
        elif method == 'ping':
            body = {'serverVersion': 'test'}
        elif method == 'getPlaylists':
            body = {'playlists': {'playlist': [{'id': 'playlist-1', 'name': self.playlist_name,
                'owner': params['u'], 'songCount': len(self.playlist_entries)}]}}
        elif method == 'getPlaylist':
            assert params['id'] == 'playlist-1'
            body = {'playlist': {'id': 'playlist-1', 'name': self.playlist_name,
                'songCount': len(self.playlist_entries), 'changed': self.playlist_changed,
                'entry': [{'id': song_id, 'title': song_id} for song_id in self.playlist_entries]}}
        elif method == 'getLyricsBySongId':
            body = {'lyricsList': {'structuredLyrics': [{'synced': True, 'line': [{'start': 150, 'value': 'Line'}]}]}}
        elif method == 'getCoverArt':
            return httpx.Response(200, stream=httpx.ByteStream(self.cover), headers={'Content-Type': 'image/png'})
        elif method == 'stream':
            assert params['format'] == 'raw'
            headers = {'Content-Type': 'audio/wav', 'Accept-Ranges': 'bytes'}
            data, status = self.audio, 200
            if requested := request.headers.get('range'):
                lo, hi = requested.removeprefix('bytes=').split('-')
                start = int(lo) if lo else max(0, len(data)-int(hi))
                end = min(int(hi), len(data)-1) if lo and hi else len(data)-1
                headers['Content-Range'] = f'bytes {start}-{end}/{len(data)}'
                data, status = data[start:end+1], 206
            headers['Content-Length'] = str(len(data))
            return httpx.Response(status, stream=httpx.ByteStream(data), headers=headers)
        else:
            raise AssertionError(method)
        return httpx.Response(200, json={'subsonic-response': {'status': 'ok', **body}})


def connect(environment):
    client, _, _, app = environment
    upstream = Upstream()
    app.state.sources.transport = httpx.MockTransport(upstream)
    result = client.post('/api/sources/navidrome', json={'name': 'Remote', 'url': 'https://music.example.test',
        'username': 'listener', 'password': 'private-password'})
    assert result.status_code == 201, result.text
    source = result.json()
    for _ in range(100):
        job = client.get('/api/scans/' + source['job']['id']).json()
        if job['status'] not in {'queued', 'running'}:
            break
        time.sleep(.02)
    assert job['status'] == 'complete', job
    items = client.post('/api/catalog/query', json={'library_ids': [source['id']]}).json()['items']
    return client, app, upstream, source['id'], items[0]['id']


def test_registration_catalog_encryption_and_account_state_isolation(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    listing = client.get('/api/sources')
    assert 'private-password' not in listing.text and 'credential' not in listing.text
    with app.state.factory() as db:
        source = db.get(RemoteSource, library_id)
        assert 'private-password' not in source.credential
        asset = db.get(FileAsset, asset_id)
        assert asset.content_hash == '' and db.get(RemoteAsset, asset.id).revision
        assert 'userRating' not in asset.raw_tags['opensubsonic'] and 'starred' not in asset.raw_tags['opensubsonic']
    artists = client.get('/api/browse/artists').json()
    assert {row['name'] for row in artists['items']} >= {'A', 'B'}
    pref = client.get(f'/api/assets/{asset_id}/preferences').json()
    assert not pref['favorite'] and pref['rating'] == 0


def test_failed_page_keeps_catalog_then_stable_ids_and_missing(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    def last_success():
        return next(row['last_successful_scan'] for row in client.get('/api/libraries').json()
                    if row['id'] == library_id)
    initial_success = last_success()
    assert initial_success is not None
    upstream.fail = True
    upstream.songs[0]['title'] = 'Changed'
    assert client.post(f'/api/libraries/{library_id}/scan').status_code == 400
    assert last_success() == initial_success
    with app.state.factory() as db:
        assert db.get(FileAsset, asset_id).tags['title'] == 'Song'
        assert db.get(FileAsset, asset_id).status == 'available'
    upstream.fail = False
    report = client.post(f'/api/libraries/{library_id}/scan').json()
    assert report['updated'] == 1
    assert last_success() == report['finished_at']
    with app.state.factory() as db:
        assert db.get(FileAsset, asset_id).tags['title'] == 'Changed'
    upstream.songs = []
    assert client.post(f'/api/libraries/{library_id}/scan').json()['missing'] == 1


def test_original_range_head_and_tickets_without_hash_fabrication(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    link = client.post(f'/api/assets/{asset_id}/playback-ticket').json()['url']
    full = client.get(link)
    assert full.status_code == 200 and full.content == upstream.audio
    assert hashlib.sha256(full.content).digest() == hashlib.sha256(upstream.audio).digest()
    part = client.get(link, headers={'Range': 'bytes=8-127'})
    assert part.status_code == 206 and part.content == upstream.audio[8:128]
    assert part.headers['content-range'] == f'bytes 8-127/{len(upstream.audio)}'
    assert client.head(link).content == b''
    assert client.get(link, headers={'Range': 'bytes=0-10,20-30'}).status_code == 416
    assert client.get(f'/api/assets/{asset_id}/stream').content == upstream.audio
    state = client.put('/api/playback/current').json()
    state = changed(client, state, 'replace', source={'asset_ids': [asset_id]})
    held = claim(client, state)
    ticket = client.post(f"/api/playback/sessions/{state['id']}/output/ticket", json={
        'generation': held['session']['output']['generation'], 'lease_token': held['lease_token']})
    assert ticket.status_code == 200, ticket.text
    assert ticket.json()['cache_current'] is None
    assert client.get(ticket.json()['url']).content == upstream.audio


def test_remote_offline_prepares_real_hash_and_serves_verified_ranges(environment):
    client, root, _, app = environment
    app.state.remote_offline.directory = root.parent / 'remote-originals'
    client, app, upstream, library_id, asset_id = connect(environment)
    requested = {'asset_ids': [asset_id]}
    pending = client.post('/api/offline/manifest', json=requested).json()
    assert pending['pending_remote'] == [asset_id] and pending['items'] == []
    prepared = client.post(f'/api/offline/assets/{asset_id}/prepare')
    assert prepared.status_code == 200, prepared.text
    digest = hashlib.sha256(upstream.audio).hexdigest()
    assert prepared.json() == {'id': asset_id, 'sha256': digest, 'bytes': len(upstream.audio)}
    manifest = client.post('/api/offline/manifest', json=requested).json()
    assert manifest['pending_remote'] == [] and len(manifest['items']) == 1
    assert manifest['items'][0]['sha256'] == digest
    url = manifest['items'][0]['content_url']
    full = client.get(url)
    assert full.content == upstream.audio and full.headers['x-content-sha256'] == digest
    part = client.get(url, headers={'Range': 'bytes=100-199'})
    assert part.status_code == 206 and part.content == upstream.audio[100:200]
    assert client.head(url).status_code == 200 and client.head(url).content == b''
    for kind in ('artwork', 'lyrics'):
        extra = client.get(f'/api/offline/assets/{asset_id}/{kind}?revision={digest}')
        assert extra.status_code == 200
        assert hashlib.sha256(extra.content).hexdigest() == extra.headers['x-content-sha256']
    limited = client.post('/api/tokens', json={'user_id':'limited-offline','library_ids':[]}).json()['token']
    headers = {'Authorization': 'Bearer '+limited}
    assert client.post(f'/api/offline/assets/{asset_id}/prepare', headers=headers).status_code == 404
    assert client.get(url, headers=headers).status_code == 404


def test_remote_offline_refresh_detects_silent_same_size_change(environment):
    client, root, _, app = environment
    app.state.remote_offline.directory = root.parent / 'remote-originals'
    client, app, upstream, _, asset_id = connect(environment)
    old = client.post(f'/api/offline/assets/{asset_id}/prepare').json()['sha256']
    with app.state.factory() as db:
        row = db.get(RemoteOriginal, asset_id)
        row.verified_at = 0
        db.commit()
    before = client.post('/api/offline/manifest', json={'asset_ids':[asset_id]}).json()
    assert before['pending_remote'] == [asset_id]
    upstream.audio = upstream.audio[:-1] + bytes([upstream.audio[-1] ^ 1])
    fresh = client.post(f'/api/offline/assets/{asset_id}/prepare')
    assert fresh.status_code == 200, fresh.text
    new = fresh.json()['sha256']
    assert new != old and new == hashlib.sha256(upstream.audio).hexdigest()
    assert client.get(f'/api/offline/assets/{asset_id}/content?revision={old}').status_code == 503
    after = client.post('/api/offline/manifest', json={'asset_ids':[asset_id]}).json()
    assert after['items'][0]['sha256'] == new and after['pending_remote'] == []
    assert client.get(after['items'][0]['content_url']).content == upstream.audio


def test_remote_offline_eviction_refetches_and_rejects_truncated_source(environment):
    client, root, _, app = environment
    app.state.remote_offline.directory = root.parent / 'remote-originals'
    client, app, upstream, _, asset_id = connect(environment)
    original = upstream.audio
    upstream.audio = original[:-1]
    failed = client.post(f'/api/offline/assets/{asset_id}/prepare')
    assert failed.status_code == 409
    with app.state.factory() as db:
        assert db.get(RemoteOriginal, asset_id) is None
    assert not list(app.state.remote_offline.directory.glob('*.part'))
    upstream.audio = original
    prepared = client.post(f'/api/offline/assets/{asset_id}/prepare').json()
    cache_path = app.state.remote_offline.path(prepared['sha256'])
    cache_path.unlink()
    url = f"/api/offline/assets/{asset_id}/content?revision={prepared['sha256']}"
    assert client.get(url).content == original
    assert cache_path.is_file()


def test_registered_provider_import_uses_personal_account_and_exact_song_ids(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    guest = client.post('/api/tokens', json={'user_id': 'personal-listener', 'library_ids': [library_id]}).json()['token']
    owner_auth = client.headers['Authorization']
    client.headers['Authorization'] = 'Bearer ' + guest
    payload = {'library_id': library_id, 'username': 'personal-login', 'password': 'private-import-password'}
    assert client.post('/api/imports/navidrome/preview', json={**payload, 'url': 'https://other.example'}).status_code == 400
    assert client.post('/api/imports/navidrome/preview', json={**payload, 'configured': True}).status_code == 403
    preview = client.post('/api/imports/navidrome/preview', json=payload)
    assert preview.status_code == 200, preview.text
    report = preview.json()
    assert report['summary']['matched'] == 1 and report['rows'][0]['asset_id'] == asset_id
    assert report['rows'][0]['values']['rating'] == 5
    assert any(method == 'search3' and params['u'] == 'personal-login' for method, params, _ in upstream.requests)
    applied = client.post(f"/api/imports/{report['id']}/apply", json={'revision': report['revision']})
    assert applied.status_code == 200 and applied.json()['applied'] == 1
    preference = client.get(f'/api/assets/{asset_id}/preferences').json()
    assert preference['favorite'] is True and preference['rating'] == 5
    with app.state.factory() as db:
        snapshots = str([row.snapshot for row in db.scalars(select(StateImport))])
        assert 'private-import-password' not in snapshots and 'personal-login' not in snapshots
        assert len(list(db.scalars(select(ProviderUserState)))) == 1
    client.headers['Authorization'] = owner_auth
    owner = client.get(f'/api/assets/{asset_id}/preferences').json()
    assert owner['favorite'] is False and owner['rating'] == 0


def test_registered_provider_import_stale_catalog_requires_new_preview(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    payload = {'library_id': library_id, 'configured': True}
    preview = client.post('/api/imports/navidrome/preview', json=payload)
    assert preview.status_code == 200, preview.text
    upstream.songs[0]['title'] = 'Updated at provider'
    assert client.post(f'/api/libraries/{library_id}/scan').status_code == 200
    apply = client.post(f"/api/imports/{preview.json()['id']}/apply", json={'revision': preview.json()['revision']})
    assert apply.status_code == 409
    with app.state.factory() as db:
        assert list(db.scalars(select(ProviderUserState))) == []


def test_registered_provider_playlist_preview_copy_preserves_order_and_owner(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    guest = client.post('/api/tokens', json={'user_id': 'playlist-listener', 'library_ids': [library_id]}).json()['token']
    owner_auth = client.headers['Authorization']
    client.headers['Authorization'] = 'Bearer ' + guest
    credentials = {'source_id': library_id, 'username': 'private-listener', 'password': 'private-playlist-password'}
    assert client.post('/api/source-playlists/list', json={**credentials, 'configured': True}).status_code == 403
    listed = client.post('/api/source-playlists/list', json=credentials)
    assert listed.status_code == 200, listed.text
    assert listed.json()[0]['id'] == 'playlist-1'
    assert any(method == 'getPlaylists' and params['u'] == 'private-listener' for method, params, _ in upstream.requests)
    selected = {**credentials, 'external_id': 'playlist-1'}
    response = client.post('/api/source-playlists/preview', json=selected)
    assert response.status_code == 200, response.text
    preview = response.json()
    assert [row['status'] for row in preview['rows']] == ['matched', 'matched', 'missing']
    assert preview['matched'] == 2 and preview['missing'] == 1
    body = {**selected, 'name': 'Imported favorites', 'preview_revision': preview['revision'],
            'playlist_id': str(uuid4()), 'operation_id': str(uuid4())}
    assert client.post('/api/source-playlists/copy', json=body).status_code == 422
    body['skip_unmatched'] = True
    imported = client.post('/api/source-playlists/copy', json=body)
    assert imported.status_code == 200, imported.text
    assert imported.json()['entries'] == [asset_id, asset_id]
    assert client.post('/api/source-playlists/copy', json=body).json() == imported.json()
    with app.state.factory() as db:
        receipts = str([row.result for row in db.scalars(select(PlaylistReceipt))])
        assert 'private-playlist-password' not in receipts
    client.headers['Authorization'] = owner_auth
    assert client.get('/api/playlists/' + body['playlist_id']).status_code == 404


def test_registered_provider_playlist_refresh_requires_fresh_source_and_core_version(environment):
    client, _, upstream, library_id, asset_id = connect(environment)
    credentials = {'source_id': library_id, 'configured': True, 'external_id': 'playlist-1'}
    first = client.post('/api/source-playlists/preview', json=credentials).json()
    body = {**credentials, 'name': 'Updated favorites', 'preview_revision': first['revision'],
            'skip_unmatched': True, 'operation_id': str(uuid4()), 'playlist_id': str(uuid4())}
    upstream.playlist_entries = ['remote-1']
    assert client.post('/api/source-playlists/copy', json=body).status_code == 409
    existing = client.post('/api/playlists', json={'name':'Local copy', 'kind':'STATIC', 'entries':[asset_id]}).json()
    current = client.post('/api/source-playlists/preview', json=credentials).json()
    body.update(preview_revision=current['revision'], playlist_id=existing['id'], expected_version=existing['version'],
                operation_id=str(uuid4()))
    edited = client.put('/api/playlists/' + existing['id'], json={'name':'Edited locally', 'kind':'STATIC',
        'entries':[asset_id,asset_id], 'expected_version':existing['version']})
    assert edited.status_code == 200
    assert client.post('/api/source-playlists/copy', json=body).status_code == 409
    body.update(expected_version=edited.json()['version'], operation_id=str(uuid4()))
    refreshed = client.post('/api/source-playlists/copy', json=body)
    assert refreshed.status_code == 200, refreshed.text
    assert refreshed.json()['entries'] == [asset_id]
    assert refreshed.json()['version'] == edited.json()['version'] + 1


def test_linked_provider_playlist_auto_pull_protects_local_edits_and_password(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    token = client.post('/api/tokens', json={'user_id':'linked-listener','library_ids':[library_id]}).json()['token']
    client.headers['Authorization'] = 'Bearer ' + token
    creds = {'source_id':library_id, 'external_id':'playlist-1',
             'username':'linked-listener', 'password':'private-sync-password'}
    preview = client.post('/api/source-playlists/preview', json=creds).json()
    payload = {**creds, 'name':'Linked favorites', 'preview_revision':preview['revision'],
               'skip_unmatched':True, 'playlist_id':str(uuid4()), 'operation_id':str(uuid4())}
    copied = client.post('/api/source-playlists/copy', json=payload)
    assert copied.status_code == 200, copied.text
    playlist = copied.json()
    linked = client.post('/api/source-playlists/links/'+playlist['id'], json={
        **creds, 'preview_revision':preview['revision'], 'expected_version':playlist['version'],
        'skip_unmatched':True})
    assert linked.status_code == 200, linked.text
    assert linked.json()['auto_enabled'] and linked.json()['status'] == 'current'
    assert 'private-sync-password' not in linked.text
    with app.state.factory() as db:
        row = db.get(SourcePlaylistLink, playlist['id'])
        assert 'private-sync-password' not in row.credential
        row.checked_at = '2000-01-01T00:00:00+00:00'
        db.commit()
    upstream.playlist_entries = ['remote-1']
    assert app.state.source_playlist_sync.run_due() == playlist['id']
    updated = client.get('/api/playlists/'+playlist['id']).json()
    assert updated['entries'] == [asset_id] and updated['version'] == playlist['version'] + 1
    edited = client.put('/api/playlists/'+playlist['id'], json={
        'name':'Edited in Core', 'kind':'STATIC', 'entries':[asset_id,asset_id],
        'expected_version':updated['version']})
    assert edited.status_code == 200, edited.text
    upstream.playlist_entries = ['remote-1','remote-1','remote-1']
    refreshed = client.post('/api/source-playlists/links/'+playlist['id']+'/refresh')
    assert refreshed.status_code == 200 and refreshed.json()['status'] == 'conflict'
    assert client.get('/api/playlists/'+playlist['id']).json()['entries'] == [asset_id,asset_id]
    paused = client.put('/api/source-playlists/links/'+playlist['id'], json={'auto_enabled':False})
    assert paused.status_code == 200 and not paused.json()['auto_enabled']
    assert client.delete('/api/source-playlists/links/'+playlist['id']).json()['unlinked']
    assert client.get('/api/source-playlists/links').json() == []
    assert client.get('/api/playlists/'+playlist['id']).status_code == 200
    assert not any(method in {'createPlaylist','updatePlaylist','deletePlaylist'} for method, _, _ in upstream.requests)


def test_linked_playlist_preserves_core_when_new_source_song_is_unmapped(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    upstream.playlist_entries = ['remote-1']
    creds = {'source_id':library_id, 'external_id':'playlist-1', 'configured':True}
    preview = client.post('/api/source-playlists/preview', json=creds).json()
    copied = client.post('/api/source-playlists/copy', json={
        **creds, 'name':'Source linked', 'preview_revision':preview['revision'],
        'playlist_id':str(uuid4()), 'operation_id':str(uuid4())}).json()
    link = client.post('/api/source-playlists/links/'+copied['id'], json={
        **creds, 'preview_revision':preview['revision'], 'expected_version':copied['version']})
    assert link.status_code == 200, link.text
    upstream.playlist_entries = ['remote-1', 'new-unmapped']
    result = client.post('/api/source-playlists/links/'+copied['id']+'/refresh')
    assert result.status_code == 200 and result.json()['status'] == 'missing'
    assert client.get('/api/playlists/'+copied['id']).json()['entries'] == [asset_id]
    upstream.playlist_entries = ['remote-1']
    assert client.post('/api/source-playlists/links/'+copied['id']+'/refresh').json()['status'] == 'current'
    assert client.put('/api/sources/'+library_id, json={'name':'Remote','enabled':False}).status_code == 200
    assert client.post('/api/source-playlists/links/'+copied['id']+'/refresh').json()['status'] == 'source_offline'
    assert client.get('/api/playlists/'+copied['id']).json()['entries'] == [asset_id]


def test_linked_playlist_stops_after_core_source_grant_is_revoked(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    owner_auth = client.headers['Authorization']
    token = client.post('/api/tokens', json={'user_id':'revoked-listener','library_ids':[library_id]}).json()
    client.headers['Authorization'] = 'Bearer ' + token['token']
    credentials = {'source_id':library_id, 'external_id':'playlist-1',
                   'username':'revoked-listener', 'password':'private-revoked-password'}
    preview = client.post('/api/source-playlists/preview', json=credentials).json()
    copied = client.post('/api/source-playlists/copy', json={
        **credentials, 'name':'Revocable link', 'preview_revision':preview['revision'],
        'skip_unmatched':True, 'playlist_id':str(uuid4()), 'operation_id':str(uuid4())}).json()
    attached = client.post('/api/source-playlists/links/'+copied['id'], json={
        **credentials, 'preview_revision':preview['revision'],
        'skip_unmatched':True, 'expected_version':copied['version']})
    assert attached.status_code == 200, attached.text
    client.headers['Authorization'] = owner_auth
    assert client.delete('/api/tokens/'+token['id']).status_code == 200
    upstream.playlist_entries = ['remote-1']
    result = app.state.source_playlist_sync.refresh(copied['id'])
    assert result['status'] == 'permission'
    with app.state.factory() as db:
        assert db.get(SourcePlaylistLink, copied['id']).synced_version == copied['version']
    client.headers['Authorization'] = 'Bearer ' + token['token']
    assert client.get('/api/playlists/'+copied['id']).status_code == 401


def test_cover_cache_lyrics_disable_and_library_grants(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    endpoint = f'/api/assets/{asset_id}/artwork?size=384'
    first = client.get(endpoint)
    assert first.status_code == 200 and first.headers['content-type'] == 'image/webp'
    assert client.get(endpoint, headers={'If-None-Match': first.headers['etag']}).status_code == 304
    assert sum(method == 'getCoverArt' for method, _, _ in upstream.requests) == 1
    assert client.get(f'/api/assets/{asset_id}/lyrics').json()['lines'] == [{'time': .15, 'text': 'Line'}]
    assert client.put('/api/sources/'+library_id, json={'name':'Remote','enabled':False}).status_code == 200
    assert client.get(endpoint).status_code == 409
    assert client.get(f'/api/assets/{asset_id}/stream').status_code == 409
    client.headers['Authorization'] = 'Bearer invalid'
    assert client.get(endpoint).status_code == 401
    assert client.get('/api/sources').status_code == 401


def test_remote_transcode_feed_has_no_credentials_in_command(environment, tmp_path):
    import asyncio
    from core.media import resolve_playable
    from core.transcode import command
    client, app, upstream, _, asset_id = connect(environment)
    with app.state.factory() as db:
        source = resolve_playable(db.get(FileAsset, asset_id), db, app.state.sources)
    args = command('ffmpeg', source, {'codec':'mp3','kbps':192,'sample_rate':44100,'channels':2}, .25)
    assert 'pipe:0' in args and args.index('-i') < args.index('-ss')
    assert 'private-password' not in ' '.join(args) and 'music.example' not in ' '.join(args)
    class Writer:
        data = bytearray()
        closed = False
        def write(self, data): self.data.extend(data)
        async def drain(self): pass
        def close(self): self.closed = True
        async def wait_closed(self): pass
    writer = Writer()
    asyncio.run(source.feed(writer))
    assert bytes(writer.data) == upstream.audio and writer.closed


def test_registration_rejects_http_without_opt_in_and_url_credentials(environment):
    client, _, _, app = environment
    app.state.sources.transport = httpx.MockTransport(Upstream())
    body = {'name':'Remote','url':'http://music.example.test','username':'u','password':'p'}
    assert client.post('/api/sources/navidrome', json=body).status_code == 400
    assert client.post('/api/sources/navidrome', json={**body, 'url':'https://u:p@music.example.test'}).status_code == 400
    assert client.get('/api/sources').json() == []


def test_new_validation_errors_never_echo_credentials(environment):
    client, _, _, _ = environment
    result = client.post('/api/sources/navidrome', json={'password':'private-secret-do-not-echo'})
    assert result.status_code == 422 and 'private-secret' not in result.text
    result = client.post('/api/source-playlists/preview', json={
        'source_id':'invalid-uuid', 'external_id':'playlist-1',
        'username':'listener', 'password':'private-playlist-secret-do-not-echo'})
    assert result.status_code == 422 and 'private-playlist-secret' not in result.text
    result = client.post('/api/imports/navidrome/preview', json={
        'library_id':'invalid-uuid', 'username':'listener',
        'password':'private-import-secret-do-not-echo'})
    assert result.status_code == 422 and 'private-import-secret' not in result.text


def test_new_proxy_rejects_redirect_error_body_and_wrong_range(environment):
    client, app, upstream, _, asset_id = connect(environment)
    class Wrapper:
        mode = 'redirect'
        def __call__(self, request):
            if not request.url.path.endswith('/stream.view'):
                return upstream(request)
            if self.mode == 'redirect':
                return httpx.Response(302, headers={'Location':'https://another.example/secret'})
            if self.mode == 'error':
                return httpx.Response(200, text='private upstream diagnostic',headers={'Content-Type':'application/json'})
            return httpx.Response(206, stream=httpx.ByteStream(b'abcd'),headers={'Content-Type':'audio/flac',
                'Content-Length':'4','Content-Range':f'bytes 4-7/{len(upstream.audio)}'})
    wrapper = Wrapper()
    app.state.sources.transport = httpx.MockTransport(wrapper)
    for mode in ('redirect', 'error', 'range'):
        wrapper.mode = mode
        response = client.get(f'/api/assets/{asset_id}/stream', headers={'Range':'bytes=0-3'})
        assert response.status_code == 502 and 'private upstream' not in response.text and 'another.example' not in response.text


def test_remote_album_artist_fallback_does_not_create_collaboration_entity():
    from core.remote_scan import metadata
    from core.artists import parse
    tags, raw = metadata({'id':'song','artist':'A & B','artists':[{'name':'A'},{'name':'B'}]})
    credits, _ = parse(tags, raw)
    assert {credit['name'] for credit in credits} == {'A','B'}


def test_failed_remote_scan_reports_safe_typed_causes_and_keeps_catalog(environment):
    client, app, upstream, library_id, asset_id = connect(environment)
    private = 'synthetic-untrusted-provider-detail'

    class BrokenBody(httpx.SyncByteStream):
        def __init__(self, error):
            self.error = error

        def __iter__(self):
            yield b'{"subsonic-response":'
            raise self.error

    for outcome, expected in (
        ('401', 'authentication'), ('403', 'permission'), ('503', 'connection'),
        ('read_timeout', 'timeout'), ('connect_error', 'connection'),
        ('body_timeout', 'timeout'), ('body_reset', 'connection'),
        ('invalid_json', 'invalid_format'), ('untrusted_protocol_code', 'invalid_format'),
        ('protocol_credentials', 'authentication'), ('source_changed', 'source_changed'),
    ):
        def fail_last_page(request):
            form = parse_qs(request.content.decode())
            if form.get('songOffset', ['0'])[0] == '0':
                return upstream(request)
            if outcome.isdecimal():
                return httpx.Response(int(outcome), text=private)
            if outcome == 'read_timeout':
                raise httpx.ReadTimeout(private, request=request)
            if outcome == 'connect_error':
                raise httpx.ConnectError(private, request=request)
            if outcome in ('body_timeout', 'body_reset'):
                error = TimeoutError(private) if outcome == 'body_timeout' else ConnectionResetError(private)
                return httpx.Response(200, stream=BrokenBody(error))
            if outcome == 'invalid_json':
                return httpx.Response(200, text=private)
            if outcome == 'source_changed':
                with app.state.factory() as db:
                    db.get(RemoteSource, library_id).generation += 1
                    db.commit()
                return upstream(request)
            code = private if outcome == 'untrusted_protocol_code' else 40
            return httpx.Response(200, json={'subsonic-response': {
                'status': 'failed', 'error': {'code': code, 'message': private},
            }})

        app.state.sources.transport = httpx.MockTransport(fail_last_page)
        start = client.post(f'/api/libraries/{library_id}/scans')
        assert start.status_code == 202
        job_id = start.json()['id']
        for _ in range(150):
            response = client.get('/api/scans/' + job_id)
            job = response.json()
            if job['status'] not in {'queued', 'running'}:
                break
            time.sleep(.02)
        assert job['status'] == 'failed', job
        assert job['failure'] == {'code': expected}, job
        assert private not in response.text and 'https://music.example.test' not in response.text
        assert 'private-password' not in response.text and '__musiccore_scan_failure_v1' not in response.text
        with app.state.factory() as db:
            assert db.get(FileAsset, asset_id).status == 'available'
