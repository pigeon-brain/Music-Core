import hashlib

from mutagen.id3 import USLT, SYLT, TPE1
from mutagen.wave import WAVE
from sqlalchemy import select

from conftest import make_song
from core.models import FileAsset, ProviderUserState
from core.sync import INSTANCE
from test_playback import setup, changed, claim, report, command


def test_repeat_one_ended_is_fenced_but_manual_next_advances(environment):
    client, ids, state, _ = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids})
    state = changed(client, state, 'repeat', repeat_mode='one')
    owned = claim(client, state)
    repeated = report(client, owned, state='ended', position=.1).json()['session']
    assert repeated['current_entry_id'] == owned['session']['current_entry_id']
    assert repeated['playback_id'] != owned['session']['playback_id']
    assert repeated['desired_position'] == 0 and repeated['desired_state'] == 'playing'
    assert not report(client, owned, state='ended', position=.1).json()['accepted']
    second = changed(client, repeated, 'next')
    assert second['current']['asset_id'] == ids[1]
    assert command(client, second, 'repeat', repeat_mode='invalid').status_code == 422


def test_repeat_all_wraps_and_recovers_modes(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids}, start_index=1)
    state = changed(client, state, 'repeat', repeat_mode='all')
    state = changed(client, state, 'next')
    assert state['current']['asset_id'] == ids[0]
    state = changed(client, state, 'previous')
    assert state['current']['asset_id'] == ids[1]
    owned = claim(client, state)
    app.state.playback.recover(app.state.factory)
    restored = client.get(f"/api/playback/sessions/{state['id']}").json()
    assert restored['repeat_mode'] == 'all' and restored['desired_state'] == 'paused'


def test_shuffle_keeps_current_and_restores_duplicate_entries_and_edits(environment, monkeypatch):
    monkeypatch.setattr('core.playback.random.SystemRandom.shuffle', lambda _, entries: entries.reverse())
    client, ids, state, _ = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': [ids[0], ids[1], ids[0], ids[1]]})
    original = [entry['id'] for entry in state['queue']]
    playback_id = state['playback_id']
    state = changed(client, state, 'shuffle', shuffled=True)
    assert [entry['id'] for entry in state['queue']] == [original[0], *original[:0:-1]]
    assert state['current_entry_id'] == original[0] and state['playback_id'] == playback_id
    state = changed(client, state, 'append', source={'asset_ids': [ids[1]]})
    appended = state['queue'][-1]['id']
    state = changed(client, state, 'remove', entry_id=original[1])
    state = changed(client, state, 'shuffle', shuffled=False)
    assert [entry['id'] for entry in state['queue']] == [original[0], original[2], original[3], appended]
    state = changed(client, state, 'shuffle', shuffled=True)
    state = changed(client, state, 'move', entry_id=appended, before_entry_id=original[0])
    assert not state['shuffled'] and state['queue'][0]['id'] == appended


def test_likes_override_import_and_conflict_without_changing_source(environment):
    client, ids, _, app = setup(environment)
    endpoint = f'/api/assets/{ids[0]}/preferences'
    with app.state.factory() as db:
        db.add(ProviderUserState(instance=INSTANCE, user_id='owner', asset_id=ids[0], values={'favorite': True, 'rating': 4}))
        db.commit()
    assert client.get(endpoint).json()['favorite']
    saved = client.patch(endpoint, json={'expected_version': 0, 'favorite': False, 'rating': 2}).json()
    assert saved['version'] == 1 and saved['rating'] == 2 and not saved['favorite']
    assert client.patch(endpoint, json={'expected_version': 0, 'rating': 5}).status_code == 409
    assert client.patch(endpoint, json={'expected_version': 1, 'rating': 6}).status_code == 422
    assert client.patch(endpoint, json={'expected_version': 1, 'rating': 1.25}).status_code == 422
    with app.state.factory() as db:
        imported = db.get(ProviderUserState, (INSTANCE, 'owner', ids[0]))
        assert imported.values == {'favorite': True, 'rating': 4}
        imported.values = {'favorite': True, 'rating': 5}
        db.commit()
    query = client.post('/api/catalog/query', json={'rule': {'kind': 'condition', 'field': 'rating', 'op': 'eq', 'value': 2}}).json()
    assert [track['id'] for track in query['items']] == [ids[0]]
    reset = client.patch(endpoint, json={'expected_version': 1, 'favorite': None, 'rating': None}).json()
    assert reset['favorite'] and reset['rating'] == 5 and reset['overrides'] == {}
    other = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': [environment[2]]}).json()
    assert client.get(endpoint, headers={'Authorization': 'Bearer ' + other['token']}).json()['version'] == 0
    denied = client.post('/api/tokens', json={'user_id': 'denied', 'library_ids': []}).json()
    assert client.patch(endpoint, headers={'Authorization': 'Bearer ' + denied['token']}, json={'expected_version': 0, 'favorite': True}).status_code == 404


