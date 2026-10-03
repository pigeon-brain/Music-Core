from uuid import uuid4
import sqlite3

from sqlalchemy import event

from core.models import database
from test_playback import setup, changed, claim


def hinted(client, state, action, **values):
    body = {'command_id': str(uuid4()), 'expected_version': state['version'], 'action': action, **values}
    path = f"/api/playback/sessions/{state['id']}/commands?known_queue_version={state['queue_version']}"
    response = client.post(path, json=body)
    assert response.status_code == 200, response.text
    return response.json()['session'], path, body


def test_transport_changes_omit_queue_but_legacy_reads_remain_complete(environment):
    client, ids, state, _ = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': [ids[0], ids[1], ids[0]]})
    entries, revision = state['queue'], state['queue_version']
    for action, values in [('pause', {}), ('play', {}), ('seek', {'position': .01}),
                           ('next', {}), ('previous', {}), ('repeat', {'repeat_mode': 'all'}), ('stop', {})]:
        previous = state
        state, path, body = hinted(client, state, action, **values)
        assert state['queue'] is None and state['queue_version'] == revision
        # A retry may negotiate a different response without changing command identity.
        retried = client.post(path.split('?')[0], json=body).json()
        assert retried['duplicate'] and retried['session']['queue'] == entries
        url = f"/api/playback/sessions/{state['id']}"
        assert client.get(url, params={'known_version': previous['version']}).json()['queue'] == entries
        assert client.get(url, params={'known_version': previous['version'], 'known_queue_version': revision}).json()['queue'] is None


def test_queue_edits_duplicates_and_conflicts_never_lose_entries(environment):
    client, ids, state, _ = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': [ids[0], ids[1], ids[0]]})
    before, version = state['queue'], state['queue_version']
    state, _, _ = hinted(client, state, 'move', entry_id=before[2]['id'], before_entry_id=before[0]['id'])
    assert state['queue_version'] == version + 1
    assert [e['id'] for e in state['queue']] == [before[2]['id'], before[0]['id'], before[1]['id']]
    revision = state['queue_version']
    no_op, _, _ = hinted(client, state, 'move', entry_id=before[2]['id'], before_entry_id=before[2]['id'])
    assert no_op['queue'] is None and no_op['queue_version'] == revision
    for action, values in [('append', {'source': {'asset_ids': [ids[0]]}}), ('remove', {'entry_id': before[0]['id']}), ('clear', {})]:
        no_op, _, _ = hinted(client, no_op, action, **values)
        assert no_op['queue'] is not None and no_op['queue_version'] == revision + 1
        revision += 1
    assert no_op['queue'] == []
    stale = client.post(f"/api/playback/sessions/{state['id']}/commands", json={
        'command_id': str(uuid4()), 'expected_version': state['version'], 'action': 'clear'})
    assert stale.status_code == 409


def test_reports_and_restart_reuse_queue_and_still_validate_access(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids})
    owner = claim(client, state)
    state = owner['session']; qv = state['queue_version']
    url = f"/api/playback/sessions/{state['id']}"
    sent = {'generation': state['output']['generation'], 'lease_token': owner['lease_token'], 'sequence': 1,
            'transport_revision': state['transport_revision'], 'entry_id': state['current_entry_id'],
            'state': 'ended', 'position': .1}
    advanced = client.post(url + '/output/report', params={'known_queue_version': qv}, json=sent).json()['session']
    assert advanced['current_entry_id'] != state['current_entry_id']
    assert advanced['queue'] is None and advanced['queue_version'] == qv
    app.state.playback.recover(app.state.factory)
    restored = client.get(url, params={'known_queue_version': qv}).json()
    assert restored['queue'] is None and restored['desired_state'] == 'paused'
    # A queue hint must never bypass the per-library authority check.
    from core.models import PlaybackSession
    with app.state.factory() as db:
        row = db.get(PlaybackSession, state['id']); row.owner_id = 'restricted'; db.commit()
    token = client.post('/api/tokens', json={'user_id': 'restricted', 'library_ids': []}).json()['token']
    assert client.get(url, params={'known_queue_version': qv}, headers={'Authorization': 'Bearer ' + token}).status_code == 403



