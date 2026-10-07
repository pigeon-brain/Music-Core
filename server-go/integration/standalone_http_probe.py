import argparse
import base64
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
parser.add_argument('--hold-ui-seconds', type=int, default=0, help='Keep the synthetic loopback fixture available for a manual Controller check, at most 600 seconds')
args = parser.parse_args()
if not 0 <= args.hold_ui_seconds <= 600:
    parser.error('UI hold must be between 0 and 600 seconds.')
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
token = 'synthetic-browser-probe-no-production' if args.hold_ui_seconds else secrets.token_urlsafe(32)
with socket.socket() as sock:
    sock.bind(('127.0.0.1', 0))
    port = sock.getsockname()[1]
base = f'http://127.0.0.1:{port}'
trusted_file = run / 'trusted-access.json'
trusted_file.write_text(json.dumps({'local_origins':[base]}))
env = dict(os.environ,
    MUSIC_DATABASE_URL=args.database_url,
    MUSIC_CORE_TOKEN=token,
    MUSIC_ALLOWED_ROOTS=json.dumps([str(music)]),
    MUSIC_CONTROLLER_DIR=str(args.controller_dir),
    MUSIC_TRUSTED_ACCESS_FILE=str(trusted_file),
    MUSIC_TRANSCODE_CACHE_DIR=str(run / 'transcodes'),
    MUSIC_ARTWORK_CACHE_DIR=str(run / 'artwork'),
    MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0',
    MUSIC_ARTWORK_PRECACHE='true')
log = (run / 'server.log').open('w')
results = {'run_directory': str(run), 'checks': []}
def request(path, method='GET', value=None, headers=None, expected_status=None):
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
        raw = e.read()
        if expected_status is not None:
            assert e.code == expected_status, (path.split('?')[0], e.code, expected_status)
            return e.code, json.loads(raw)
        raise AssertionError(f'{method} {path.split("?")[0]} -> {e.code}: {raw.decode()}') from None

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
remote_playlist = {'id':'synthetic-playlist', 'name':'합성 <원격> 🎵 \u2028',
    'songCount':3, 'entry':[{'id':'synthetic-remote-track','title':'Synthetic remote track'},
        {'id':'unknown-synthetic-track','title':'Unmatched'},
        {'id':'synthetic-remote-track','title':'Duplicate'}]}
playlist_failed = False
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
        elif method == 'getPlaylists.view':
            response['playlists'] = {'playlist':[{'id':remote_playlist['id'],
                'name':remote_playlist['name'], 'songCount':remote_playlist['songCount'],
                'owner':'synthetic-user', 'readonly':False}]}
        elif method == 'getPlaylist.view':
            assert form.get('id') == [remote_playlist['id']]
            if playlist_failed:
                self.send_error(503)
                return
            response['playlist'] = remote_playlist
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
env.update(NAVIDROME_URL=f'http://127.0.0.1:{provider.server_port}',
    NAVIDROME_USER='synthetic-user', NAVIDROME_PASSWORD=remote_password,
    NAVIDROME_MUSIC_ROOT='/synthetic-legacy-music')

