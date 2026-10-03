"""A real ended report grants a bounded continuation, never a generic stopped state."""
from concurrent.futures import Future
from uuid import uuid4

import pytest
from fastapi import HTTPException

from core.models import PlaybackSession
from test_autodj import setup, enable
from test_playback import changed, claim, report


def waiting_session(environment, *, end=True):
    client, tracks, app, recipe, state = setup(environment)
    state = changed(client, state, 'select', entry_id=state['queue'][-1]['id'])
    held = claim(client, state, takeover=True)
    state, path, body = enable(client, held['session'], recipe)
    held['session'] = state
    if end:
        ended = report(client, held, state='ended', position=state['current']['track']['metadata']['duration'])
        assert ended.status_code == 200, ended.text
        state = held['session'] = ended.json()['session']
        assert state['desired_state'] == 'stopped' and state['auto_dj']['waiting_until']
        assert 'continuation' not in state['auto_dj'] and 'credential_digest' not in str(state)
    return client, tracks, app, recipe, state, held, path, body


def get(client, state):
    return client.get(f"/api/playback/sessions/{state['id']}").json()


def test_natural_end_continues_with_first_new_track_and_new_playback_identity(environment):
    client, _, app, _, before, held, _, _ = waiting_session(environment)
    duplicate = report(client, held, sequence=1, state='ended', position=0)
    assert duplicate.status_code == 200 and not duplicate.json()['accepted']
    heartbeat = report(client, held, sequence=2, state='stopped', position=0)
    assert heartbeat.status_code == 200 and heartbeat.json()['session']['version'] == before['version']
    app.state.autodj.refill(before['id'])
    after = get(client, before)
    assert after['desired_state'] == 'playing' and after['auto_dj']['waiting_until'] is None
    assert after['queue'][:2] == before['queue']
    assert after['current_entry_id'] == after['queue'][2]['id']
    assert after['playback_id'] != before['playback_id'] and after['desired_position'] == 0
    assert after['transport_revision'] == before['transport_revision'] + 1
    assert after['seek_revision'] == before['seek_revision'] + 1
    assert len(after['queue']) == 9 and after['auto_dj']['added'] == 7
    assert after['output']['generation'] == before['output']['generation']
    held['session'] = after
    assert report(client, held, sequence=3).status_code == 200
    app.state.autodj.refill(after['id'])
    assert get(client, after)['version'] == after['version']


def test_inflight_result_before_end_is_discarded_then_fresh_fill_continues(environment):
    client, _, app, _, before, held, _, _ = waiting_session(environment, end=False)
    preview = app.state.discovery.preview
    def delayed(*args, **kwargs):
        result = preview(*args, **kwargs)
        ended = report(client, held, state='ended', position=before['current']['track']['metadata']['duration'])
        assert ended.status_code == 200
        return result
    app.state.discovery.preview = delayed
    app.state.autodj.refill(before['id'])
    waiting = get(client, before)
    assert waiting['queue_count'] == 2 and waiting['auto_dj']['waiting_until']
    app.state.discovery.preview = preview
    app.state.autodj.refill(before['id'])
    assert get(client, before)['current_entry_id'] != before['current_entry_id']


@pytest.mark.parametrize('action', ['pause', 'stop', 'next', 'seek', 'append', 'move', 'remove', 'clear', 'repeat', 'shuffle', 'claim', 'disable'])
def test_user_intervention_during_slow_fill_cancels_continuation(environment, action):
    client, tracks, app, _, before, _, path, _ = waiting_session(environment)
    preview = app.state.discovery.preview
    def delayed(*args, **kwargs):
        result = preview(*args, **kwargs)
        if action == 'claim':
            claim(client, before, takeover=True)
        elif action == 'disable':
            r = client.put(path, json={'command_id': str(uuid4()), 'expected_version': before['version'], 'enabled': False})
            assert r.status_code == 200
        else:
            kwargs = {'seek': {'position': 0}, 'append': {'source': {'asset_ids': [tracks[-1]['id']]}},
                'move': {'entry_id': before['queue'][0]['id']}, 'remove': {'entry_id': before['queue'][0]['id']},
                'repeat': {'repeat_mode': 'all'}, 'shuffle': {'shuffled': True}}.get(action, {})
            changed(client, before, action, **kwargs)
        return result
    app.state.discovery.preview = delayed
    app.state.autodj.refill(before['id'])
    after = get(client, before)
    assert after['desired_state'] != 'playing' and after['auto_dj']['waiting_until'] is None
    assert after['auto_dj']['added'] == 0
    with app.state.factory() as db:
        assert 'continuation' not in db.get(PlaybackSession, before['id']).auto_dj
    app.state.discovery.preview = lambda *a, **k: pytest.fail('Cancelled wait reached provider')
    app.state.autodj.refill(before['id'])


