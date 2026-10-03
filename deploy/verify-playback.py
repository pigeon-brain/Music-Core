"""Exercise queue concurrency and output authority against real catalog data.

Use --in-process with an isolated restored DB before deployment, or the running
loopback service afterwards. Only uniquely named verification records are removed.
No credentials or signed media URLs are included in the report.
"""
import argparse
import json
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete, select

from core.models import ApiToken, PlaybackCommandReceipt, PlaybackSession, Playlist, database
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
        client = TestClient(create_app(settings))
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=60)
    owner_headers = {'Authorization': 'Bearer ' + settings.admin_token, 'X-Music-Core-Request': 'verification'}
    user_id = 'verify_queue_' + uuid4().hex[:12]
    created_sessions, created_lists, created_tokens = [], [], []
    report = {'verified_at': datetime.now(timezone.utc).isoformat(), 'isolated_database': args.in_process}

    def req(method, path, expected=200, headers=None, **kwargs):
        response = client.request(method, '/api' + path, headers=headers or owner_headers, **kwargs)
        assert response.status_code == expected, f'{method} {path}: {response.status_code}'
        return response.json() if response.content and response.headers.get('content-type', '').startswith('application/json') else response

    def token(user, libraries):
        value = req('POST', '/tokens', expected=201, json={'user_id': user, 'library_ids': libraries})
        created_tokens.append(value['id'])
        return {'Authorization': 'Bearer ' + value['token'], 'X-Music-Core-Request': 'verification'}

    try:
        catalog = req('POST', '/catalog/query', json={'limit': 3, 'include_unavailable': False})['items']
        assert len(catalog) == 3
        ids = [row['id'] for row in catalog]
        libraries = sorted({row['library_id'] for row in catalog})
        actor = token(user_id, libraries)
        sid = str(uuid4())
        s = req('POST', '/playback/sessions', expected=201, headers=actor, json={'id': sid, 'name': '검증 전용 ' + user_id})
        created_sessions.append(sid)
        route = f'/playback/sessions/{sid}'

        def command(state, action, **values):
            return {'command_id': str(uuid4()), 'expected_version': state['version'], 'action': action, **values}

        def change(state, action, **values):
            return req('POST', route + '/commands', headers=actor, json=command(state, action, **values))['session']

        static = req('POST', '/playlists', expected=201, headers=actor, json={'name': '검증 전용 ' + user_id, 'kind': 'STATIC', 'entries': [ids[0], ids[1], ids[0]]})
        created_lists.append(static['id'])
        body = command(s, 'replace', source={'playlist_id': static['id'], 'expected_playlist_version': 1})
        s = req('POST', route + '/commands', headers=actor, json=body)['session']
        assert [e['asset_id'] for e in s['queue']] == [ids[0], ids[1], ids[0]]
        assert len({e['id'] for e in s['queue']}) == 3
        assert req('POST', route + '/commands', headers=actor, json=body)['duplicate']
        req('POST', route + '/commands', expected=409, headers=actor, json=command({**s, 'version': 1}, 'clear'))
        e = s['queue']
        s = change(s, 'move', entry_id=e[2]['id'], before_entry_id=e[1]['id'])
        assert [x['id'] for x in s['queue']] == [e[0]['id'], e[2]['id'], e[1]['id']]
        s = change(s, 'remove', entry_id=e[2]['id'])
        s = change(s, 'insert_next', source={'asset_ids': [ids[2], ids[0]]})
        assert [x['asset_id'] for x in s['queue']] == [ids[0], ids[2], ids[0], ids[1]]
        report['ordered_duplicate_queue_and_edits'] = True

        smart = req('POST', '/playlists', expected=201, headers=actor, json={'name': '스마트 검증 ' + user_id, 'kind': 'SMART',
            'rule': {'kind': 'condition', 'field': 'duration', 'op': 'gte', 'value': 60}, 'limit': 2})
        created_lists.append(smart['id'])
        expected = req('GET', f"/playlists/{smart['id']}/items", headers=actor)['items']
        assert len(expected) == 2
        s = change(s, 'append', source={'playlist_id': smart['id'], 'expected_playlist_version': 1})
        frozen = s['queue'][-2:]
        assert [x['asset_id'] for x in frozen] == [x['id'] for x in expected]
        req('PUT', f"/playlists/{smart['id']}", headers=actor, json={'name': smart['name'], 'kind': 'SMART',
            'rule': smart['rule'], 'limit': 1, 'expected_version': 1})
        assert req('GET', route, headers=actor)['queue'][-2:] == frozen
        report['smart_result_frozen'] = True

        competing = [command(s, 'append', source={'asset_ids': [i]}) for i in ids[:2]]
        with ThreadPoolExecutor(max_workers=2) as pool:
            responses = list(pool.map(lambda b: client.post('/api' + route + '/commands', headers=actor, json=b), competing))
        assert sorted(r.status_code for r in responses) == [200, 409]
        s = req('GET', route, headers=actor)
        repeated = command(s, 'append', source={'asset_ids': [ids[0]]})
        with ThreadPoolExecutor(max_workers=2) as pool:
            responses = list(pool.map(lambda _: client.post('/api' + route + '/commands', headers=actor, json=repeated), range(2)))
        assert all(r.status_code == 200 for r in responses)
        assert sorted(r.json()['duplicate'] for r in responses) == [False, True]
        s = req('GET', route, headers=actor)
        assert s['queue_count'] == 8
        report['postgresql_conflict_and_retry'] = True

        def claim(state, takeover=False):
            return req('POST', route + '/output/claim', headers=actor, json={'command_id': str(uuid4()),
                'expected_version': state['version'], 'client_id': str(uuid4()), 'label': '검증 전용 출력', 'takeover': takeover})

        output = claim(s)
        s = output['session']
        lease = {'generation': s['output']['generation'], 'lease_token': output['lease_token']}
        first_report = {**lease, 'sequence': 1, 'transport_revision': s['transport_revision'],
                        'entry_id': s['current_entry_id'], 'state': 'playing', 'position': 2}
        s = req('POST', route + '/output/report', headers=actor, json=first_report)['session']
        assert s['observed_state'] == 'playing' and s['position'] == 2
        assert not req('POST', route + '/output/report', headers=actor, json=first_report)['accepted']
        media = req('POST', route + '/output/ticket', headers=actor, json=lease)['url']
        response = client.get(media, headers={'Range': 'bytes=0-63'})
        assert response.status_code == 206 and len(response.content) == 64
        new_output = claim(s, True)
        s = new_output['session']
        assert s['desired_position'] == 2 and s['observed_state'] == 'pending'
        req('POST', route + '/output/report', expected=409, headers=actor, json={**first_report, 'sequence': 2})
        assert client.get(media, headers={'Range': 'bytes=0-63'}).status_code == 409
        report['output_transfer_stale_report_and_media_fenced'] = True

        other = token(user_id + '_other', libraries)
        req('GET', route, expected=404, headers=other)
        restricted = token(user_id, [])
        req('GET', route, expected=403, headers=restricted)
        req('DELETE', '/tokens/' + created_tokens[0])
        response = client.get('/api' + route, headers=actor)
        assert response.status_code in (401, 403)
        report['user_library_and_revoked_token_authority'] = True
        report['queue_count'] = s['queue_count']
    finally:
        client.close()
        # All identifiers came from this process; inspect ownership before cleanup.
        with factory() as db:
            for sid in created_sessions:
                row = db.get(PlaybackSession, sid)
                assert row is not None and row.owner_id == user_id and row.name == '검증 전용 ' + user_id
                db.execute(delete(PlaybackCommandReceipt).where(PlaybackCommandReceipt.session_id == sid))
                db.delete(row)
            for pid in created_lists:
                row = db.get(Playlist, pid)
                assert row is not None and row.owner_id == user_id
                db.delete(row)
            for tid in created_tokens:
                row = db.get(ApiToken, tid)
                assert row is not None and row.user_id in (user_id, user_id + '_other')
                db.delete(row)
            db.commit()
        engine.dispose()
    report['temporary_records_removed'] = True
    Path(args.report).write_text(json.dumps(report, indent=2) + '\n')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
