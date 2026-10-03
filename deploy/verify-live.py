"""Verify real catalog and provider copies; temporary API objects are cleaned up."""
import json
import time
from pathlib import Path
from uuid import uuid4

import httpx
from sqlalchemy import select

from core.models import FileAsset, Library, ProviderMapping, database
from core.providers import NavidromeAdapter
from core.settings import Settings
from core.sync import INSTANCE


def condition(field, op, value=None):
    return {'kind': 'condition', 'field': field, 'op': op, 'value': value}


def main():
    settings = Settings.from_env()
    engine, factory = database(settings.database_url)
    report, created, tokens = {}, [], []
    with httpx.Client(base_url='http://127.0.0.1:8780', timeout=120,
                      headers={'X-Music-Core-Request': 'controller'}) as client:
        def request(method, path, **kwargs):
            response = client.request(method, path, **kwargs)
            response.raise_for_status()
            return response.json()

        def catalog(**params):
            rows, total = [], None
            while total is None or len(rows) < total:
                result = request('POST', '/api/catalog/query', json={'limit': 5000, 'offset': len(rows), **params})
                total = result['total']
                if not result['items']:
                    break
                rows.extend(result['items'])
            assert len(rows) == total
            return rows

        try:
            status = request('GET', '/api/status')
            assert status['auth_mode'] == 'local' and status['admin']
            started = time.monotonic()
            rows = catalog(include_unavailable=False)
            report['catalog_seconds'] = round(time.monotonic() - started, 3)
            report['available_assets'] = len(rows)
            assert len(rows) > 3 and len({row['id'] for row in rows}) == len(rows)

            # Expected results use a separate direct expression over real tags,
            # not the production rule evaluator.
            rule = {'kind': 'all', 'children': [
                {'kind': 'any', 'children': [condition('genre', 'exists'), condition('codec', 'eq', 'FLAC')]},
                {'kind': 'not', 'children': [condition('duration', 'lt', 60)]},
                {'kind': 'any', 'children': [condition('year', 'missing'), condition('year', 'gte', 2000)]},
            ]}
            expected = [row['id'] for row in rows if
                (bool(row['metadata'].get('genre')) or row['metadata'].get('codec') == 'FLAC')
                and row['metadata'].get('duration') is not None and row['metadata']['duration'] >= 60
                and (row['metadata'].get('year') is None or row['metadata']['year'] >= 2000)]
            actual = catalog(rule=rule, include_unavailable=False)
            assert [row['id'] for row in actual] == expected
            smart = request('POST', '/api/playlists', json={
                'name': '자동 검증 임시 스마트 ' + uuid4().hex[:8], 'kind': 'SMART', 'rule': rule, 'limit': 5000})
            created.append(smart['id'])
            smart_items = request('GET', f"/api/playlists/{smart['id']}/items")
            assert smart_items['matched_total'] == len(expected)
            assert [row['id'] for row in smart_items['items']] == expected[:5000]
            assert request('GET', f"/api/playlists/{smart['id']}")['rule'] == smart['rule']
            report['nested_rule_matches'] = len(expected)

            entries = [rows[0]['id'], rows[1]['id'], rows[0]['id']]
            item = request('POST', '/api/playlists', json={
                'name': '자동 검증 임시 일반 ' + uuid4().hex[:8], 'kind': 'STATIC', 'entries': entries})
            created.append(item['id'])
            assert [row['id'] for row in request('GET', f"/api/playlists/{item['id']}/items")['items']] == entries
            changed = [rows[1]['id'], rows[0]['id'], rows[2]['id'], rows[0]['id']]
            payload = {'name': item['name'], 'kind': 'STATIC', 'entries': changed, 'expected_version': 1}
            updated = request('PUT', f"/api/playlists/{item['id']}", json=payload)
            assert updated['entries'] == changed and updated['version'] == 2
            assert client.put(f"/api/playlists/{item['id']}", json={**payload, 'entries': entries}).status_code == 409
            assert request('GET', f"/api/playlists/{item['id']}")['entries'] == changed
            report['static_order_duplicates_conflict'] = True

            scoped = request('POST', '/api/tokens', json={
                'user_id': 'verify_' + uuid4().hex[:12], 'library_ids': [rows[0]['library_id']]})
            tokens.append(scoped['id'])
            headers = {'Authorization': 'Bearer ' + scoped['token'], 'Range': 'bytes=0-63'}
            assert client.get(f"/api/playlists/{item['id']}", headers=headers).status_code == 404
            with factory() as db:
                asset = db.get(FileAsset, rows[0]['id'])
                library = db.get(Library, asset.library_id)
                source_path = Path(library.root) / asset.relative_path
                with source_path.open('rb') as handle:
                    beginning = handle.read(64)
                    handle.seek(-32, 2)
                    ending = handle.read(32)
            stream = f"/api/assets/{rows[0]['id']}/stream"
            first = client.get(stream, headers=headers)
            assert first.status_code == 206 and first.content == beginning
            last = client.get(stream, headers={**headers, 'Range': 'bytes=-32'})
            assert last.status_code == 206 and last.content == ending
            assert client.head(stream, headers=headers).status_code == 206
            request('DELETE', f"/api/tokens/{scoped['id']}")
            tokens.remove(scoped['id'])
            assert client.get(stream, headers=headers).status_code == 401
            report['real_file_range_scope_revocation'] = True

            adapter = NavidromeAdapter(settings.navidrome_url, settings.navidrome_user, settings.navidrome_password)
            sources = adapter.playlists()
            copies = request('GET', '/api/playlists')
            with factory() as db:
                mappings = {row.external_id: row.asset_id for row in db.scalars(
                    select(ProviderMapping).where(ProviderMapping.instance == INSTANCE))}
            copied = []
            for source in sources:
                original = adapter.playlist(source['id'])
                ordered = [mappings[song['id']] for song in original.get('entry', [])]
                matches = [p for p in copies if p['name'] == source['name'] + ' · 가져온 사본' and p['entries'] == ordered]
                assert matches, f"Missing or different source playlist copy: {source['id']}"
                copied.append({'source_id': source['id'], 'entries': len(ordered),
                               'repeated_entries': len(ordered) - len(set(ordered))})
            report['source_playlist_copies'] = copied
            report['navidrome_writes'] = 0
        finally:
            for token_id in tokens:
                request('DELETE', f'/api/tokens/{token_id}')
            for playlist_id in created:
                current = request('GET', f'/api/playlists/{playlist_id}')
                request('DELETE', f"/api/playlists/{playlist_id}?expected_version={current['version']}")
            engine.dispose()
    path = Path('/var/lib/music-core/verification/live-api.json')
    path.parent.mkdir(exist_ok=True)
    path.write_text(json.dumps(report, ensure_ascii=False, indent=2) + '\n')
    print(json.dumps(report, ensure_ascii=False))


if __name__ == '__main__':
    main()