@pytest.mark.parametrize('boundary', ['lease', 'deadline', 'restart', 'error', 'blocked'])
def test_expired_or_failed_output_cannot_restart(environment, boundary):
    client, _, app, _, before, held, _, _ = waiting_session(environment)
    start = app.state.playback.clock()
    if boundary == 'lease':
        app.state.playback.clock = lambda: start + 16
    elif boundary == 'deadline':
        for delta in (10, 20, 30, 40, 50, 59):
            app.state.playback.clock = lambda: start + delta
            assert report(client, held, sequence=delta, state='stopped').status_code == 200
        app.state.playback.clock = lambda: before['auto_dj']['waiting_until']
    elif boundary == 'restart':
        app.state.playback.recover(app.state.factory)
    else:
        assert report(client, held, sequence=2, state=boundary, error='network').status_code == 200
    app.state.discovery.preview = lambda *a, **k: pytest.fail('Invalid output reached provider')
    app.state.autodj.refill(before['id'])
    after = get(client, before)
    assert after['queue_count'] == 2 and after['desired_state'] != 'playing'
    assert after['auto_dj']['waiting_until'] is None


def test_failure_retry_does_not_extend_deadline_and_dispatch_picks_only_live_wait(environment):
    client, _, app, _, before, _, _, _ = waiting_session(environment)
    service = app.state.autodj
    preview = app.state.discovery.preview
    app.state.discovery.preview = lambda *a, **k: (_ for _ in ()).throw(HTTPException(503, 'provider unavailable'))
    service.refill(before['id'])
    after = get(client, before)
    assert after['auto_dj']['waiting_until'] == before['auto_dj']['waiting_until']
    assert after['desired_state'] == 'stopped' and after['auto_dj']['added'] == 0
    app.state.discovery.preview = preview
    calls = []
    class Executor:
        def submit(self, fn, session_id):
            calls.append(session_id); fn(session_id)
            result = Future(); result.set_result(None); return result
        def shutdown(self, **kwargs): pass
    service.executor = Executor()
    service.dispatch()
    assert not calls  # The 30-second error backoff applies while waiting too.
    service.retry_after.clear()
    service.dispatch()
    assert calls == [before['id']] and get(client, before)['desired_state'] == 'playing'


def test_old_configure_receipt_does_not_cancel_wait_and_manual_next_does_not_create_one(environment):
    client, _, app, _, before, _, path, body = waiting_session(environment)
    duplicate = client.put(path, json=body).json()
    assert duplicate['duplicate'] and duplicate['session']['auto_dj']['waiting_until'] == before['auto_dj']['waiting_until']
    state = changed(client, before, 'play')
    state = changed(client, state, 'next')
    assert state['desired_state'] == 'stopped' and state['auto_dj']['waiting_until'] is None
    app.state.discovery.preview = lambda *a, **k: pytest.fail('Manual next is not a natural end')
    app.state.autodj.refill(state['id'])


def test_deadline_rechecked_after_provider_while_output_lease_stays_live(environment):
    client, _, app, _, before, _, _, _ = waiting_session(environment)
    preview = app.state.discovery.preview
    def delayed(*args, **kwargs):
        result = preview(*args, **kwargs)
        app.state.playback.clock = lambda: before['auto_dj']['waiting_until']
        with app.state.factory() as db:
            row = db.get(PlaybackSession, before['id'])
            row.lease_until = before['auto_dj']['waiting_until'] + 15
            db.commit()
        return result
    app.state.discovery.preview = delayed
    app.state.autodj.refill(before['id'])
    after = get(client, before)
    assert after['output']['connected'] and after['queue_count'] == 2 and after['desired_state'] == 'stopped'
    assert after['auto_dj']['waiting_until'] is None
