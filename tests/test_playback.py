from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

import pytest
from sqlalchemy import func, select

from conftest import make_song
from core.models import FileAsset, ListenEvent, PlaybackSession


def setup(environment):
    client, root, library, app = environment
    make_song(root / 'a.wav', title='Alpha', genre='Jazz')
    make_song(root / 'b.wav', title='Beta', genre='Rock')
    assert client.post(f'/api/libraries/{library}/scan').status_code == 200
    ids = [item['id'] for item in client.post('/api/catalog/query', json={}).json()['items']]
    session = client.put('/api/playback/current').json()
    return client, ids, session, app


def command(client, state, action, **values):
    return client.post(f"/api/playback/sessions/{state['id']}/commands", json={
        'command_id': str(uuid4()), 'expected_version': state['version'], 'action': action, **values})


def changed(client, state, action, **values):
    response = command(client, state, action, **values)
    assert response.status_code == 200, response.text
    return response.json()['session']


def test_filtered_playback_uses_all_matching_rows_and_selected_asset(environment, monkeypatch):
    client, root, library, app = environment
    for i in range(125):
        make_song(root/f'item-{i:03}.wav',title=f'Scope {i:03}',genre='Jazz' if i<120 else 'Rock')
    client.post(f'/api/libraries/{library}/scan')
    query={'query':'Scope','sort_by':'title','rule':{'kind':'condition','field':'genre','op':'contains','value':'Jazz'}}
    second=client.post('/api/catalog/query',json={**query,'offset':100,'limit':20}).json()
    selected=second['items'][-1]['id']
    state=client.put('/api/playback/current').json()
    state=changed(client,state,'shuffle',shuffled=True)
    monkeypatch.setattr('core.playback.random.SystemRandom.shuffle',lambda self,rows:rows.reverse())
    state=changed(client,state,'replace',source={'catalog_query':query},start_asset_id=selected)
    assert state['queue_count']==120 and state['current']['asset_id']==selected
    assert state['queue'][0]['asset_id']==selected and state['shuffled']
    assert all('Jazz' in entry['track']['metadata']['genre'] for entry in state['queue'])
    assert len({entry['asset_id'] for entry in state['queue']})==120
    assert command(client,state,'replace',source={'catalog_query':{**query,'limit':100}},start_asset_id=selected).status_code==422
    assert command(client,state,'replace',source={'catalog_query':{**query,'library_ids':[str(uuid4())]}},start_asset_id=selected).status_code==403
    before=state['playback_id']
    rejected=command(client,state,'replace',source={'catalog_query':{**query,'query':'Missing'}},start_asset_id=selected)
    assert rejected.status_code==409
    assert client.get(f"/api/playback/sessions/{state['id']}").json()['playback_id']==before


def claim(client, state, **values):
    response = client.post(f"/api/playback/sessions/{state['id']}/output/claim", json={
        'command_id': str(uuid4()), 'expected_version': state['version'], 'client_id': str(uuid4()),
        'label': 'Test browser', **values})
    assert response.status_code == 200, response.text
    return response.json()


def report(client, claimed, sequence=1, **values):
    state = claimed['session']
    return client.post(f"/api/playback/sessions/{state['id']}/output/report", json={
        'generation': state['output']['generation'], 'lease_token': claimed['lease_token'],
        'sequence': sequence, 'transport_revision': state['transport_revision'],
        'entry_id': state['current_entry_id'], 'state': 'playing', 'position': 0, **values})