p = None
try:
    p = start()
    check('real CLI standalone readiness without Python')
    assert request('/')[0] == 200
    check('built Controller HTML served')
    no_token = {'Authorization':''}
    status, local_status = request('/api/status',headers=no_token)
    assert status==200 and local_status['auth_mode']=='local' and local_status['admin'] is True
    assert request('/api/status',headers={**no_token,'Origin':'https://evil.invalid'},expected_status=403)[0]==403
    assert request('/api/status',headers={**no_token,'Host':'evil.invalid'},expected_status=401)[0]==401
    assert request('/api/status',headers={**no_token,'X-Forwarded-For':'100.90.80.70','Tailscale-User-Login':'synthetic-invalid'},expected_status=401)[0]==401
    assert request('/api/catalog/query','POST',{},headers=no_token,expected_status=403)[0]==403
    assert request('/api/catalog/query','POST',{},headers={**no_token,'X-Music-Core-Request':'controller'})[0]==200
    check('native CLI configured local auth origin write marker and spoof rejection')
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
    credentials = {'source_id':remote_id, 'configured':True}
    _, listed = request('/api/source-playlists/list', 'POST', credentials)
    assert listed[0]['id'] == 'synthetic-playlist' and listed[0]['song_count'] == 3
    selection = {**credentials,'external_id':'synthetic-playlist'}
    _, preview = request('/api/source-playlists/preview', 'POST', selection)
    canonical = [remote_id, 'synthetic-playlist', 'synthetic-user', remote_playlist['name'],
        [[row['external_id'],row['asset_id'],row['status']] for row in preview['rows']]]
    expected_revision = hashlib.sha256(json.dumps(canonical,ensure_ascii=False,sort_keys=True,
        separators=(',',':')).encode()).hexdigest()
    assert preview['revision'] == expected_revision and preview['missing'] == 1
    assert preview['matched'] == 2
    check('source playlist list and exact Python Unicode preview revision')
    playlist_id, operation_id = str(uuid.uuid4()), str(uuid.uuid4())
    copy = {**selection,'preview_revision':preview['revision'],'skip_unmatched':False,
        'playlist_id':playlist_id,'operation_id':operation_id,'expected_version':0,
        'name':'Synthetic Core playlist'}
    request('/api/source-playlists/copy', 'POST', copy, expected_status=422)
    request('/api/playlists/' + playlist_id, expected_status=404)
    copy['skip_unmatched'] = True
    _, saved = request('/api/source-playlists/copy', 'POST', copy)
    assert saved['entries'] == [remote_asset,remote_asset] and saved['version'] == 1
    same_receipt = {'user_id':'owner','operation_id':operation_id,'expected_version':0,
        'name':copy['name'],'entries':saved['entries'],'origin':{'source_id':remote_id,
        'external_id':selection['external_id'],'preview_revision':preview['revision'],'skip_unmatched':True}}
    assert request('/api/offline/playlists/' + playlist_id + '/commit', 'POST', same_receipt)[1] == saved
    calls_before = remote_calls.count('getPlaylist.view')
    playlist_failed = True
    assert request('/api/source-playlists/copy', 'POST', copy)[1] == saved
    assert remote_calls.count('getPlaylist.view') == calls_before
    request('/api/source-playlists/copy', 'POST', {**copy,'name':'Changed receipt'}, expected_status=409)
    playlist_failed = False
    check('source copy missing gate duplicates and immutable receipt replay without remote IO')
    link_body = {**selection,'preview_revision':preview['revision'],'expected_version':1,'skip_unmatched':True}
    link_path = '/api/source-playlists/links/' + playlist_id
    _, link = request(link_path, 'POST', link_body)
    assert link['auto_enabled'] and link['status'] == 'current'
    remote_playlist['entry'] = [remote_playlist['entry'][0]] * 3
    remote_playlist['songCount'] = 3
    _, refreshed = request(link_path + '/refresh', 'POST', {})
    assert refreshed['status'] == 'current' and refreshed['synced_version'] == 2
    assert request('/api/playlists/' + playlist_id)[1]['entries'] == [remote_asset]*3
    request('/api/playlists/' + playlist_id, 'PUT', {'name':'Synthetic local edit',
        'kind':'STATIC','entries':[remote_asset],'expected_version':2})
    assert request(link_path + '/refresh', 'POST', {})[1]['status'] == 'conflict'
    assert request('/api/playlists/' + playlist_id)[1]['entries'] == [remote_asset]
    assert request(link_path, 'PUT', {'auto_enabled':False})[1]['auto_enabled'] is False
    assert request(link_path, 'DELETE')[1]['unlinked'] is True
    assert request('/api/playlists/' + playlist_id)[0] == 200
    check('linked refresh CAS local edit conflict switch and detach preserve target')
    remote_playlist['entry'] = [{'id':'synthetic-remote-track','title':'Synthetic remote track'}]
    remote_playlist['songCount'] = 1
    personal = {'source_id':remote_id,'configured':False,'username':'synthetic-user','password':remote_password,
        'external_id':'synthetic-playlist'}
    _, personal_preview = request('/api/source-playlists/preview', 'POST', personal)
    personal_id = str(uuid.uuid4())
    personal_copy = {**personal,'preview_revision':personal_preview['revision'],'skip_unmatched':False,
        'playlist_id':personal_id,'operation_id':str(uuid.uuid4()),'expected_version':0,
        'name':'Synthetic personal source playlist'}
    _, personal_saved = request('/api/source-playlists/copy', 'POST', personal_copy)
    personal_link_path = '/api/source-playlists/links/' + personal_id
    _, linked = request(personal_link_path, 'POST', {**personal,
        'preview_revision':personal_preview['revision'],'skip_unmatched':False,'expected_version':1})
    assert 'password' not in linked and 'credential' not in linked
    assert request(personal_link_path + '/refresh','POST',{})[1]['status'] == 'current'
    remote_playlist['entry'] = [{'id':'unmapped-synthetic-track','title':'Unmapped'}]
    assert request(personal_link_path + '/refresh','POST',{})[1]['status'] == 'missing'
    assert request('/api/playlists/' + personal_id)[1] == personal_saved
    playlist_failed = True
    failed = request(personal_link_path + '/refresh','POST',{})[1]
    assert failed['status'] == 'source_error' and failed['error'] == 'HTTPException'
    playlist_failed = False
    remote_playlist['entry'] = [{'id':'synthetic-remote-track','title':'Synthetic remote track'}]
    assert request(personal_link_path + '/refresh','POST',{})[1]['status'] == 'current'
    request('/api/sources/' + remote_id, 'PUT', {'name':'Synthetic remote provider','enabled':False})
    assert request(personal_link_path + '/refresh','POST',{})[1]['status'] == 'source_offline'
    request('/api/sources/' + remote_id, 'PUT', {'name':'Synthetic remote provider','enabled':True})
    assert request(personal_link_path + '/refresh','POST',{})[1]['status'] == 'current'
    check('personal credential encrypted link missing provider failure and offline recovery')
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
    draft_id = str(uuid.uuid4())
    draft_path = '/api/offline/playlists/' + draft_id + '/commit'
    draft = {'user_id':'owner','operation_id':str(uuid.uuid4()),'expected_version':0,
        'name':'Synthetic durable draft','entries':[asset_id,remote_asset,asset_id]}
    _, saved_draft = request(draft_path, 'POST', draft)
    assert saved_draft['entries'] == draft['entries'] and saved_draft['version'] == 1
    assert request(draft_path, 'POST', draft)[1] == saved_draft
    request(draft_path, 'POST', {**draft,'name':'Changed immutable operation'}, expected_status=409)
    request(draft_path, 'POST', {**draft,'user_id':'other-user'}, expected_status=403)
    _, edited_draft = request(draft_path, 'POST', {**draft,'operation_id':str(uuid.uuid4()),
        'expected_version':1,'entries':[remote_asset]})
    assert edited_draft['version'] == 2
    assert request(draft_path, 'POST', draft)[1] == saved_draft
    assert request('/api/playlists/' + draft_id)[1] == edited_draft
    request(draft_path, 'POST', {**draft,'operation_id':str(uuid.uuid4()),'expected_version':1}, expected_status=409)
    check('offline static draft atomic receipt replay and account CAS conflicts')
    smart_id = str(uuid.uuid4())
    smart_draft = {'user_id':'owner','operation_id':str(uuid.uuid4()),'expected_version':0,
        'name':'Synthetic smart draft','kind':'SMART',
        'rule':{'kind':'condition','field':'title','op':'contains','value':'Synthetic'}}
    _, saved_smart = request('/api/offline/playlists/' + smart_id + '/commit','POST',smart_draft)
    assert saved_smart['limit'] == 500 and saved_smart['sort_by'] == 'title' and saved_smart['entries'] == []
    assert request('/api/playlists/' + smart_id + '/items')[1]['total'] > 0
    check('offline smart draft defaults and actual catalog rule evaluation')
    document = {'content_base64':base64.b64encode(b'#EXTM3U\n#PLAYLIST:Synthetic M3U\nrenamed.flac\nrenamed.flac').decode(),
        'relative_library_id':library['id']}
    _, file_preview = request('/api/playlist-files/preview','POST',document)
    assert file_preview['matched'] == 2 and file_preview['total'] == 2
    file_id = str(uuid.uuid4())
    file_import = {'document':document,'preview_revision':file_preview['revision'],
        'playlist_id':file_id,'operation_id':str(uuid.uuid4()),'user_id':'owner',
        'name':'Synthetic M3U imported','choices':[asset_id,asset_id]}
    _, file_saved = request('/api/playlist-files/import','POST',file_import)
    assert file_saved['entries'] == [asset_id,asset_id]
    assert request('/api/playlist-files/import','POST',file_import)[1] == file_saved
    _, file_export = request('/api/playlists/' + file_id + '/export-m3u','POST',{'expected_version':1})
    assert file_export['text'].count('./renamed.flac\r\n') == 2 and file_export['kind'] == 'STATIC'
    check('native CLI M3U catalog preview duplicate import receipt and CRLF export')
    def standard(endpoint, **values):
        query=urllib.parse.urlencode({'apiKey':token,'f':'json','c':'synthetic-cli',**values},doseq=True)
        status,envelope=request('/rest/'+endpoint+'.view?'+query)
        body=envelope['subsonic-response']
        assert status==200 and body['status']=='ok', endpoint
        return body
    assert request('/api/status')[1]['capabilities']['standard_saved_queue'] is True
    standard('ping')
    assert any(row['id']==asset_id for row in standard('search3',musicFolderId=library['id'])['searchResult3']['song'])
    assert len(standard('getPlaylist',id=file_id)['playlist']['entry'])==2
    standard('savePlayQueue',id=[asset_id,remote_asset,asset_id],current=remote_asset,position=41250)
    standard_queue=standard('getPlayQueue')['playQueue']
    assert [row['id'] for row in standard_queue['entry']]==[asset_id,remote_asset,asset_id]
    assert standard_queue['current']==remote_asset and standard_queue['position']==41250
    check('native CLI standard catalog playlist and independent saved queue')
    raw_query=urllib.parse.urlencode({'apiKey':token,'id':asset_id,'format':'raw'})
    assert request('/rest/stream.view?'+raw_query,headers={'Range':'bytes=0-31'}) == (206,original.read_bytes()[:32])
    raw_query=urllib.parse.urlencode({'apiKey':token,'id':remote_asset,'format':'raw'})
    assert request('/rest/stream.view?'+raw_query,headers={'Range':'bytes=0-31'}) == (206,original.read_bytes()[:32])
    check('native CLI standard local and remote original Range stream')
    exported_state = 'Path,Love,Rating,Play Count,Last Played\nrenamed.flac,true,3.5,7,2000-01-02T00:00:00Z'
    _, local_import = request('/api/imports/musicbee/preview','POST',{
        'library_id':library['id'],'content_base64':base64.b64encode(exported_state.encode()).decode()})
    assert local_import['summary']['matched']==1
    apply_local = {'revision':local_import['revision']}
    _, local_import_result = request('/api/imports/'+local_import['id']+'/apply','POST',apply_local)
    assert local_import_result['applied']==1 and local_import_result['source_writes']==0
    assert request('/api/imports/'+local_import['id']+'/apply','POST',apply_local)[1]==local_import_result
    check('native CLI MusicBee preview union and immutable apply receipt')
    _, remote_import = request('/api/imports/navidrome/preview','POST',{'library_id':remote_id,'configured':True})
    assert remote_import['summary']['matched']==1
    _, remote_import_result = request('/api/imports/'+remote_import['id']+'/apply','POST',{'revision':remote_import['revision']})
    assert remote_import_result['applied']==1 and remote_import_result['source_writes']==0
    receipt_rows = request('/api/imports/status')[1]['items']
    assert any(row['library_id']==library['id'] and row['service']=='musicbee' for row in receipt_rows)
    assert any(row['library_id']==remote_id and row['service']=='navidrome' for row in receipt_rows)
    check('native CLI remote ID state import and independent completion receipts')
    for _ in range(120):
        warmer = request('/api/scan-settings')[1]['artwork_precache']
        assert warmer['enabled'] is True and warmer['implemented'] is True and warmer['workers']==2
        if not warmer['active'] and warmer['pending_libraries']==0 and warmer['completed']>=1:
            break
        time.sleep(.05)
    else:
        raise AssertionError('committed album precache did not finish')
    check('native CLI committed local cover precache owner reaches idle')
    credit_path = '/api/assets/'+asset_id+'/artists'
    original_credits = request(credit_path)[1]
    manual_input = {'expected_version':original_credits['version'],'credits':[
        {'name':'Synthetic Manual A & Synthetic Manual B','role':'primary'}]}
    manual_credits = request(credit_path,'PUT',manual_input)[1]
    assert manual_credits['manual'] is True
    assert request(credit_path,'PUT',manual_input)[1] == manual_credits
    manual_artist_id = manual_credits['artist_ids'][0]
    split_path = '/api/browse/artists/'+manual_artist_id+'/split'
    split_preview = request(split_path)[1]
    assert split_preview['tracks']==1
    split_input = {'expected_revision':split_preview['revision'],'names':['Synthetic Manual A','Synthetic Manual B']}
    split_result = request(split_path,'POST',split_input)[1]
    assert split_result['tracks']==1 and len(split_result['artists'])==2
    saved_credits = request(credit_path)[1]
    assert saved_credits['artist']==split_input['names']
    assert request('/api/assets/'+asset_id+'/artist-evidence','DELETE',{'expected_version':saved_credits['version']})[1]==saved_credits
    assert request('/api/browse/artists/'+saved_credits['artist_ids'][0]+'/info','POST',{},expected_status=422)[0]==422
    check('native CLI artist manual replay split evidence reset and explicit info gate')
    resolve_path = '/api/browse/artists/'+saved_credits['artist_ids'][0]+'/resolve'
    assert request(resolve_path,'POST',{'release_id':'invalid'},expected_status=422)[0]==422
    assert request(resolve_path+'/apply','POST',{'token':'expired-token-xxxxxxxxxxxxxx'},expected_status=409)[0]==409
    assert request(resolve_path+'/apply','POST',{'token':'expired-token-xxxxxxxxxxxxxx'},headers={'Authorization':'invalid'},expected_status=401)[0]==401
    check('native CLI evidence resolve validation auth and expired preview gate')
    scan(library['id'])
    assert request(credit_path)[1] == saved_credits
    check('native CLI rescan preserves manual artist credits and source audio')
    assert (music/'renamed.flac').read_bytes()==original.read_bytes()
    legacy_prefix='/api/providers/navidrome/'
    legacy_probe=request(legacy_prefix+'probe','POST')[1]
    assert legacy_probe['connected'] is True and legacy_probe['writes_performed'] is False
    assert request(legacy_prefix+'playlists')[1][0]['owner']=='navidrome'
    check('native CLI legacy configured provider read-only probe and playlist list')
    remote_songs[0].update(path='/synthetic-legacy-music/renamed.flac',
        starred='2000-01-01',userRating=2.5,playCount=9007199254740993,played='2000-01-01')
    legacy_sync=request(legacy_prefix+'sync','POST',{'library_id':library['id']})[1]
    assert legacy_sync['mapped']==1 and legacy_sync['states_updated']==1 and legacy_sync['navidrome_writes']==0
    legacy_state=request('/api/assets/'+asset_id+'/provenance')[1]['navidrome_user_state']['values']
    assert legacy_state['rating']==2.5 and legacy_state['navidrome_play_count']==9007199254740993
    assert request('/api/assets/'+asset_id+'/preferences')[1]['rating']==4.5
    check('native CLI legacy raw state import preserves native preference and integer precision')
    legacy_list=request(legacy_prefix+'playlists/'+remote_playlist['id']+'/copy','POST')[1]
    assert legacy_list['entries']==[asset_id] and legacy_list['owner']=='core'
    check('native CLI legacy mapped playlist copied into local Core storage')
    p.terminate()
    p.wait(timeout=10)
    p = start()
    assert request('/api/libraries')[0] == 200
    assert request(f'/api/playback/sessions/{session_id}')[0] == 200
    assert request(f'/api/assets/{remote_asset}/preferences')[1]['rating'] == 5
    assert request('/api/sources')[0] == 200
    _, persistent_links = request('/api/source-playlists/links')
    assert any(row['playlist_id'] == personal_id for row in persistent_links)
    assert request('/api/playlists/' + personal_id)[1]['entries'] == [remote_asset]
    assert request('/api/playlists/' + draft_id)[1] == edited_draft
    assert request('/api/playlists/' + smart_id)[1] == saved_smart
    assert request('/api/playlists/' + file_id)[1] == file_saved
    assert request('/api/playlist-files/import','POST',file_import)[1] == file_saved
    restored_standard_queue=standard('getPlayQueue')['playQueue']
    assert [row['id'] for row in restored_standard_queue['entry']]==[asset_id,remote_asset,asset_id]
    assert restored_standard_queue['position']==41250
    assert request('/api/imports/'+local_import['id']+'/apply','POST',apply_local)[1]==local_import_result
    assert request('/api/imports/'+remote_import['id'])[1]['status']=='applied'
    assert len(request('/api/imports/status')[1]['items'])>=2
    assert request(credit_path)[1] == saved_credits
    assert request('/api/status',headers={'Authorization':''})[1]['auth_mode']=='local'
    assert request('/api/playlists/'+legacy_list['id'])[1]==legacy_list
    assert request('/api/assets/'+asset_id+'/provenance')[1]['navidrome_user_state']['values']==legacy_state
    check('CLI shutdown and restart retains local and remote state')
    if args.hold_ui_seconds:
        print('Synthetic Controller available:', base, flush=True)
        time.sleep(args.hold_ui_seconds)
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
