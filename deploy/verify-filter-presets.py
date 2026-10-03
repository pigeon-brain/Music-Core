"""Verify owned rule documents on a restored PostgreSQL DB or live API, then clean only this owner."""
import argparse
import json
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import delete, func, select
from core.models import ApiToken, FilterPreset, FilterPresetReceipt, database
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
        app = create_app(settings); client = TestClient(app)
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=30)
    admin = {'Authorization': 'Bearer ' + settings.admin_token}
    user = 'verify_filter_presets_' + uuid4().hex
    headers = admin

    def request(method, path, body=None, expected=200, auth=None):
        response = client.request(method, '/api' + path, headers=auth or headers, json=body)
        assert response.status_code == expected, (method, path, response.status_code)
        return response.json()

    try:
        token = request('POST', '/tokens', {'user_id': user, 'library_ids': []}, 201)
        headers = {'Authorization': 'Bearer ' + token['token']}
        ident = str(uuid4()); path = '/filter-presets/' + ident
        rule = {'kind': 'all', 'children': [
            {'kind': 'condition', 'field': 'rating', 'op': 'gte', 'value': 4},
            {'kind': 'not', 'children': [{'kind': 'condition', 'field': 'genre', 'op': 'contains', 'value': 'Skip'}]}]}
        body = dict(operation_id=str(uuid4()), user_id=user, expected_version=0, name='Saved %_ filter', rule=rule)
        started = time.perf_counter()
        with ThreadPoolExecutor(4) as pool:
            replies = list(pool.map(lambda _: request('PUT', path, body), range(4)))
        create_ms = round((time.perf_counter()-started)*1000, 1)
        assert all(r == replies[0] for r in replies) and replies[0]['version'] == 1
        request('GET', path, auth=admin, expected=404)
        request('PUT', path, {**body, 'name': 'Changed'}, expected=409)
        def update(_):
            return client.put('/api'+path, headers=headers, json={**body, 'expected_version': 1, 'operation_id': str(uuid4())}).status_code
        with ThreadPoolExecutor(4) as pool:
            statuses = list(pool.map(update, range(4)))
        assert sorted(statuses) == [200, 409, 409, 409], statuses
        current = request('GET', path); assert current['version'] == 2
        removal = dict(operation_id=str(uuid4()), user_id=user, expected_version=2)
        request('DELETE', path, removal)
        assert request('PUT', path, body) == replies[0]
        request('DELETE', path, removal)
        request('GET', path, expected=404)
        with factory() as db:
            assert db.scalar(select(func.count()).select_from(FilterPreset).where(FilterPreset.owner_id == user)) == 0
            assert db.scalar(select(func.count()).select_from(FilterPresetReceipt).where(FilterPresetReceipt.user_id == user)) == 3
            db.add_all([FilterPreset(id=str(uuid4()), owner_id=user, name=f'Example {i:04}', rule=rule) for i in range(2500)])
            db.commit()
        timings = []
        for offset in (0, 2400):
            started = time.perf_counter(); page = request('GET', f'/filter-presets?offset={offset}&limit=100')
            timings.append(round((time.perf_counter()-started)*1000, 1))
            assert page['total'] == 2500 and len(page['items']) == 100 and all('rule' not in row for row in page['items'])
        assert request('GET', '/filter-presets?q=%25_')['total'] == 0
        report = dict(in_process=args.in_process, four_concurrent_creates_ms=create_ms, single_create_effect=True,
                      stale_updates_rejected=3, deleted_preset_not_revived_by_retry=True, owner_isolation=True,
                      presets=2500, first_and_last_page_ms=timings, page_json_bytes=len(json.dumps(page).encode()),
                      full_rules_excluded_from_list=True, existing_user_data_changed=False, source_files_written=False)
    finally:
        with factory() as db:
            db.execute(delete(FilterPresetReceipt).where(FilterPresetReceipt.user_id == user))
            db.execute(delete(FilterPreset).where(FilterPreset.owner_id == user))
            db.execute(delete(ApiToken).where(ApiToken.user_id == user)); db.commit()
        client.close(); engine.dispose()
        if args.in_process: app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report, indent=2)+'\n', encoding='utf-8')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
