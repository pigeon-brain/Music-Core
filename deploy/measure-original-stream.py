"""Read-only source hashes, full original transfer and bounded query timings."""
import hashlib
import json
import statistics
import time
from pathlib import Path

import httpx
from sqlalchemy import select

from core.media import resolve_asset
from core.models import FileAsset, database
from core.settings import Settings


def main():
    settings = Settings.from_env()
    engine, factory = database(settings.database_url)
    report = {'scope': 'server_loopback_and_NAS', 'queries': {}, 'samples': []}
    with httpx.Client(base_url='http://127.0.0.1:8780', headers={'Authorization': 'Bearer ' + settings.admin_token}, timeout=60) as client:
        for name, endpoint, body in [('albums', '/browse/albums?limit=48', None), ('artists', '/browse/artists?limit=48', None),
                                     ('catalog100', '/catalog/query', {}), ('catalog_search', '/catalog/query', {'query': 'Cory Wong'})]:
            times = []
            for i in range(6):
                started = time.perf_counter()
                response = client.request('GET' if body is None else 'POST', '/api' + endpoint, json=body)
                response.raise_for_status()
                if i:
                    times.append((time.perf_counter() - started) * 1000)
            report['queries'][name] = {'median_ms': round(statistics.median(times), 1), 'max_ms': round(max(times), 1), 'bytes': len(response.content), 'total': response.json()['total']}
        with factory() as db:
            assets = list(db.scalars(select(FileAsset).where(FileAsset.status == 'available')))
            samples = []
            for codec in ['FLAC', 'MP3', 'M4A']:
                candidates = [a for a in assets if a.tags.get('codec') == codec and int(a.size) <= 100_000_000]
                if candidates:
                    samples.append(max(candidates, key=lambda a: (a.tags.get('sample_rate') or 0, a.tags.get('bit_depth') or 0)))
            for asset in samples:
                path = resolve_asset(asset, db)
                with path.open('rb') as stream:
                    expected = hashlib.file_digest(stream, 'sha256').hexdigest()
                digest = hashlib.sha256()
                count = 0
                started = time.perf_counter()
                with client.stream('GET', f'/api/assets/{asset.id}/stream') as response:
                    response.raise_for_status()
                    assert 'content-encoding' not in response.headers
                    for chunk in response.iter_bytes():
                        digest.update(chunk)
                        count += len(chunk)
                elapsed = time.perf_counter() - started
                assert digest.hexdigest() == expected and count == path.stat().st_size
                for start in [0, count // 2, count - 1024]:
                    end = min(count - 1, start + 1023)
                    partial = client.get(f'/api/assets/{asset.id}/stream', headers={'Range': f'bytes={start}-{end}'})
                    assert partial.status_code == 206
                    with path.open('rb') as source:
                        source.seek(start)
                        assert partial.content == source.read(end - start + 1)
                report['samples'].append({'asset_id': asset.id, 'codec': asset.tags.get('codec'), 'sample_rate': asset.tags.get('sample_rate'),
                    'bit_depth': asset.tags.get('bit_depth'), 'bytes': count, 'sha256': expected, 'source_and_stream_equal': True,
                    'range_checks': 3, 'seconds': round(elapsed, 3), 'MiB_per_second': round(count / 1024**2 / elapsed, 2)})
    engine.dispose()
    Path('/var/lib/music-core/verification/basics-audio-performance.json').write_text(json.dumps(report, indent=2))
    print(json.dumps(report))


if __name__ == '__main__':
    main()
