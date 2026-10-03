"""M3U round trip against a restored DB or live API; isolated owner, no source writes."""
import argparse
import base64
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
        app = create_app(settings); client = TestClient(app)
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=30)
    headers = {'Authorization': 'Bearer ' + settings.admin_token}
    user = 'verify_playlist_files_' + uuid4().hex

    def request(path, body, expected=200):
        response = client.post('/api' + path, headers=headers, json=body)
        assert response.status_code == expected, (path, response.status_code)
        return response.json()

    try:
        tracks = request('/catalog/query', {'limit': 100, 'include_unavailable': False})['items']
        first = tracks[0]; tracks = [t for t in tracks if t['library_id'] == first['library_id']][:10]
        library = first['library_id']
        token = request('/tokens', {'user_id': user, 'library_ids': [library]}, 201)
        headers = {'Authorization': 'Bearer ' + token['token']}
        order = (tracks * (5000 // len(tracks) + 1))[:5000]
        text = '#EXTM3U\r\n#PLAYLIST:File round trip\r\n' + '\r\n'.join('M:\\Music\\' + t['path'].replace('/', '\\') for t in order) + '\r\n'
        doc = {'content_base64': base64.b64encode(text.encode('utf-8-sig')).decode(),
               'relative_library_id': library, 'mappings': [{'library_id': library, 'root': 'M:/Music'}]}
        started = time.perf_counter(); preview = request('/playlist-files/preview', doc)
        elapsed = round((time.perf_counter() - started) * 1000, 1)
        ids = [t['id'] for t in order]
        assert preview['matched'] == 5000 and len(preview['assets']) == len(tracks)
        assert [row['candidates'][0] for row in preview['items']] == ids
        body = {'document': doc, 'preview_revision': preview['revision'], 'choices': ids,
                'playlist_id': str(uuid4()), 'operation_id': str(uuid4()), 'user_id': user, 'name': 'File round trip'}
        started = time.perf_counter()
        with ThreadPoolExecutor(4) as pool:
            replies = list(pool.map(lambda _: request('/playlist-files/import', body), range(4)))
        concurrent_ms = round((time.perf_counter() - started) * 1000, 1)
        assert all(r == replies[0] for r in replies) and replies[0]['entries'] == ids
        output = request(f"/playlists/{body['playlist_id']}/export-m3u", {'expected_version': 1})
        back = request('/playlist-files/preview', {'content_base64': base64.b64encode(output['text'].encode()).decode(), 'relative_library_id': library})
        assert [row['candidates'][0] for row in back['items']] == ids
        request(f"/playlists/{body['playlist_id']}/export-m3u", {'expected_version': 2}, 409)
        request('/playlist-files/import', {**body, 'choices': list(reversed(ids[:-1]))}, 409)
        with factory() as db:
            assert len(list(db.query(Playlist).filter_by(owner_id=user))) == 1
            assert len(list(db.query(PlaylistReceipt).filter_by(user_id=user))) == 1
        report = {'entries': len(ids), 'unique_files': len(tracks), 'preview_ms': elapsed,
                  'preview_json_bytes': len(json.dumps(preview, ensure_ascii=False).encode()),
                  'four_concurrent_imports_ms': concurrent_ms, 'single_receipt': True,
                  'roundtrip_order_and_duplicates': True, 'stale_version_rejected': True,
                  'changed_retry_rejected': True, 'source_files_written': False, 'in_process': args.in_process}
    finally:
        with factory() as db:
            db.execute(delete(PlaylistReceipt).where(PlaylistReceipt.user_id == user))
            db.execute(delete(Playlist).where(Playlist.owner_id == user))
            db.execute(delete(ApiToken).where(ApiToken.user_id == user)); db.commit()
        client.close(); engine.dispose()
        if args.in_process: app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
