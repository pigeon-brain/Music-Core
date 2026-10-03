from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

import pytest
from sqlalchemy import select

from core.models import FileAsset, ListenEvent, PlaybackSession
from test_playback import setup, changed, claim, report


def start(environment, duplicate=False):
    client, ids, state, app = setup(environment)
    state = changed(client, state, 'replace', source={'asset_ids': [ids[0], ids[0], ids[1]] if duplicate else ids})
    owner = claim(client, state)
    return client, ids, owner, app


def arm(client, owner):
    state = owner['session']
    return client.post(f"/api/playback/sessions/{state['id']}/output/prepare-next", json={
        'generation': state['output']['generation'], 'lease_token': owner['lease_token'], 'expected_version': state['version']})


def body(owner, prepared, **values):
    return {'generation': owner['session']['output']['generation'], 'lease_token': owner['lease_token'],
            'command_id': prepared['command_id'], 'expected_version': prepared['expected_version'],
            'prepared_token': prepared['token'], 'sequence': 2, 'previous_position': 0.1, 'position': 0.01, **values}


def endpoint(owner):
    return f"/api/playback/sessions/{owner['session']['id']}/output/transition"


def test_prepare_is_stable_without_mutating_queue_and_media_works_before_and_after(environment):
    client, ids, owner, app = start(environment, duplicate=True)
    before = owner['session']
    first = arm(client, owner)
    assert first.status_code == 200, first.text
    first = first.json()['next']
    again = arm(client, owner).json()['next']
    assert first['command_id'] == again['command_id'] and first['playback_id'] == again['playback_id']
    assert first['entry_id'] == before['queue'][1]['id'] and first['track']['id'] == ids[0]
    assert client.get(f"/api/playback/sessions/{before['id']}").json()['version'] == before['version']
    assert len(first['url'].split('ticket=')[1]) <= 1024
    chunk = client.get(first['url'], headers={'Authorization': '', 'Range': 'bytes=16-63'})
    assert chunk.status_code == 206, chunk.text
    now = app.state.playback.clock()
    app.state.playback.clock = lambda: now
    assert report(client, owner).status_code == 200
    app.state.playback.clock = lambda: now + 0.12
    sent = body(owner, first)
    result = client.post(endpoint(owner), json=sent)
    assert result.status_code == 200, result.text
    state = result.json()['session']
    assert state['current_entry_id'] == first['entry_id'] and state['playback_id'] == first['playback_id']
    assert state['transport_revision'] == before['transport_revision'] + 1
    assert state['seek_revision'] == before['seek_revision'] + 1
    # A period boundary is not proof the following decoder has produced audio.
    assert state['position'] == 0.01 and state['observed_state'] == 'loading'
    assert state['queue'] == before['queue']
    assert client.get(first['url'], headers={'Authorization': '', 'Range': 'bytes=16-63'}).content == chunk.content
    repeated = client.post(endpoint(owner), json=sent).json()
    assert repeated['duplicate'] and repeated['session']['version'] == state['version']
    assert client.post(endpoint(owner), json={**sent, 'position': 0.02}).status_code == 409
    with app.state.factory() as db:
        events = list(db.scalars(select(ListenEvent)))
        assert len(events) == 1 and events[0].event_id == before['playback_id']
    owner['session'] = state
    assert report(client, owner, sequence=3, position=0.03).status_code == 200
    changed(client, state, 'next')
    assert client.get(first['url'], headers={'Authorization': ''}).status_code == 409


@pytest.mark.parametrize('action,values', [
    ('pause', {}), ('seek', {'position': 0.04}), ('repeat', {'repeat_mode': 'one'}),
    ('shuffle', {'shuffled': True}), ('append', None), ('clear', {}), ('next', {})])
def test_every_queue_or_transport_change_invalidates_pending_authorization(environment, action, values):
    client, ids, owner, _ = start(environment)
    prepared = arm(client, owner).json()['next']
    changed(client, owner['session'], action, **(values if values is not None else {'source': {'asset_ids': ids}}))
    assert client.get(prepared['url'], headers={'Authorization': ''}).status_code == 409
    assert client.post(endpoint(owner), json=body(owner, prepared)).status_code == 409
    assert arm(client, owner).status_code == 409


@pytest.mark.parametrize('mode', ['one', 'all', 'shuffle'])
def test_repeat_and_shuffle_wrap_are_chosen_by_core_and_committed_exactly(environment, mode):
    client, ids, owner, _ = start(environment, duplicate=True)
    state = owner['session']
    state = changed(client, state, 'repeat', repeat_mode='one' if mode == 'one' else 'all')
    if mode == 'shuffle':
        state = changed(client, state, 'shuffle', shuffled=True)
    state = changed(client, state, 'select', entry_id=state['queue'][-1]['id'])
    owner['session'] = state
    prepared = arm(client, owner).json()['next']
    assert prepared['playback_id'] != state['playback_id']
    assert prepared['entry_id'] == (state['current_entry_id'] if mode == 'one' else prepared['entry_id'])
    if mode != 'one':
        assert prepared['entry_id'] != state['current_entry_id']
    assert arm(client, owner).json()['next']['entry_id'] == prepared['entry_id']
    result = client.post(endpoint(owner), json=body(owner, prepared)).json()['session']
    assert result['current_entry_id'] == prepared['entry_id']
    assert {e['id'] for e in result['queue']} == {e['id'] for e in state['queue']}
    if mode == 'shuffle':
        assert result['queue'][0]['id'] == prepared['entry_id']