def test_artists_include_contributors_but_album_keeps_all_tracks(environment):
    client, root, library, _ = environment
    make_song(root / 'a.wav', artist='Aimer', title='A')
    make_song(root / 'b.wav', artist='Guest', title='B')
    client.post(f'/api/libraries/{library}/scan')
    artists = client.get('/api/browse/artists?query=ＡＩＭＥＲ').json()
    assert artists['total'] == 1 and artists['items'][0]['tracks'] == 1
    albums = client.get('/api/browse/albums?artist=Aimer').json()
    # Scanner groups by album artist/name/folder, so check its exact release membership.
    for album in albums['items']:
        tracks = client.post('/api/catalog/query', json={'release_id': album['id']}).json()
        assert album['count'] == tracks['total']
    token = client.post('/api/tokens', json={'user_id': 'limited', 'library_ids': []}).json()['token']
    assert client.get('/api/browse/artists', headers={'Authorization': 'Bearer ' + token}).json()['total'] == 0


def test_lyrics_lrc_timing_embedded_fallback_and_access(environment):
    client, root, library, _ = environment
    path = root / 'a.wav'
    make_song(path)
    audio = WAVE(path)
    audio.tags.add(USLT(encoding=3, lang='kor', desc='', text='내장 가사\n둘째 줄'))
    audio.save()
    digest = hashlib.sha256(path.read_bytes()).hexdigest()
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    endpoint = f'/api/assets/{asset}/lyrics'
    assert client.get(endpoint).json()['text'] == '내장 가사\n둘째 줄'
    path.with_suffix('.lrc').write_text('[ar:Artist]\n[offset:-500]\n[00:01.25][00:04.100]첫 줄\n[00:02]둘째 줄', encoding='utf-8')
    value = client.get(endpoint).json()
    assert value['synced'] and [line['time'] for line in value['lines']] == [.75, 1.5, 3.5999999999999996]
    assert value['source'] == 'sidecar'
    assert hashlib.sha256(path.read_bytes()).hexdigest() == digest
    token = client.post('/api/tokens', json={'user_id': 'limited', 'library_ids': []}).json()['token']
    assert client.get(endpoint, headers={'Authorization': 'Bearer ' + token}).status_code == 404
    assert client.get(endpoint, headers={'Authorization': ''}).status_code == 401
    path.with_suffix('.lrc').write_text('[00:00]변경', encoding='utf-8')
    assert client.get(endpoint).json()['text'] == '변경'
    path.with_suffix('.lrc').write_text('[00:00]한국어 가사', encoding='cp949')
    assert client.get(endpoint).json()['text'] == '한국어 가사'
    path.with_suffix('.lrc').write_text('[00:00]유니코드 가사', encoding='utf-16')
    assert client.get(endpoint).json()['text'] == '유니코드 가사'


def test_full_original_stream_and_seek_ranges_match_bytes(environment):
    client, root, library, _ = environment
    path = root / 'a.wav'
    make_song(path)
    original = path.read_bytes()
    client.post(f'/api/libraries/{library}/scan')
    asset = client.post('/api/catalog/query', json={}).json()['items'][0]['id']
    ticket = client.post(f'/api/assets/{asset}/playback-ticket').json()['url']
    for endpoint in [ticket, f'/api/assets/{asset}/stream']:
        response = client.get(endpoint)
        assert response.content == original and 'content-encoding' not in response.headers
        assert int(response.headers['content-length']) == len(original)
        for start, end in [(0, 31), (100, 500), (len(original) - 16, len(original) - 1)]:
            partial = client.get(endpoint, headers={'Range': f'bytes={start}-{end}'})
            assert partial.status_code == 206 and partial.content == original[start:end + 1]
        assert client.get(endpoint, headers={'Range': f'bytes={len(original)}-'}).status_code == 416
    assert path.read_bytes() == original
