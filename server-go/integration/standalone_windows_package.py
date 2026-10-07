"""Exercise an extracted Windows candidate with synthetic data and an owned DB.

Requires an already created loopback musiccore_go_probe_* UTF8 PostgreSQL DB.
No user settings, accounts, operating databases or original music are used.
"""
import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import secrets
import socket
import struct
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import wave


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--package-directory', type=Path, required=True)
    args = parser.parse_args()
    package = args.package_directory.resolve()
    if os.name != 'nt':
        raise SystemExit('This integration gate requires native Windows')
    dsn = os.environ['MUSIC_GO_REMOTE_MEDIA_TEST_DSN']
    selected = urllib.parse.urlsplit(dsn)
    assert selected.hostname == '127.0.0.1' and selected.path.startswith('/musiccore_go_probe_'), 'Requires an owned loopback test DB'
    rows = json.loads((package / 'MANIFEST.json').read_text())
    for row in rows:
        relative = Path(row['path'])
        assert not relative.is_absolute() and '..' not in relative.parts
        path = package / relative
        assert not path.is_symlink()
        data = path.read_bytes()
        assert len(data) == row['bytes'] and hashlib.sha256(data).hexdigest() == row['sha256'], 'Package manifest differs'
    print('PASS extracted package manifest', flush=True)
    process = None
    with tempfile.TemporaryDirectory(prefix='musiccore-native-package-') as temporary:
        work = Path(temporary)
        music = work / 'music'
        music.mkdir()
        original = music / '한글 日本 🎵.wav'
        with wave.open(str(original), 'wb') as output:
            output.setparams((2, 2, 44100, 0, 'NONE', 'not compressed'))
            output.writeframes(b''.join(struct.pack('<hh', int(12000 * math.sin(i * 2 * math.pi * 440 / 44100)), int(10000 * math.sin(i * 2 * math.pi * 660 / 44100))) for i in range(88200)))
        source = original.read_bytes()
        token = secrets.token_urlsafe(32)
        env = {k: v for k, v in os.environ.items() if not k.startswith(('MUSIC_', 'NAVIDROME_'))}
        env.update(MUSIC_DATABASE_URL=dsn, MUSIC_CORE_TOKEN=token, MUSIC_STATE_DIR=str(work),
                   MUSIC_ALLOWED_ROOTS=json.dumps([str(music)]), MUSIC_CONTROLLER_DIR=str(package / 'controller'),
                   MUSIC_TRANSCODE_CACHE_DIR=str(work / 'transcodes'), MUSIC_ARTWORK_CACHE_DIR=str(work / 'artwork'),
                   MUSIC_FFMPEG=os.environ['MUSIC_GO_TRANSCODE_TEST_FFMPEG'], MUSIC_ARTWORK_PRECACHE='false', MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0')
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        base = f'http://127.0.0.1:{port}'

        def request(path, method='GET', value=None, headers=None):
            headers = {'Authorization': 'Bearer ' + token, **(headers or {})}
            data = None if value is None else json.dumps(value).encode()
            if data is not None:
                headers['Content-Type'] = 'application/json'
            try:
                with urllib.request.urlopen(urllib.request.Request(base + path, data=data, headers=headers, method=method), timeout=15) as response:
                    body = response.read()
                    return response.status, json.loads(body) if 'application/json' in response.headers.get('Content-Type', '') else body
            except urllib.error.HTTPError as error:
                raise AssertionError(f'{method} {path.split("?")[0]} returned {error.code}') from None

        with (work / 'server.log').open('w') as log:
            try:
                # The shipped launcher must forward the maintenance argument.
                subprocess.run(['pwsh', '-NoProfile', '-File', str(package / 'run-core.ps1'), '-initialize-database'], env=env, stdout=log, stderr=log, check=True)

                def start():
                    nonlocal process
                    process = subprocess.Popen([str(package / 'bin/music-core-go.exe'), '-standalone', '-listen', f'127.0.0.1:{port}'], env=env, cwd=work, stdout=log, stderr=log)
                    for _ in range(100):
                        assert process.poll() is None, 'Packaged CLI exited before readiness'
                        try:
                            _, health = request('/health')
                            assert health['python_fallback'] is False
                            return
                        except urllib.error.URLError:
                            time.sleep(.05)
                    raise AssertionError('Packaged CLI readiness timeout')

                start()
                assert b'id="root"' in request('/')[1]
                print('PASS packaged launcher, real Go CLI and Controller', flush=True)
                _, library = request('/api/libraries', 'POST', {'name': 'Synthetic Windows package', 'path': str(music)})

                def scan():
                    status, job = request('/api/libraries/' + library['id'] + '/scans', 'POST', {})
                    assert status == 202
                    for _ in range(200):
                        _, result = request('/api/scans/' + job['id'])
                        if result['status'] not in ('queued', 'running'):
                            assert result['status'] == 'complete'
                            return result
                        time.sleep(.05)
                    raise AssertionError('Packaged CLI scan timeout')

                scan()
                _, catalog = request('/api/catalog/query', 'POST', {'library_ids': [library['id']]})
                assert catalog['total'] == 1
                aid = catalog['items'][0]['id']
                print('PASS library registration, handle metadata worker, PostgreSQL and Unicode catalog', flush=True)
                _, ticket = request('/api/assets/' + aid + '/playback-ticket', 'POST', {})
                media = request(ticket['url'])[1]
                assert hashlib.sha256(media).digest() == hashlib.sha256(source).digest()
                assert request(ticket['url'], headers={'Range': 'bytes=0-31'}) == (206, source[:32])
                print('PASS packaged original playback and Range', flush=True)
                _, preference = request('/api/assets/' + aid + '/preferences', 'PATCH', {'expected_version': 0, 'favorite': True, 'rating': 4.5})
                assert preference['favorite'] and preference['rating'] == 4.5
                original.rename(music / 'moved.wav')
                assert scan()['progress']['moved'] == 1
                _, catalog = request('/api/catalog/query', 'POST', {'library_ids': [library['id']]})
                assert catalog['items'][0]['id'] == aid
                assert request('/api/assets/' + aid + '/preferences')[1]['favorite']
                print('PASS file move preserves asset and preferences', flush=True)
                process.terminate()
                process.wait(timeout=10)
                process = None
                start()
                assert request('/api/assets/' + aid + '/preferences')[1]['favorite']
                assert request('/api/catalog/query', 'POST', {'asset_ids': [aid]})[1]['total'] == 1
                print('PASS process restart releases DB ownership and retains preferences', flush=True)
            finally:
                if process is not None and process.poll() is None:
                    process.terminate()
                    process.wait(timeout=10)


if __name__ == '__main__':
    main()
