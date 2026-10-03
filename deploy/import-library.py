"""Run locally on the Core VM as musiccore; imports only, no Navidrome writes."""
import argparse
import json
import time
from pathlib import Path

import httpx


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--skip-scan', action='store_true', help='Resume provider import after a completed scan')
    parser.add_argument('--verify-duplicates', action='store_true', help='Read duplicate source originals and compare full hashes')
    args = parser.parse_args()
    with httpx.Client(base_url='http://127.0.0.1:8780', timeout=None, transport=httpx.HTTPTransport(retries=5),
                      headers={'X-Music-Core-Request': 'controller'}) as client:
        def request(method, path, **kwargs):
            response = client.request(method, path, **kwargs)
            response.raise_for_status()
            return response.json()
        libraries = request('GET', '/api/libraries')
        existing = next((item for item in libraries if item['path'] == '/srv/music'), None)
        if args.skip_scan and (not existing or existing['status'] not in {'complete', 'partial'}):
            raise RuntimeError('A completed library scan is required before resuming import')
        library = existing['id'] if existing else None
        if not library:
            library = request('POST', '/api/libraries', json={'name': 'NAS Music', 'path': '/srv/music'})['id']
        report = {'library_id': library}
        if args.skip_scan:
            report['scan'] = existing['scan_report']
        else:
            print('Scanning NAS music', flush=True)
            job = request('POST', f'/api/libraries/{library}/scans')
            while job['status'] in {'queued', 'running'}:
                time.sleep(5)
                job = request('GET', f"/api/scans/{job['id']}")
            if job['status'] not in {'complete', 'partial'}:
                raise RuntimeError(f"Scan did not complete: {job['status']}")
            report['scan'] = job['progress']
        print(json.dumps(report['scan'], ensure_ascii=False), flush=True)
        if report['scan'].get('status') == 'unavailable':
            raise RuntimeError('Music library unavailable; provider sync and copying were not started')
        report['navidrome'] = request('POST', '/api/providers/navidrome/sync', json={
            'library_id': library, 'verify_duplicate_paths': args.verify_duplicates})
        print(json.dumps(report['navidrome'], ensure_ascii=False), flush=True)
        current_names = {item['name'] for item in request('GET', '/api/playlists')}
        report['playlists_copied'] = 0
        for source in request('GET', '/api/providers/navidrome/playlists'):
            if source['name'] + ' · 가져온 사본' not in current_names:
                request('POST', f"/api/providers/navidrome/playlists/{source['id']}/copy")
                report['playlists_copied'] += 1
        Path('/var/lib/music-core/import-report.json').write_text(json.dumps(report, ensure_ascii=False, indent=2) + '\n')
        print(json.dumps(report, ensure_ascii=False), flush=True)


if __name__ == '__main__':
    main()
