import base64
import json
import plistlib
from datetime import datetime
from uuid import uuid4

import httpx
import pytest
from sqlalchemy import select

from conftest import make_song
from core.models import ProviderUserState, StateImport
from core.providers import NavidromeAdapter


def setup(environment):
    client, music, library, app = environment
    make_song(music / '日本語' / 'song.wav')
    make_song(music / 'second.wav', title='Second')
    assert client.post(f'/api/libraries/{library}/scan').status_code == 200
    assets = client.post('/api/catalog/query', json={}).json()['items']
    return client, library, app, {r['path']: r['id'] for r in assets}


def csv_document(library, text=None, **kw):
    text = text or 'File Path,Title,Love,Rating,Play Count,Last Played\nD:\\Music\\日本語\\song.wav,Song,true,4.5,23,01/02/2025 12:30\nD:\\Music\\second.wav,Second,false,3,2,\n'
    return {'library_id': library, 'source_root': 'D:\\Music', 'content_base64': base64.b64encode(text.encode()).decode(), **kw}


def preview(client, body):
    response = client.post('/api/imports/musicbee/preview', json=body)
    assert response.status_code == 200, response.text
    return response.json()


def apply(client, report, skip=False):
    return client.post(f"/api/imports/{report['id']}/apply", json={'revision': report['revision'], 'skip_unmatched': skip})


def test_csv_roundtrip_preserves_half_stars_and_repeat_is_idempotent(environment):
    client, library, app, assets = setup(environment)
    report = preview(client, csv_document(library))
    assert report['summary'] | {} == {'matched': 2, 'total': 2, 'skipped': 0, 'favorites': 1, 'rated': 2, 'played_tracks': 2}
    assert report['rows'][0]['values']['imported_last_played'] == '2025-02-01T03:30:00+00:00'
    assert client.get(f"/api/assets/{assets['日本語/song.wav']}/preferences").json()['rating'] == 0
    assert apply(client, report).json()['applied'] == 2
    assert apply(client, report).json()['applied'] == 2
    assert apply(client, preview(client, csv_document(library))).status_code == 200
    result = client.post('/api/catalog/query', json={'sort_by': 'total_play_count', 'descending': True}).json()['items']
    assert result[0]['metadata']['total_play_count'] == 23
    assert result[0]['metadata']['play_count'] == 0
    assert result[0]['metadata']['musicbee_play_count'] == 23
    prefs = client.get(f"/api/assets/{assets['日本語/song.wav']}/preferences").json()
    assert prefs['favorite'] is True and prefs['rating'] == 4.5
    assert prefs['version'] == 0  # Core overrides remain separate.
    with app.state.factory() as db:
        assert len(list(db.scalars(select(ProviderUserState)))) == 2


def test_xml_file_urls_counts_utc_and_missing_love_dont_clear_csv(environment):
    client, library, _, assets = setup(environment)
    apply(client, preview(client, csv_document(library)))
    xml = plistlib.dumps({'Tracks': {'1': {'Location': 'file://localhost/D:/Music/%E6%97%A5%E6%9C%AC%E8%AA%9E/song.wav', 'Name': 'Song', 'Rating': 50, 'Play Count': 31, 'Play Date UTC': datetime(2025, 3, 1, 4)}}})
    report = preview(client, csv_document(library, content_base64=base64.b64encode(xml).decode()))
    assert 'favorite' not in report['fields']
    assert report['rows'][0]['values']['rating'] == 2.5
    assert apply(client, report).status_code == 200
    prefs = client.get(f"/api/assets/{assets['日本語/song.wav']}/preferences").json()
    assert prefs['favorite'] is True and prefs['rating'] == 4.5  # migration retains useful earlier history


