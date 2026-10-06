import argparse
import hashlib
import http.server
import threading
import urllib.parse
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import time
import urllib.error
import urllib.request
import uuid

parser = argparse.ArgumentParser(description="Real standalone Go HTTP integration against a disposable migrated PostgreSQL database.")
parser.add_argument('--binary', type=Path, required=True)
parser.add_argument('--database-url', required=True)
parser.add_argument('--controller-dir', type=Path, required=True)
parser.add_argument('--corpus', type=Path, required=True, help='Synthetic album directory from local_metadata_fixture.py')
parser.add_argument('--evidence-dir', type=Path, required=True, help='New directory; existing paths are rejected')
args = parser.parse_args()
db = urllib.parse.urlsplit(args.database_url)
if db.scheme not in ('postgresql', 'postgres') or not db.path.lstrip('/').startswith('musiccore_go_probe_'):
    parser.error('Use a disposable database named musiccore_go_probe_*; production databases are refused.')
args.binary = args.binary.resolve()
args.controller_dir = args.controller_dir.resolve()
args.corpus = args.corpus.resolve()
run = args.evidence_dir.resolve()
run.mkdir(mode=0o700, parents=True, exist_ok=False)
music = run / 'music'
music.mkdir()
original = args.corpus / 'tagged.flac'
shutil.copyfile(original, music / 'track.flac')
token = secrets.token_urlsafe(32)
with socket.socket() as sock:
    sock.bind(('127.0.0.1', 0))
    port = sock.getsockname()[1]
base = f'http://127.0.0.1:{port}'
env = dict(os.environ,
    MUSIC_DATABASE_URL=args.database_url,
    MUSIC_CORE_TOKEN=token,
    MUSIC_ALLOWED_ROOTS=json.dumps([str(music)]),
    MUSIC_CONTROLLER_DIR=str(args.controller_dir),
    MUSIC_TRANSCODE_CACHE_DIR=str(run / 'transcodes'),
    MUSIC_ARTWORK_CACHE_DIR=str(run / 'artwork'),
    MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0',
    MUSIC_ARTWORK_PRECACHE='false')
log = (run / 'server.log').open('w')
results = {'run_directory': str(run), 'checks': []}
def request(path, method='GET', value=None, headers=None):
    h = {'Authorization': f'Bearer {token}', **(headers or {})}
    body = None if value is None else json.dumps(value).encode()
    if body is not None:
        h['Content-Type'] = 'application/json'
    req = urllib.request.Request(base + path, data=body, headers=h, method=method)
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            raw = r.read()
            return r.status, json.loads(raw) if 'application/json' in r.headers.get('Content-Type', '') else raw
    except urllib.error.HTTPError as e:
        raise AssertionError(f'{method} {path.split("?")[0]} -> {e.code}: {e.read().decode()}') from None

def check(name):
    results['checks'].append(name)
    print('PASS', name, flush=True)

def start():
    p = subprocess.Popen([str(args.binary), '-standalone', '-listen', f'127.0.0.1:{port}'], cwd=run, env=env, stdout=log, stderr=log)
    try:
        for _ in range(100):
            if p.poll() is not None:
                raise AssertionError('standalone exited; see owned server.log')
            try:
                status, health = request('/health')
                assert status == 200 and health['python_fallback'] is False
                return p
            except urllib.error.URLError:
                time.sleep(.05)
        raise AssertionError('standalone readiness timeout')
    except BaseException:
        if p.poll() is None:
            p.terminate()
            p.wait(timeout=10)
        raise

def scan(library, wanted='complete'):
    status, job = request(f'/api/libraries/{library}/scans', 'POST', {})
    assert status == 202
    for _ in range(200):
        _, row = request('/api/scans/' + job['id'])
        if row['status'] not in ('queued', 'running'):
            assert row['status'] == wanted, row
            return row
        time.sleep(.05)
    raise AssertionError('scan timeout')

# Loopback fixture implements the Subsonic wire contract, not Music Core mocks.
# Credentials exist only in memory; request bodies and ticket URLs are never logged.
remote_password = secrets.token_urlsafe(24)
remote_calls = []
remote_songs = [{'id':'synthetic-remote-track', 'title':'Synthetic remote track',
    'artist':'Synthetic artist', 'album':'Synthetic remote album', 'albumId':'synthetic-album',
    'suffix':'flac', 'contentType':'audio/flac', 'duration':1, 'size':original.stat().st_size,
    'samplingRate':48000, 'channelCount':2, 'bitDepth':16, 'bitRate':400}]