def test_end_without_repeat_keeps_existing_report_and_autodj_path(environment):
    client, _, owner, _ = start(environment)
    owner['session'] = changed(client, owner['session'], 'select', entry_id=owner['session']['queue'][-1]['id'])
    assert arm(client, owner).json() == {'next': None}
    result = report(client, owner, state='ended', position=0.1)
    assert result.status_code == 200 and result.json()['session']['desired_state'] == 'stopped'


def test_forged_stale_expired_and_wrong_output_cannot_transition(environment):
    client, _, owner, app = start(environment)
    prepared = arm(client, owner).json()['next']
    assert client.post(endpoint(owner), json=body(owner, prepared, prepared_token=prepared['token'][:-1]+'x')).status_code == 409
    assert client.post(endpoint(owner), json=body(owner, prepared, command_id=str(uuid4()))).status_code == 409
    assert client.post(endpoint(owner), json=body(owner, prepared, position=16)).status_code == 422
    assert report(client, owner, sequence=3).status_code == 200
    assert client.post(endpoint(owner), json=body(owner, prepared)).status_code == 409
    now = app.state.playback.clock()
    with app.state.factory() as db:
        db.get(PlaybackSession, owner['session']['id']).lease_until = now + 200
        db.commit()
    app.state.playback.clock = lambda: now + 91
    assert client.post(endpoint(owner), json=body(owner, prepared, sequence=4)).status_code == 409
    app.state.playback.clock = lambda: now
    claim(client, owner['session'], takeover=True)
    assert client.post(endpoint(owner), json=body(owner, prepared, sequence=4)).status_code == 409
    assert client.get(prepared['url'], headers={'Authorization': ''}).status_code == 409


def test_concurrent_duplicate_commit_advances_once_and_retry_returns_live_state(environment):
    client, _, owner, _ = start(environment)
    prepared = arm(client, owner).json()['next']
    sent = body(owner, prepared)
    with ThreadPoolExecutor(max_workers=2) as workers:
        results = list(workers.map(lambda _: client.post(endpoint(owner), json=sent), range(2)))
    assert [r.status_code for r in results] == [200, 200], [r.text for r in results]
    state = results[0].json()['session']
    assert state['version'] == owner['session']['version'] + 1
    paused = changed(client, state, 'pause')
    again = client.post(endpoint(owner), json=sent).json()
    assert again['duplicate'] and again['session']['version'] == paused['version']
    assert again['session']['desired_state'] == 'paused'


def test_changed_original_cannot_use_prepared_ticket_or_commit(environment):
    client, ids, owner, app = start(environment)
    prepared = arm(client, owner).json()['next']
    with app.state.factory() as db:
        db.get(FileAsset, ids[1]).content_hash = 'e' * 64
        db.commit()
    assert client.get(prepared['url'], headers={'Authorization': ''}).status_code == 409
    assert client.post(endpoint(owner), json=body(owner, prepared)).status_code == 409


def test_early_end_cannot_be_committed_and_expiry_rejects_cached_preparation(environment, monkeypatch):
    client, ids, owner, app = start(environment)
    with app.state.factory() as db:
        asset = db.get(FileAsset, ids[0])
        asset.tags = {**asset.tags, 'duration': 120.0}
        db.commit()
    prepared = arm(client, owner).json()['next']
    assert client.post(endpoint(owner), json=body(owner, prepared)).status_code == 400
    now = app.state.playback.clock()
    with app.state.factory() as db:
        db.get(PlaybackSession, owner['session']['id']).lease_until = now + 200
        db.commit()
    monkeypatch.setattr('core.media.time.time', lambda: now + 91)
    assert client.get(prepared['url'], headers={'Authorization': ''}).status_code == 409


def test_prepared_media_and_transition_respect_token_revocation(environment):
    client, ids, _, _ = start(environment)
    token = client.post('/api/tokens', json={'user_id': 'prepared-user', 'library_ids': [environment[2]]}).json()
    admin = client.headers['Authorization']
    client.headers['Authorization'] = 'Bearer ' + token['token']
    state = client.put('/api/playback/current').json()
    owner = claim(client, changed(client, state, 'replace', source={'asset_ids': ids}))
    prepared = arm(client, owner).json()['next']
    assert client.get(prepared['url'], headers={'Authorization': '', 'Range': 'bytes=0-31'}).status_code == 206
    assert client.delete('/api/tokens/' + token['id'], headers={'Authorization': admin}).status_code == 200
    assert client.get(prepared['url'], headers={'Authorization': ''}).status_code == 403
    assert client.post(endpoint(owner), json=body(owner, prepared)).status_code == 401