def test_queue_identity_edit_order_and_idempotent_commands(environment):
    client, ids, state, _ = setup(environment)
    body = {'command_id': str(uuid4()), 'expected_version': state['version'], 'action': 'replace',
            'source': {'asset_ids': [ids[0], ids[1], ids[0]]}}
    endpoint = f"/api/playback/sessions/{state['id']}/commands"
    first = client.post(endpoint, json=body)
    assert first.status_code == 200, first.text
    state = first.json()['session']
    entries = state['queue']
    assert len({entry['id'] for entry in entries}) == 3
    assert [entry['asset_id'] for entry in entries] == [ids[0], ids[1], ids[0]]
    again = client.post(endpoint, json=body).json()
    assert again['duplicate'] and again['session']['version'] == state['version']
    assert again['session']['queue'] == entries
    assert client.post(endpoint, json={**body, 'source': {'asset_ids': [ids[1]]}}).status_code == 409
    assert command(client, {**state, 'version': 1}, 'clear').status_code == 409
    revision = state['transport_revision']
    state = changed(client, state, 'move', entry_id=entries[2]['id'], before_entry_id=entries[1]['id'])
    assert [e['id'] for e in state['queue']] == [entries[0]['id'], entries[2]['id'], entries[1]['id']]
    assert state['transport_revision'] == revision
    state = changed(client, state, 'remove', entry_id=entries[2]['id'])
    assert [e['id'] for e in state['queue']] == [entries[0]['id'], entries[1]['id']]
    state = changed(client, state, 'insert_next', source={'asset_ids': [ids[0], ids[0]]})
    assert [e['asset_id'] for e in state['queue']] == [ids[0], ids[0], ids[0], ids[1]]
    state = changed(client, state, 'remove', entry_id=entries[0]['id'])
    assert state['current_entry_id'] == state['queue'][0]['id']
    newer = client.post(endpoint, json=body).json()
    assert newer['duplicate'] and newer['session']['version'] == state['version']
    assert newer['receipt']['applied_version'] == 2


def test_playlist_queue_is_resolved_on_server_and_frozen(environment):
    client, ids, state, app = setup(environment)
    rule = {'kind': 'condition', 'field': 'genre', 'op': 'eq', 'value': 'Jazz'}
    smart = client.post('/api/playlists', json={'name': 'Jazz', 'kind': 'SMART', 'rule': rule}).json()
    state = changed(client, state, 'replace', source={'playlist_id': smart['id'], 'expected_playlist_version': 1})
    assert [e['asset_id'] for e in state['queue']] == [ids[0]]
    origin = state['queue'][0]['origin']
    assert origin['kind'] == 'smart' and origin['playlist_version'] == 1 and origin['evaluated_at']
    with app.state.factory() as db:
        second = db.get(FileAsset, ids[1])
        second.tags = {**second.tags, 'genre': ['Jazz']}
        db.commit()
    unchanged = client.get(f"/api/playback/sessions/{state['id']}").json()
    assert unchanged['queue'] == state['queue']
    state = changed(client, state, 'append', source={'playlist_id': smart['id']})
    assert [e['asset_id'] for e in state['queue']] == [ids[0], ids[0], ids[1]]
    edited = client.put('/api/playlists/' + smart['id'], json={
        'name': 'Changed', 'kind': 'SMART', 'rule': rule, 'expected_version': 1}).json()
    assert edited['version'] == 2
    assert command(client, state, 'replace', source={'playlist_id': smart['id'], 'expected_playlist_version': 1}).status_code == 409
    ordinary = client.post('/api/playlists', json={'name': 'Duplicates', 'kind': 'STATIC', 'entries': [ids[1], ids[0], ids[1]]}).json()
    state = changed(client, state, 'replace', source={'playlist_id': ordinary['id']})
    assert [e['asset_id'] for e in state['queue']] == [ids[1], ids[0], ids[1]]