class Provider(http.server.BaseHTTPRequestHandler):
    def log_message(self, *unused):
        pass

    def do_POST(self):
        form = urllib.parse.parse_qs(self.rfile.read(int(self.headers['Content-Length'])).decode())
        method = self.path.rsplit('/', 1)[-1]
        if (form.get('u') != ['synthetic-user'] or
            form.get('t') != [hashlib.md5((remote_password + form.get('s', [''])[0]).encode()).hexdigest()]):
            self.send_error(403)
            return
        remote_calls.append(method)
        if method == 'stream.view':
            assert form.get('id') == ['synthetic-remote-track']
            data = original.read_bytes()
            bounds = self.headers.get('Range')
            if bounds:
                assert bounds == 'bytes=0-31'
                self.send_response(206)
                self.send_header('Content-Range', f'bytes 0-31/{len(data)}')
                data = data[:32]
            else:
                self.send_response(200)
            self.send_header('Content-Type', 'audio/flac')
            self.send_header('Content-Length', str(len(data)))
            self.send_header('Accept-Ranges', 'bytes')
            self.end_headers()
            self.wfile.write(data)
            return
        response = {'status':'ok', 'version':'1.16.1'}
        if method == 'search3.view':
            offset = int(form.get('songOffset', ['0'])[0])
            count = int(form.get('songCount', ['1'])[0])
            response['searchResult3'] = {'song':remote_songs[offset:offset+count]}
        elif method != 'ping.view':
            self.send_error(404)
            return
        data = json.dumps({'subsonic-response':response}).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(data)))
        self.end_headers()
        self.wfile.write(data)

provider = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Provider)
provider_thread = threading.Thread(target=provider.serve_forever, daemon=True)
provider_thread.start()