def test_session_list_skips_metadata_and_gzip_never_changes_audio(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids * 80})
    sql = []
    def record(conn, cursor, statement, parameters, context, many): sql.append(statement)
    event.listen(app.state.engine, 'before_cursor_execute', record)
    try:
        assert client.get('/api/playback/sessions').status_code == 200
    finally:
        event.remove(app.state.engine, 'before_cursor_execute', record)
    assert not any('file_assets.tags' in statement or 'artist_indexes' in statement for statement in sql)
    url = f"/api/playback/sessions/{state['id']}"
    plain = client.get(url, headers={'Accept-Encoding': 'identity'})
    compressed = client.get(url, headers={'Accept-Encoding': 'gzip'})
    assert compressed.headers['content-encoding'] == 'gzip'
    assert int(compressed.headers['content-length']) < len(plain.content) // 3
    assert compressed.json()['queue'] == plain.json()['queue']
    assert 'Accept-Encoding' in compressed.headers['vary']
    owner = claim(client, state)
    output = owner['session']['output']
    ticket = client.post(url + '/output/ticket', json={'generation': output['generation'], 'lease_token': owner['lease_token']}).json()['url']
    raw = client.get(ticket, headers={'Range': 'bytes=0-63', 'Accept-Encoding': 'gzip'})
    assert raw.status_code == 206 and 'content-encoding' not in raw.headers and len(raw.content) == 64
    assert raw.content == client.get(ticket, headers={'Range': 'bytes=0-63', 'Accept-Encoding': 'identity'}).content


def test_desktop_sqlite_upgrade_preserves_old_queue(tmp_path):
    path = tmp_path / 'desktop.db'
    engine, _ = database('sqlite:///' + path.as_posix()); engine.dispose()
    with sqlite3.connect(path) as db:
        db.execute('ALTER TABLE playback_sessions DROP COLUMN queue_version')
        db.execute("INSERT INTO playback_sessions (id, owner_id, name, queue, repeat_mode, shuffled, ordered_ids, version, transport_revision, seek_revision, desired_state, desired_position, playback_id, playback_started_at, listened_seconds, output_generation, report_sequence, reported_revision, reported_state, reported_position, updated_at) VALUES ('session','owner','test','[]','off',0,'[]',8,3,3,'stopped',0,'play','time',0,0,0,0,'stopped',0,'time')")
    for _ in range(2):
        engine, _ = database('sqlite:///' + path.as_posix()); engine.dispose()
    with sqlite3.connect(path) as db:
        assert db.execute('SELECT version, queue_version, queue FROM playback_sessions').fetchone() == (8, 1, '[]')


def test_autodj_and_prepared_transition_queue_revisions(environment):
    from test_autodj import setup as dj_setup, enable
    client, tracks, app, recipe, state = dj_setup(environment)
    original = state['queue_version']
    state, _, _ = enable(client, state, recipe)
    assert state['queue_version'] == original
    app.state.autodj.refill(state['id'])
    after = client.get(f"/api/playback/sessions/{state['id']}", params={'known_queue_version': original}).json()
    assert after['queue'] and after['queue_version'] == original + 1


def test_prepared_transition_with_queue_hint(environment):
    from test_prepared_transition import start, arm, body, endpoint
    client, ids, owner, app = start(environment, duplicate=True)
    before = owner['session']
    prepared = arm(client, owner).json()['next']
    result = client.post(endpoint(owner), params={'known_queue_version': before['queue_version']}, json=body(owner, prepared))
    assert result.status_code == 200, result.text
    after = result.json()['session']
    assert after['queue'] is None and after['queue_version'] == before['queue_version']
    assert after['current_entry_id'] == before['queue'][1]['id']


def test_tag_rescan_refreshes_held_queue_but_unchanged_scan_does_not(environment):
    from conftest import make_song
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids})
    url = f"/api/playback/sessions/{state['id']}"
    params = {'known_queue_version': state['queue_version']}
    assert client.post(f'/api/libraries/{environment[2]}/scan').status_code == 200
    assert client.get(url, params=params).json()['queue'] is None
    make_song(environment[1] / 'a.wav', title='Updated title')
    assert client.post(f'/api/libraries/{environment[2]}/scan').status_code == 200
    after = client.get(url, params=params).json()
    assert after['queue_version'] > state['queue_version']
    assert after['queue'][0]['track']['metadata']['title'] == 'Updated title'