def test_output_claim_lease_and_media_fence(environment):
    client, ids, state, _ = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids})
    assert state['desired_state'] == 'playing' and state['observed_state'] == 'offline'
    first = claim(client, state)
    state = first['session']
    assert state['observed_state'] == 'pending'
    observed = report(client, first)
    assert observed.status_code == 200, observed.text
    assert observed.json()['session']['observed_state'] == 'playing'
    token_endpoint = f"/api/playback/sessions/{state['id']}/output/ticket"
    token_body = {'generation': state['output']['generation'], 'lease_token': first['lease_token']}
    ticket = client.post(token_endpoint, json=token_body).json()['url']
    assert client.get(ticket, headers={'Authorization': '', 'Range': 'bytes=0-15'}).status_code == 206
    conflict = client.post(f"/api/playback/sessions/{state['id']}/output/claim", json={
        'command_id': str(uuid4()), 'expected_version': state['version'], 'client_id': str(uuid4()), 'label': 'Phone'})
    assert conflict.status_code == 409
    second = claim(client, state, takeover=True)
    assert second['session']['output']['generation'] == state['output']['generation'] + 1
    assert report(client, first, sequence=2).status_code == 409
    assert client.get(ticket, headers={'Authorization': ''}).status_code == 409
    assert client.post(token_endpoint, json=token_body).status_code == 409
    assert report(client, second).status_code == 200


def test_expiry_stale_reports_and_restart_preserve_queue(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids})
    owner = claim(client, state)
    accepted = report(client, owner, sequence=2, position=0.02).json()
    assert accepted['accepted']
    delayed = report(client, owner, sequence=1, position=0).json()
    assert not delayed['accepted'] and delayed['session']['position'] == 0.02
    now = app.state.playback.clock()
    app.state.playback.clock = lambda: now + 16
    observed = client.get(f"/api/playback/sessions/{state['id']}").json()
    assert observed['observed_state'] == 'offline' and not observed['output']['connected']
    assert report(client, owner, sequence=3).status_code == 409
    renewed = claim(client, observed)
    assert report(client, renewed, position=0.03).status_code == 200
    app.state.playback.recover(app.state.factory)
    restored = client.get(f"/api/playback/sessions/{state['id']}").json()
    assert restored['queue'] == renewed['session']['queue']
    assert restored['desired_state'] == 'paused' and restored['position'] == 0.03
    assert not restored['output']['connected']
    assert report(client, renewed, sequence=2).status_code == 409
    assert client.put('/api/playback/current').json()['id'] == restored['id']


def test_only_matching_transport_reports_can_advance_once(environment):
    client, ids, state, _ = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': [ids[0], ids[0], ids[1]]})
    owner = claim(client, state)
    paused = changed(client, owner['session'], 'pause')
    assert report(client, owner, state='ended', position=0.1).status_code == 409
    playing = changed(client, paused, 'play')
    owner['session'] = playing
    ended = report(client, owner, state='ended', position=0.1)
    assert ended.status_code == 200, ended.text
    next_state = ended.json()['session']
    assert next_state['current_entry_id'] == playing['queue'][1]['id']
    assert next_state['current']['asset_id'] == ids[0]
    assert next_state['playback_id'] != playing['playback_id']
    again = report(client, owner, state='ended', position=0.1)
    assert again.status_code == 200 and not again.json()['accepted']
    assert again.json()['session']['current_entry_id'] == next_state['current_entry_id']
    assert report(client, owner, sequence=2, state='ended', position=0.1).status_code == 409


def test_commands_and_reports_are_isolated_and_revoke_immediately(environment):
    client, ids, state, _ = setup(environment)
    other = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': [environment[2]]}).json()
    headers = {'Authorization': 'Bearer ' + other['token']}
    assert client.get(f"/api/playback/sessions/{state['id']}", headers=headers).status_code == 404
    assert client.get('/api/playback/sessions', headers=headers).json() == []
    assert client.post(f"/api/playback/sessions/{state['id']}/commands", headers=headers, json={
        'command_id': str(uuid4()), 'expected_version': 1, 'action': 'clear'}).status_code == 404
    private = client.put('/api/playback/current', headers=headers).json()
    assert private['id'] != state['id']
    assert client.get(f"/api/playback/sessions/{private['id']}").status_code == 404
    limited = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': []}).json()
    restricted = {'Authorization': 'Bearer ' + limited['token']}
    denied = client.post(f"/api/playback/sessions/{private['id']}/commands", headers=restricted, json={
        'command_id': str(uuid4()), 'expected_version': private['version'], 'action': 'replace', 'source': {'asset_ids': ids}})
    assert denied.status_code == 403
    client.delete('/api/tokens/' + other['id'])
    assert client.get(f"/api/playback/sessions/{private['id']}", headers=headers).status_code == 401


