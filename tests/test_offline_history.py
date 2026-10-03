from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from uuid import uuid4

import pytest
from sqlalchemy import select
from core.models import FileAsset, ListenEvent
from test_offline import songs


def fixture(environment, duration=120):
    client, _, library, tracks = songs(environment)
    with environment[3].state.factory() as db:
        asset = db.get(FileAsset, tracks[0]['id'])
        asset.tags = {**asset.tags, 'duration': duration}
        db.commit()
    body = dict(event_id=str(uuid4()), user_id='owner', asset_id=tracks[0]['id'], source='android-offline-v2',
                session_id=str(uuid4()), played_at=(datetime.now(timezone.utc)-timedelta(hours=1)).isoformat(), listened_seconds=20)
    return client, tracks, library, body


def test_cumulative_history_threshold_retries_and_out_of_order(environment):
    client, tracks, _, body = fixture(environment)
    for seconds, counted in [(20, False), (45, False), (60, True), (100, True), (60, True), (20, True), (110, True)]:
        r = client.post('/api/offline/history', json={**body, 'listened_seconds': seconds})
        assert r.status_code == 200 and r.json()['counted'] is counted
    with environment[3].state.factory() as db:
        events = list(db.scalars(select(ListenEvent)))
        assert len(events) == 1 and events[0].listened_seconds == 110
    item = client.post('/api/catalog/query', json={'asset_ids': [tracks[0]['id']]}).json()['items'][0]
    assert item['metadata']['play_count'] == 1
    assert client.post('/api/offline/history', json={**body, 'event_id': str(uuid4()), 'listened_seconds': 60}).status_code == 200
    assert client.post('/api/catalog/query', json={'asset_ids': [tracks[0]['id']]}).json()['items'][0]['metadata']['play_count'] == 2


def test_concurrent_initial_and_later_progress_count_once(environment):
    client, _, _, body = fixture(environment)
    with ThreadPoolExecutor(4) as pool:
        results = list(pool.map(lambda n: client.post('/api/offline/history', json={**body, 'listened_seconds': n}), [60, 100, 70, 100]))
    assert all(r.status_code == 200 for r in results)
    with environment[3].state.factory() as db:
        events = list(db.scalars(select(ListenEvent)))
        assert len(events) == 1 and events[0].listened_seconds == 100


@pytest.mark.parametrize('duration,threshold', [(20, 10), (800, 240), (None, 240)])
def test_qualification_uses_core_duration(environment, duration, threshold):
    client, _, _, body = fixture(environment, duration)
    assert client.post('/api/offline/history', json={**body, 'listened_seconds': threshold-.1}).json()['counted'] is False
    assert client.post('/api/offline/history', json={**body, 'listened_seconds': threshold}).json()['counted'] is True


def test_identity_permission_clock_and_legacy_events(environment):
    client, tracks, library, body = fixture(environment)
    assert client.post('/api/offline/history', json={**body, 'listened_seconds': 60}).status_code == 200
    for changed in ({'asset_id': tracks[1]['id']}, {'session_id': 'other'}, {'played_at': (datetime.now(timezone.utc)-timedelta(days=2)).isoformat()}):
        assert client.post('/api/offline/history', json={**body, **changed}).status_code == 409
    token = client.post('/api/tokens', json={'user_id': 'other', 'library_ids': [library]}).json()['token']
    header = {'Authorization': 'Bearer '+token}
    assert client.post('/api/offline/history', json=body, headers=header).status_code == 403
    assert client.post('/api/offline/history', json={**body, 'user_id': 'other'}, headers=header).status_code == 409
    denied = client.post('/api/tokens', json={'user_id': 'denied', 'library_ids': []}).json()['token']
    assert client.post('/api/offline/history', json={**body, 'user_id': 'denied'}, headers={'Authorization': 'Bearer '+denied}).status_code == 404
    for changed in ({'listened_seconds': 0}, {'listened_seconds': 86401}, {'played_at': '2020-01-01'},
                    {'source': 'core-browser-endpoint'}, {'played_at': (datetime.now(timezone.utc)+timedelta(days=1)).isoformat()}):
        assert client.post('/api/offline/history', json={**body, **changed}).status_code == 422
    legacy = {k: v for k, v in body.items() if k != 'user_id'}
    legacy.update(event_id=str(uuid4()), source='android-offline', listened_seconds=60)
    assert client.post('/api/history', json=legacy).json()['duplicate'] is False
    assert client.post('/api/history', json=legacy).json()['duplicate'] is True
    assert client.post('/api/offline/history', json={**body, 'event_id': legacy['event_id']}).status_code == 409