def test_core_override_wins_and_counts_from_sources_not_added_twice(environment):
    client, library, app, assets = setup(environment)
    track_id = assets['日本語/song.wav']
    assert client.patch(f'/api/assets/{track_id}/preferences', json={'expected_version': 0, 'favorite': False, 'rating': 1}).status_code == 200
    with app.state.factory() as db:
        db.add(ProviderUserState(instance='navidrome-primary', user_id='owner', asset_id=track_id, values={'favorite': True, 'rating': 5, 'navidrome_play_count': 20}))
        db.commit()
    apply(client, preview(client, csv_document(library)))
    assert client.post('/api/history', json={'event_id': str(uuid4()), 'asset_id': track_id, 'source': 'test', 'session_id': 'one', 'played_at': '2025-04-01T12:00:00Z', 'listened_seconds': 3}).status_code == 200
    track = client.post('/api/catalog/query', json={'asset_ids': [track_id]}).json()['items'][0]['metadata']
    assert (track['total_play_count'], track['play_count'], track['imported_play_count']) == (44, 1, 43)
    assert (track['musicbee_play_count'], track['navidrome_play_count']) == (23, 20)
    assert (track['favorite'], track['rating']) == (False, 1)
    assert track['total_last_played'] == '2025-04-01T12:00:00+00:00'
    result = client.post('/api/catalog/query', json={'rule': {'kind': 'condition', 'field': 'total_play_count', 'op': 'gte', 'value': 44}}).json()
    assert result['total'] == 1


def test_one_time_migration_unions_a_b_c_and_does_not_create_empty_history(environment):
    client, music, library, app = environment
    for name in ('A', 'B', 'C'):
        make_song(music / 'Album' / (name + '.wav'), title=name)
    client.post(f'/api/libraries/{library}/scan')
    assets = {item['metadata']['title']: item['id'] for item in client.post('/api/catalog/query', json={}).json()['items']}
    client.patch(f"/api/assets/{assets['C']}/preferences", json={'expected_version': 0, 'favorite': True, 'rating': 3.5})
    client.post('/api/history', json={'event_id': str(uuid4()), 'asset_id': assets['C'], 'source': 'test', 'session_id': 'local', 'played_at': '2025-04-01T12:00:00Z', 'listened_seconds': 3})
    text = 'File Path,Love,Rating,Play Count\nZ:/different/root/Album/A.wav,true,4.5,23\nZ:/different/root/Album/B.wav,false,0,0\nZ:/different/root/Album/C.wav,false,0,0\n'
    body = csv_document(library, text, auto_match=True)
    body['source_root'] = ''
    first = preview(client, body)
    assert first['summary']['matched'] == 3
    assert apply(client, first).status_code == 200
    assert apply(client, preview(client, body)).status_code == 200
    tracks = {r['metadata']['title']: r['metadata'] for r in client.post('/api/catalog/query', json={}).json()['items']}
    assert (tracks['A']['favorite'], tracks['A']['rating'], tracks['A']['total_play_count']) == (True, 4.5, 23)
    assert (tracks['B'].get('favorite', False), tracks['B'].get('rating', 0), tracks['B']['total_play_count']) == (False, 0, 0)
    assert (tracks['C']['favorite'], tracks['C']['rating'], tracks['C']['total_play_count']) == (True, 3.5, 1)
    with app.state.factory() as db:
        assert [s.asset_id for s in db.scalars(select(ProviderUserState))] == [assets['A']]
    empty = csv_document(library, 'Path,Love,Rating,Play Count\nAlbum/A.wav,false,0,0\n')
    empty['source_root'] = ''
    assert apply(client, preview(client, empty)).status_code == 200
    assert client.get(f"/api/assets/{assets['A']}/preferences").json()['rating'] == 4.5


def test_auto_match_never_guesses_same_album_and_filename(environment):
    client, music, library, _ = environment
    for prefix in ('One', 'Two'):
        make_song(music / prefix / 'Album' / 'Song.wav')
    client.post(f'/api/libraries/{library}/scan')
    body = csv_document(library, 'Path,Rating\nX:/Album/Song.wav,4\n', auto_match=True)
    body['source_root'] = ''
    report = preview(client, body)
    assert report['summary']['ambiguous'] == 1 and report['summary']['matched'] == 0


