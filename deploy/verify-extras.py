"""Read-only production metadata/original checks; no playlist or preference writes."""
import argparse
import hashlib
import json
import time
from pathlib import Path

import httpx
from core.artwork import artwork_for
from core.lyrics import lyrics_for
from core.media import resolve_asset
from core.models import FileAsset, database
from core.settings import Settings


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--in-process', action='store_true')
    parser.add_argument('--report', required=True)
    args = parser.parse_args()
    settings = Settings.from_env()
    engine, factory = database(settings.database_url)
    if args.in_process:
        from core.api import create_app
        from fastapi.testclient import TestClient
        app = create_app(settings)
        client = TestClient(app)
    else:
        client = httpx.Client(base_url='http://127.0.0.1:8780', timeout=60)
    client.headers['Authorization'] = 'Bearer '+settings.admin_token
    timings, images, lyrics_count, ranges = [], 0, 0, 0
    try:
        tracks = client.post('/api/catalog/query', json={'limit':10, 'include_unavailable':False}).json()['items']
        response = client.post('/api/offline/manifest', json={'asset_ids':[t['id'] for t in tracks]})
        response.raise_for_status()
        for track in response.json()['items']:
            with factory() as db:
                path = resolve_asset(db.get(FileAsset, track['id']), db)
                expected_image = artwork_for(path)
                expected_lyrics = lyrics_for(path)
                base = f"/api/offline/assets/{track['id']}"
                query = '?revision='+track['sha256']
                began = time.perf_counter()
                head = client.head(base+'/artwork'+query)
                image = client.get(base+'/artwork'+query)
                lyrics = client.get(base+'/lyrics'+query)
                timings.append(round((time.perf_counter()-began)*1000, 2))
                assert head.content == b''
                if expected_image:
                    assert head.status_code == image.status_code == 200
                    assert image.content == expected_image[0]
                    assert head.headers['x-content-sha256'] == image.headers['x-content-sha256'] == hashlib.sha256(image.content).hexdigest()
                    assert int(head.headers['content-length']) == len(image.content)
                    images += 1
                else:
                    assert head.status_code == image.status_code == 204
                assert lyrics.status_code == 200 and lyrics.json() == expected_lyrics
                assert lyrics.headers['x-content-sha256'] == hashlib.sha256(lyrics.content).hexdigest()
                lyrics_count += bool(expected_lyrics['text'])
                assert client.get(base+'/lyrics?revision='+'0'*64).status_code == 409
                with path.open('rb') as original:
                    for start in (0, track['bytes']//2, max(0, track['bytes']-4096)):
                        end = min(start+4095, track['bytes']-1)
                        part = client.get(track['content_url'], headers={'Range':f'bytes={start}-{end}'})
                        original.seek(start)
                        assert part.status_code == 206 and part.content == original.read(end-start+1)
                        ranges += 1
        report = {'tracks':len(tracks), 'matching_covers':images, 'matching_lyrics_responses':len(tracks),
                  'nonempty_lyrics':lyrics_count, 'original_ranges_identical':ranges, 'metadata_triplet_ms':timings,
                  'wrong_audio_revision_rejected':True, 'read_only':True, 'in_process':args.in_process,
                  'hardware_output_verified':False}
    finally:
        client.close(); engine.dispose()
        if args.in_process:
            app.state.engine.dispose()
    Path(args.report).write_text(json.dumps(report, indent=2)+'\n')
    print(json.dumps(report))


if __name__ == '__main__':
    main()
