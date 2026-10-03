"""Exercise cumulative offline history on PostgreSQL with an isolated listener."""
import argparse
import json
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete, select
from core.models import ApiToken, ListenEvent, database
from core.settings import Settings


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--in-process', action='store_true')
    parser.add_argument('--report', required=True)
    args = parser.parse_args()
    settings = Settings.from_env()
    engine, factory = database(settings.database_url)
    if args.in_process:
        from fastapi.testclient import TestClient
        from core.api import create_app
        app = create_app(settings)
        client = TestClient(app)
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=60)
    headers = {'Authorization': 'Bearer '+settings.admin_token}
    user = 'verify_history_'+uuid4().hex

    def request(method, path, body=None):
        r = client.request(method, '/api'+path, headers=headers, json=body)
        assert r.status_code < 300, (method, path, r.status_code)
        return r.json()

    try:
        tracks = request('POST', '/catalog/query', {'limit': 100, 'include_unavailable': False})['items']
        first = next(t for t in tracks if t['metadata'].get('duration', 0) > 2)
        token = request('POST', '/tokens', {'user_id': user, 'library_ids': [first['library_id']]})
        headers = {'Authorization': 'Bearer '+token['token']}
        assert request('GET', '/status')['capabilities']['offline_history_progress']
        threshold = min(first['metadata']['duration']/2, 240)
        body = dict(user_id=user, event_id=str(uuid4()), asset_id=first['id'], source='android-offline-v2',
                    session_id=str(uuid4()), played_at=(datetime.now(timezone.utc)-timedelta(hours=1)).isoformat(),
                    listened_seconds=threshold/2)
        assert request('POST', '/offline/history', body)['counted'] is False
        query = {'asset_ids': [first['id']], 'rule': {'kind': 'condition', 'field': 'play_count', 'op': 'gte', 'value': 1}}
        assert request('POST', '/catalog/query', query)['items'] == []
        started = time.perf_counter()
        with ThreadPoolExecutor(4) as pool:
            results = list(pool.map(lambda seconds: request('POST', '/offline/history', {**body, 'listened_seconds': seconds}),
                                    [threshold, threshold+30, threshold+10, threshold+30]))
        ms = round((time.perf_counter()-started)*1000, 1)
        assert all(r['counted'] for r in results)
        assert request('POST', '/offline/history', body)['counted']
        with factory() as db:
            events = list(db.scalars(select(ListenEvent).where(ListenEvent.user_id == user)))
            assert len(events) == 1 and events[0].listened_seconds == threshold+30
        assert request('POST', '/catalog/query', query)['items'][0]['metadata']['play_count'] == 1
        mismatch = {**body, 'session_id': str(uuid4())}
        assert client.post('/api/offline/history', headers=headers, json=mismatch).status_code == 409
        assert client.post('/api/offline/history', headers=headers, json={**body, 'user_id': 'owner'}).status_code == 403
        request('POST', '/offline/history', {**body, 'event_id': str(uuid4()), 'listened_seconds': threshold})
        assert request('POST', '/catalog/query', query)['items'][0]['metadata']['play_count'] == 2
        legacy = {k: v for k, v in body.items() if k != 'user_id'}
        legacy.update(event_id=str(uuid4()), source='android-offline', listened_seconds=threshold)
        assert request('POST', '/history', legacy)['duplicate'] is False
        assert request('POST', '/history', legacy)['duplicate'] is True
        assert request('POST', '/catalog/query', query)['items'][0]['metadata']['play_count'] == 3
        report = dict(in_process=args.in_process, under_threshold_not_counted=True, cumulative_max_preserved=True,
                      concurrent_requests=4, concurrent_batch_ms=ms, retries_count_once=True,
                      smart_play_count_filter_updated=True, replay_counts_separately=True,
                      identity_change_rejected=True, wrong_account_rejected=True, legacy_retry_compatible=True,
                      owner_history_changed=False, hardware_playback_verified=False)
    finally:
        with factory() as db:
            db.execute(delete(ListenEvent).where(ListenEvent.user_id == user))
            db.execute(delete(ApiToken).where(ApiToken.user_id == user))
            db.commit()
        client.close()
        engine.dispose()
        if args.in_process:
            app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report, indent=2)+'\n')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
