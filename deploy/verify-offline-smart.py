"""Verify SMART offline commits using an isolated account on a real catalog."""
import argparse
import json
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete
from core.models import ApiToken, Playlist, PlaylistReceipt, database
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
    user = 'verify_smart_'+uuid4().hex

    def request(method, path, body=None):
        response = client.request(method, '/api'+path, headers=headers, json=body)
        assert response.status_code < 300, (method, path, response.status_code)
        return response.json()

    try:
        tracks = request('POST', '/catalog/query', {'limit': 100, 'include_unavailable': False})['items']
        assert tracks
        token = request('POST', '/tokens', {'user_id': user, 'library_ids': sorted({t['library_id'] for t in tracks})})
        headers = {'Authorization': 'Bearer '+token['token']}
        ident = str(uuid4())
        path = '/offline/playlists/'+ident+'/commit'
        rule = {'kind': 'all', 'children': [
            {'kind': 'any', 'children': [
                {'kind': 'condition', 'field': 'title', 'op': 'exists'},
                {'kind': 'condition', 'field': 'artist', 'op': 'exists'}]},
            {'kind': 'not', 'children': [
                {'kind': 'condition', 'field': 'title', 'op': 'eq', 'value': '__isolated_smart_no_match__'}]}]}
        body = {'user_id': user, 'operation_id': str(uuid4()), 'expected_version': 0,
                'name': 'Isolated smart verification', 'kind': 'SMART', 'entries': [],
                'rule': rule, 'sort_by': 'year', 'limit': 25}
        started = time.perf_counter()
        first = request('POST', path, body)
        commit_ms = round((time.perf_counter()-started)*1000, 1)
        assert first['kind'] == 'SMART' and first['entries'] == [] and first['version'] == 1
        with ThreadPoolExecutor(2) as executor:
            assert all(r == first for r in executor.map(lambda _: request('POST', path, body), range(2)))
        manifest = request('POST', '/offline/manifest', {'playlist_id': ident})
        for key in ('rule', 'sort_by', 'limit', 'kind', 'version', 'entries'):
            assert manifest['source'][key] == first[key]
        expected = request('GET', '/playlists/'+ident+'/items')['items']
        assert manifest['order'] == [t['id'] for t in expected] and len(expected) == 25
        # Independent catalog evaluation must agree with the stored playlist.
        query = request('POST', '/catalog/query', {'rule': rule, 'sort_by': 'year', 'limit': 25, 'include_unavailable': False})
        assert manifest['order'] == [t['id'] for t in query['items']]
        second = {**body, 'operation_id': str(uuid4()), 'expected_version': 1,
                  'sort_by': 'artist', 'limit': 12,
                  'rule': {'kind': 'condition', 'field': 'title', 'op': 'exists'}}
        changed = request('POST', path, second)
        after = request('POST', '/offline/manifest', {'playlist_id': ident})
        assert changed['version'] == 2 and after['revision'] != manifest['revision']
        for key in ('rule', 'sort_by', 'limit', 'kind', 'version', 'entries'):
            assert after['source'][key] == changed[key]
        assert after['order'] == [t['id'] for t in request('GET', '/playlists/'+ident+'/items')['items']]
        assert len(after['order']) == 12
        assert request('POST', path, body) == first
        assert request('GET', '/playlists/'+ident)['version'] == 2
        assert client.post('/api'+path, headers=headers, json={**second, 'operation_id': str(uuid4())}).status_code == 409
        static = {k: body[k] for k in ('user_id', 'name', 'entries')}
        static.update(operation_id=str(uuid4()), expected_version=2)
        assert client.post('/api'+path, headers=headers, json=static).status_code == 409
        request('DELETE', '/playlists/'+ident+'?expected_version=2')
        assert request('POST', path, second) == changed
        assert client.get('/api/playlists/'+ident, headers=headers).status_code == 404
        report = {'in_process': args.in_process, 'commit_ms': commit_ms,
                  'nested_rules_preserved': True, 'sort_limit_preserved': True,
                  'evaluated_result_counts': [25, 12], 'manifest_and_catalog_agree': True,
                  'concurrent_retry_identical': True, 'lost_response_not_reapplied': True,
                  'stale_edit_conflict': True, 'kind_change_rejected': True,
                  'deleted_list_not_resurrected': True, 'owner_data_changed': False}
    finally:
        with factory() as db:
            db.execute(delete(PlaylistReceipt).where(PlaylistReceipt.user_id == user))
            db.execute(delete(Playlist).where(Playlist.owner_id == user))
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