def test_seek_changes_do_not_overwrite_queue_or_count_jump_as_listening(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': ids})
    owner = claim(client, state)
    base = app.state.playback.clock()
    app.state.playback.clock = lambda: base
    assert report(client, owner, position=0).status_code == 200
    moved = changed(client, owner['session'], 'seek', position=0.07)
    assert moved['queue'] == owner['session']['queue']
    assert moved['seek_revision'] == owner['session']['seek_revision'] + 1
    assert report(client, owner, sequence=2, position=0.08).status_code == 409
    owner['session'] = moved
    app.state.playback.clock = lambda: base + 0.08
    assert report(client, owner, sequence=2, position=0.08).status_code == 200
    with app.state.factory() as db:
        assert db.scalar(select(func.count()).select_from(ListenEvent)) == 0
    assert command(client, moved, 'seek', position=0.2).status_code == 400
    assert command(client, moved, 'pause', position=0.01).status_code == 422


def test_listening_is_recorded_once_for_one_playback_across_reports(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': [ids[0]]})
    owner = claim(client, state)
    base = app.state.playback.clock()
    app.state.playback.clock = lambda: base
    assert report(client, owner).status_code == 200
    app.state.playback.clock = lambda: base + 0.07
    assert report(client, owner, sequence=2, position=0.07).status_code == 200
    app.state.playback.clock = lambda: base + 0.09
    assert report(client, owner, sequence=3, position=0.09).status_code == 200
    with app.state.factory() as db:
        events = list(db.scalars(select(ListenEvent)))
        assert len(events) == 1 and events[0].event_id == owner['session']['playback_id']


def test_simultaneous_queue_changes_have_one_winner_and_safe_retries(environment):
    client, ids, state, _ = setup(environment)
    endpoint = f"/api/playback/sessions/{state['id']}/commands"
    def submit(body):
        return client.post(endpoint, json=body)
    base = {'expected_version': state['version'], 'action': 'append', 'source': {'asset_ids': [ids[0]]}}
    with ThreadPoolExecutor(max_workers=2) as workers:
        results = list(workers.map(submit, [{**base, 'command_id': str(uuid4())} for _ in range(2)]))
    assert sorted(result.status_code for result in results) == [200, 409]
    state = client.get(f"/api/playback/sessions/{state['id']}").json()
    same = {**base, 'expected_version': state['version'], 'command_id': str(uuid4())}
    with ThreadPoolExecutor(max_workers=2) as workers:
        results = list(workers.map(submit, [same, same]))
    assert [result.status_code for result in results] == [200, 200]
    final = client.get(f"/api/playback/sessions/{state['id']}").json()
    assert len(final['queue']) == 2


def test_unavailable_and_unauthorized_sources_do_not_modify_queue(environment):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': [ids[0]]})
    with app.state.factory() as db:
        db.get(FileAsset, ids[1]).status = 'missing'
        db.commit()
    assert command(client, state, 'append', source={'asset_ids': [ids[1]]}).status_code == 409
    assert command(client, state, 'append', source={'asset_ids': [str(uuid4())]}).status_code == 403
    assert client.get(f"/api/playback/sessions/{state['id']}").json()['queue'] == state['queue']
    compact = client.get(f"/api/playback/sessions/{state['id']}?known_version={state['version']}").json()
    assert compact['queue'] is None and compact['current']['asset_id'] == ids[0]