p = None
try:
    p = start()
    check('real CLI standalone readiness without Python')
    assert request('/')[0] == 200
    check('built Controller HTML served')
    status, library = request('/api/libraries', 'POST', {'name':'Synthetic VM integration', 'path':str(music)})
    assert status == 201, library
    results['library_id'] = library['id']
    check('library registration')
    row = scan(library['id'])
    results['first_scan'] = row
    check('local metadata and scan database publication')
    status, tracks = request('/api/catalog/query', 'POST', {'library_ids':[library['id']]})
    results['tracks_shape'] = tracks
    check('actual tracks HTTP query')
    assert tracks['total'] == 1, tracks
    asset = tracks['items'][0]
    asset_id = asset['id']
    status, ticket = request(f'/api/assets/{asset_id}/playback-ticket', 'POST', {})
    status, media = request(ticket['url'])
    assert hashlib.sha256(media).digest() == hashlib.sha256(original.read_bytes()).digest()
    assert request(ticket['url'], headers={'Range':'bytes=0-31'}) == (206, original.read_bytes()[:32])
    check('playback ticket original bytes and Range')
    _, preference = request(f'/api/assets/{asset_id}/preferences', 'PATCH', {'expected_version':0,'rating':4.5,'favorite':True})
    assert preference['rating'] == 4.5
    check('track preference write')
    (music / 'track.flac').rename(music / 'renamed.flac')
    moved = scan(library['id'])
    assert moved['progress']['moved'] == 1, moved
    _, tracks = request('/api/catalog/query', 'POST', {'library_ids':[library['id']]})
    assert tracks['items'][0]['id'] == asset_id
    assert request(f'/api/assets/{asset_id}/preferences')[1]['rating'] == 4.5
    check('local move preserves track ID and preference')
    release_id = tracks['items'][0]['release_id']
    _, album_preference = request(f'/api/browse/albums/{release_id}/preferences','PATCH',{'expected_version':0,'rating':3.5})
    assert album_preference['rating'] == 3.5
    check('album preference under library publication lock')
    (music / 'renamed.flac').rename(run / 'parked.flac')
    (music / 'invalid.mp3').write_bytes(b'not an audio stream')
    partial = scan(library['id'], 'partial')
    assert partial['progress']['missing'] == 0
    check('partial scan defers missing classification')
    (music / 'invalid.mp3').unlink()
    shutil.copyfile(args.corpus / 'covered.flac', music / 'other.flac')
    missing = scan(library['id'])
    assert missing['progress']['missing'] == 1
    check('complete nonempty scan marks absent track missing')
    (run / 'parked.flac').rename(music / 'renamed.flac')
    scan(library['id'])
    _, restored = request('/api/catalog/query','POST',{'asset_ids':[asset_id]})
    assert restored['items'][0]['available'] is True
    assert request(f'/api/assets/{asset_id}/preferences')[1]['rating'] == 4.5
    check('returning original restores availability and preference')
    status, remote = request('/api/sources/navidrome', 'POST', {
        'name':'Synthetic remote provider', 'url':f'http://127.0.0.1:{provider.server_port}',
        'username':'synthetic-user', 'password':remote_password, 'allow_http':True})
    assert status == 201, remote
    remote_id = remote['id']
    for _ in range(200):
        _, remote_job = request('/api/scans/' + remote['job']['id'])
        if remote_job['status'] not in ('queued', 'running'):
            assert remote_job['status'] == 'complete', remote_job
            break
        time.sleep(.05)
    else:
        raise AssertionError('remote registration scan timeout')
    _, remote_catalog = request('/api/catalog/query', 'POST', {'library_ids':[remote_id]})
    assert remote_catalog['total'] == 1, remote_catalog
    remote_asset = remote_catalog['items'][0]['id']
    check('remote registration automatic scan publishes catalog')
    _, remote_ticket = request(f'/api/assets/{remote_asset}/playback-ticket', 'POST', {})
    assert request(remote_ticket['url'])[1] == original.read_bytes()
    assert request(remote_ticket['url'], headers={'Range':'bytes=0-31'}) == (206, original.read_bytes()[:32])
    check('remote playback ticket authenticated provider stream and Range')
    _, remote_preference = request(f'/api/assets/{remote_asset}/preferences', 'PATCH', {
        'expected_version':0,'rating':5,'favorite':True})
    assert remote_preference['rating'] == 5
    scan(remote_id)
    _, remote_catalog = request('/api/catalog/query', 'POST', {'library_ids':[remote_id]})
    assert remote_catalog['items'][0]['id'] == remote_asset
    assert request(f'/api/assets/{remote_asset}/preferences')[1]['rating'] == 5
    check('remote rescan preserves asset and preference')
    saved_remote_song = remote_songs[0]
    remote_songs.clear()
    gone = scan(remote_id)
    assert gone['progress']['missing'] == 1, gone
    check('remote complete empty snapshot marks absent asset missing')
    remote_songs.append(saved_remote_song)
    scan(remote_id)
    _, returned_remote = request('/api/catalog/query', 'POST', {'asset_ids':[remote_asset]})
    assert returned_remote['items'][0]['available'] is True
    assert request(f'/api/assets/{remote_asset}/preferences')[1]['rating'] == 5
    check('remote returning snapshot restores asset and preference')
    assert remote_calls.count('stream.view') == 2
    session_id = str(uuid.uuid4())
    _, session = request('/api/playback/sessions','POST',{'id':session_id,'name':'Synthetic VM playback ' + session_id})
    _, queued = request(f'/api/playback/sessions/{session_id}/commands','POST',{'command_id':str(uuid.uuid4()),'expected_version':session['version'],'action':'replace','source':{'asset_ids':[asset_id,remote_asset]},'play_when_ready':False})
    check('shared playback session and queue')
    p.terminate()
    p.wait(timeout=10)
    p = start()
    assert request('/api/libraries')[0] == 200
    assert request(f'/api/playback/sessions/{session_id}')[0] == 200
    assert request(f'/api/assets/{remote_asset}/preferences')[1]['rating'] == 5
    assert request('/api/sources')[0] == 200
    check('CLI shutdown and restart retains local and remote state')
except Exception as e:
    results['error'] = str(e)
    raise
finally:
    if p is not None and p.poll() is None:
        p.terminate()
        p.wait(timeout=10)
    provider.shutdown()
    provider.server_close()
    provider_thread.join(timeout=5)
    log.close()
    results['provider_calls'] = remote_calls
    (run / 'result.json').write_text(json.dumps(results, ensure_ascii=False, indent=2))
    print('Evidence:', run / 'result.json', flush=True)