def test_independent_service_sum_reimports_and_renamed_exports_do_not_accumulate(environment):
    client, library, app, assets = setup(environment)
    asset = assets['日本語/song.wav']
    with app.state.factory() as db:
        db.add(ProviderUserState(instance='navidrome-primary', user_id='owner', asset_id=asset,
            values={'favorite': True, 'navidrome_play_count': 20}))
        db.commit()
    body = csv_document(library)
    for document in [body, body, {**body, 'source_name': 'renamed export'}]:
        assert apply(client, preview(client, document)).status_code == 200
        metadata = client.post('/api/catalog/query', json={'asset_ids': [asset]}).json()['items'][0]['metadata']
        assert metadata['imported_play_count'] == 43
        assert metadata['favorite'] is True
    newer = csv_document(library, 'Path,Love,Play Count\nD:/Music/日本語/song.wav,false,31\n')
    assert apply(client, preview(client, newer)).status_code == 200
    metadata = client.post('/api/catalog/query', json={'asset_ids': [asset]}).json()['items'][0]['metadata']
    assert (metadata['imported_play_count'], metadata['musicbee_play_count'], metadata['navidrome_play_count']) == (51, 31, 20)
    assert metadata['favorite'] is True


def test_receipt_only_after_commit_survives_preview_cleanup_and_is_user_scoped(environment):
    from datetime import timedelta, timezone
    client, library, app, _ = setup(environment)
    body = csv_document(library)
    report = preview(client, body)
    assert client.get('/api/imports/status').json() == {'items': []}
    applied = apply(client, report).json()
    status = client.get('/api/imports/status').json()['items']
    assert len(status) == 1 and status[0]['service'] == 'musicbee'
    assert status[0]['imported_at'] == applied['imported_at'] and status[0]['applied'] == 2
    assert apply(client, report).json()['imported_at'] == applied['imported_at']
    with app.state.factory() as db:
        db.get(StateImport, report['id']).created_at = (datetime.now(timezone.utc) - timedelta(days=2)).isoformat()
        db.commit()
    preview(client, body)  # Expired large preview is pruned, receipt remains.
    assert client.get('/api/imports/status').json()['items'] == status
    guest = client.post('/api/tokens', json={'user_id': 'guest', 'library_ids': [library]}).json()['token']
    assert client.get('/api/imports/status', headers={'Authorization': 'Bearer ' + guest}).json() == {'items': []}
    original = client.headers['Authorization']
    client.headers['Authorization'] = 'Bearer ' + guest
    assert apply(client, preview(client, body)).status_code == 200
    client.headers['Authorization'] = original
    from core.models import Library
    with app.state.factory() as db:
        folder = Library(name='Other', root=str(environment[1].parent / 'other'), root_identity='fixture-other')
        db.add(folder); db.commit(); other = folder.id
    restricted = client.post('/api/tokens', json={'user_id': 'guest', 'library_ids': [other]}).json()['token']
    assert client.get('/api/imports/status', headers={'Authorization': 'Bearer ' + restricted}).json() == {'items': []}


def test_unconfirmed_exclusions_never_show_import_completion(environment):
    client, library, _, _ = setup(environment)
    report = preview(client, csv_document(library, 'Path,Play Count\nD:/Music/second.wav,9\nD:/Music/missing.wav,90\n'))
    assert apply(client, report).status_code == 409
    assert client.get('/api/imports/status').json() == {'items': []}
    assert apply(client, report, skip=True).status_code == 200
    receipt = client.get('/api/imports/status').json()['items'][0]
    assert (receipt['applied'], receipt['skipped']) == (1, 1)


