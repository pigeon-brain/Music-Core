"""Verify prepared transitions against a restored PostgreSQL DB or live API.

Only an isolated temporary listener is modified. Original files are read-only.
"""
import argparse
import hashlib
import json
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete, select
from core.media import resolve_asset
from core.models import ApiToken, FileAsset, ListenEvent, PlaybackCommandReceipt, PlaybackSession, database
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
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=30)
    headers = {'Authorization': 'Bearer ' + settings.admin_token}
    user = 'verify_prepared_' + uuid4().hex
    sid = None

    def request(method, path, body=None):
        response = client.request(method, '/api' + path, headers=headers, json=body)
        assert response.status_code < 300, (method, path, response.status_code)
        return response.json()

    def command(state, action, **values):
        return request('POST', f'/playback/sessions/{sid}/commands', dict(
            command_id=str(uuid4()), expected_version=state['version'], action=action, **values))['session']

    try:
        tracks = request('POST', '/catalog/query', {'limit': 100, 'include_unavailable': False})['items']
        track = next(t for t in tracks if t['metadata'].get('duration', 0) > 10)
        token = request('POST', '/tokens', {'user_id': user, 'library_ids': [track['library_id']]})
        headers = {'Authorization': 'Bearer ' + token['token']}
        state = request('PUT', '/playback/current')
        sid = state['id']
        assert state['prepared_transitions']
        state = command(state, 'replace', source={'asset_ids': [track['id']] * 3})
        claimed = request('POST', f'/playback/sessions/{sid}/output/claim', dict(command_id=str(uuid4()),
            expected_version=state['version'], client_id=str(uuid4()), label='Prepared transition verification'))
        state = claimed['session']
        lease = dict(generation=state['output']['generation'], lease_token=claimed['lease_token'])
        started = time.perf_counter()
        prepared = request('POST', f'/playback/sessions/{sid}/output/prepare-next', dict(**lease, expected_version=state['version']))['next']
        prepare_ms = round((time.perf_counter() - started) * 1000, 1)
        same = request('POST', f'/playback/sessions/{sid}/output/prepare-next', dict(**lease, expected_version=state['version']))['next']
        assert prepared['playback_id'] == same['playback_id'] and prepared['command_id'] == same['command_id']
        assert prepared['entry_id'] == state['queue'][1]['id']
        with factory() as db:
            path = resolve_asset(db.get(FileAsset, track['id']), db)
        ranges = []
        for offset in [0, path.stat().st_size // 2, max(0, path.stat().st_size - 65536)]:
            with path.open('rb') as source:
                source.seek(offset)
                raw = source.read(65536)
            response = client.get(prepared['url'], headers={'Range': f'bytes={offset}-{offset + len(raw) - 1}'})
            assert response.status_code == 206 and response.content == raw
            ranges.append({'offset': offset, 'bytes': len(raw), 'sha256': hashlib.sha256(raw).hexdigest()})
        body = dict(**lease, command_id=prepared['command_id'], expected_version=state['version'], prepared_token=prepared['token'],
                    sequence=1, previous_position=track['metadata']['duration'], position=0)
        started = time.perf_counter()
        with ThreadPoolExecutor(4) as pool:
            results = list(pool.map(lambda _: request('POST', f'/playback/sessions/{sid}/output/transition', body), range(4)))
        commit_ms = round((time.perf_counter() - started) * 1000, 1)
        assert sum(not r['duplicate'] for r in results) == 1
        updated = results[0]['session']
        assert updated['version'] == state['version'] + 1 and updated['playback_id'] == prepared['playback_id']
        assert updated['current_entry_id'] == state['queue'][1]['id'] and updated['queue'] == state['queue']
        assert client.get(prepared['url'], headers={'Range': 'bytes=0-31'}).status_code == 206
        next_prepared = request('POST', f'/playback/sessions/{sid}/output/prepare-next', dict(**lease, expected_version=updated['version']))['next']
        paused = command(updated, 'pause')
        assert client.get(next_prepared['url'], headers={'Range': 'bytes=0-31'}).status_code == 409
        stale = {**body, 'command_id': next_prepared['command_id'], 'expected_version': updated['version'],
                 'prepared_token': next_prepared['token'], 'sequence': 2}
        assert client.post(f'/api/playback/sessions/{sid}/output/transition', headers=headers, json=stale).status_code == 409
        retry = request('POST', f'/playback/sessions/{sid}/output/transition', body)
        assert retry['duplicate'] and retry['session']['desired_state'] == 'paused'
        command(paused, 'release_output')
        with factory() as db:
            assert db.scalar(select(ListenEvent).where(ListenEvent.user_id == user)) is None
        result = dict(in_process=args.in_process, prepare_ms=prepare_ms, concurrent_commit_ms=commit_ms,
            concurrent_requests=4, committed_once=True, stable_preparation=True, duplicate_occurrences_preserved=True,
            pending_and_committed_media_accepted=True, pause_fence_verified=True, live_retry_state=True,
            original_ranges=ranges, owner_data_modified=False, simulated_positions_not_counted_as_listening=True,
            hardware_gapless_verified=False)
    finally:
        with factory() as db:
            sessions = select(PlaybackSession.id).where(PlaybackSession.owner_id == user)
            db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id.in_(sessions)))
            db.execute(delete(PlaybackSession).where(PlaybackSession.owner_id == user))
            db.execute(delete(ListenEvent).where(ListenEvent.user_id == user))
            db.execute(delete(ApiToken).where(ApiToken.user_id == user))
            db.commit()
        client.close(); engine.dispose()
        if args.in_process:
            app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(result, indent=2) + '\n')
    print(json.dumps(result))


if __name__ == '__main__':
    main()