def test_navidrome_existing_provider_ids_match_without_reentering_folder(environment):
    from core.state_imports import match_rows
    from core.models import ProviderMapping
    from core.sync import INSTANCE
    from types import SimpleNamespace
    _, library, app, assets = setup(environment)
    with app.state.factory() as db:
        db.add(ProviderMapping(instance=INSTANCE, external_id='known-id', asset_id=assets['second.wav']))
        db.commit()
        snapshot = {'library_id': library, 'source_root': '', 'instance': INSTANCE, 'match_mode': 'provider_id',
                    'rows': [{'row': 1, 'external_id': 'known-id', 'path': '/other/location/same-song.wav', 'values': {'rating': 4}, 'errors': []}]}
        rows = match_rows(db, SimpleNamespace(user_id='owner'), snapshot, lambda db, actor: [library])
        assert rows[0]['status'] == 'matched' and rows[0]['asset_id'] == assets['second.wav']


def test_reimport_preserves_larger_legacy_navidrome_count_and_newer_date(environment):
    from core.state_imports import digest, match_rows
    from core.sync import INSTANCE
    from types import SimpleNamespace
    client, library, app, assets = setup(environment)
    asset = assets['second.wav']
    with app.state.factory() as db:
        db.add(ProviderUserState(instance=INSTANCE, user_id='owner', asset_id=asset,
            values={'navidrome_play_count': 50, 'navidrome_last_played': '2025-03-01T12:00:00Z'}))
        db.commit()
        snapshot = {'library_id': library, 'source_root': '', 'instance': INSTANCE, 'match_mode': 'path',
            'rows': [{'row': 1, 'path': 'second.wav', 'values': {'imported_play_count': 8, 'imported_last_played': '2025-01-01T12:00:00+00:00'}, 'errors': []}]}
        rows = match_rows(db, SimpleNamespace(user_id='owner'), snapshot, lambda db, actor: [library])
        snapshot['revision'] = digest(rows)
        job = StateImport(user_id='owner', snapshot=snapshot)
        db.add(job);db.commit()
        report = {'id': job.id, 'revision': snapshot['revision']}
    assert apply(client, report).status_code == 200
    data = client.post('/api/catalog/query', json={'asset_ids': [asset]}).json()['items'][0]['metadata']
    assert data['total_play_count'] == 50 and data['total_last_played'] == '2025-03-01T12:00:00+00:00'


def test_invalid_unmatched_duplicate_and_skip_confirmation(environment):
    client, library, _, _ = setup(environment)
    text = 'File Path,Love,Rating,Play Count\nD:/Music/second.wav,true,4,10\nD:/Music/no.wav,true,5,2\nD:/Music/日本語/song.wav,false,NaN,-1\n'
    report = preview(client, csv_document(library, text))
    assert report['summary']['matched'] == 1 and report['summary']['skipped'] == 2
    assert apply(client, report).status_code == 409
    assert apply(client, report, True).status_code == 200
    duplicate = preview(client, csv_document(library, 'Path,Rating\nD:/Music/second.wav,2\nD:/Music/second.wav,5\n'))
    assert duplicate['summary']['duplicate'] == 2
    assert apply(client, duplicate, True).status_code == 422


def test_stale_preview_and_other_user_cannot_apply(environment):
    client, library, _, _ = setup(environment)
    first = preview(client, csv_document(library))
    second = preview(client, csv_document(library, 'Path,Rating\nD:/Music/second.wav,5\n'))
    assert apply(client, second).status_code == 200
    assert apply(client, first).status_code == 409
    user = client.post('/api/tokens', json={'user_id': 'guest', 'library_ids': [library]}).json()
    token = user['token']
    original = client.headers['Authorization']
    client.headers['Authorization'] = 'Bearer ' + token
    assert client.get('/api/imports/' + first['id']).status_code == 404
    assert apply(client, first).status_code == 404
    assert client.post('/api/imports/navidrome/preview', json={'library_id': library, 'configured': True}).status_code == 403
    guest = preview(client, csv_document(library))
    assert apply(client, guest).status_code == 200
    client.headers['Authorization'] = original


@pytest.mark.parametrize('text', [
    '<!DOCTYPE plist [<!ENTITY a "bad">]><plist/>',
    'File Path,Rating\nD:/Music/second.wav,Infinity\n',
    'File Path,Love\nD:/Music/second.wav,not-a-boolean\n',
    'File Path,Play Count\nD:/Music/second.wav,1.3\n',
])
def test_untrusted_documents_never_write(environment, text):
    client, library, app, _ = setup(environment)
    response = client.post('/api/imports/musicbee/preview', json=csv_document(library, text))
    if response.status_code == 200:
        assert response.json()['summary']['matched'] == 0
    else:
        assert response.status_code == 400
    with app.state.factory() as db:
        assert list(db.scalars(select(ProviderUserState))) == []


def test_navidrome_uses_api_and_does_not_persist_credentials(environment, monkeypatch):
    client, library, app, assets = setup(environment)
    calls = []
    def transport(request):
        calls.append(request.url.path)
        assert request.method == 'POST'
        song = {'id': '1', 'path': '日本語/song.wav', 'title': 'Song', 'starred': '2025-01-01T00:00:00Z', 'userRating': 4, 'playCount': 48, 'played': '2025-01-03T00:00:00Z'}
        songs = [] if 'songOffset=500' in request.content.decode() else [song]
        return httpx.Response(200, json={'subsonic-response': {'status': 'ok', 'searchResult3': {'song': songs}}})
    original = NavidromeAdapter.__init__
    monkeypatch.setattr(NavidromeAdapter, '__init__', lambda self, url, username, password: original(self, url, username, password, httpx.MockTransport(transport)))
    body = {'library_id': library, 'url': 'https://nav.example', 'username': 'private-user', 'password': 'never-store-this'}
    response = client.post('/api/imports/navidrome/preview', json=body)
    assert response.status_code == 200, response.text
    assert apply(client, response.json()).status_code == 200
    assert calls == ['/rest/search3.view', '/rest/search3.view']
    with app.state.factory() as db:
        payload = json.dumps([s.snapshot for s in db.scalars(select(StateImport))])
        assert 'never-store-this' not in payload and 'private-user' not in payload
    assert client.post('/api/catalog/query', json={'asset_ids': [assets['日本語/song.wav']]}).json()['items'][0]['metadata']['total_play_count'] == 48


def test_windows_root_case_unicode_and_paged_failures(environment):
    client, library, _, _ = setup(environment)
    text = 'Location\tRating\tLove\nfile://localhost/d:/MUSIC/second.wav\t50\t0\n' + ''.join(f'D:/Music/missing{i}.wav\t10\t1\n' for i in range(55))
    report = preview(client, csv_document(library, text, delimiter='tab', rating_scale=100))
    assert report['summary']['matched'] == 1 and report['rows'][0]['values']['favorite'] is False
    page = client.get(f"/api/imports/{report['id']}?show=skipped&offset=50").json()
    assert len(page['rows']) == 5 and page['row_total'] == 55


def test_case_collisions_are_not_guessed(environment):
    client, library, app, assets = setup(environment)
    from core.models import FileAsset
    with app.state.factory() as db:
        asset = db.get(FileAsset, assets['second.wav'])
        other = FileAsset(library_id=library, release_track_id=asset.release_track_id, relative_path='SECOND.wav', size=asset.size, mtime_ns=asset.mtime_ns, content_hash=asset.content_hash, status='available', tags={}, raw_tags={}, search_text='')
        db.add(other); db.commit()
    report = preview(client, csv_document(library, 'Path,Rating\nD:/Music/Second.Wav,5\n'))
    assert report['summary']['ambiguous'] == 1
