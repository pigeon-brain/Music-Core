"""Cold backup/restore and restart verification using actual Go and PostgreSQL.

Creates only new musiccore_go_probe_restore_* databases, uses synthetic music,
and never restores into the supplied management database. No production config,
auth files or source music are read. Dumps/temporary DBs are removed only after
successful verification; failure evidence is retained for diagnosis.
With --source-binary, restore a historical Go backup before upgrading, then
reopen an independent copy of that same backup with the historical binary.
"""
import argparse
import base64
import hashlib
import json
import os
import secrets
import shutil
import socket
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path
import psycopg
from psycopg import sql

ROOT=Path(__file__).resolve().parents[2]
parser=argparse.ArgumentParser()
parser.add_argument('--binary',type=Path,required=True)
parser.add_argument('--source-binary',type=Path,help='Optional historical Go binary used to create and reopen the source backup')
parser.add_argument('--database-url',required=True,help='Existing disposable management DB; never a restore target')
parser.add_argument('--postgres-bin',type=Path,required=True)
parser.add_argument('--controller-dir',type=Path,required=True)
parser.add_argument('--corpus',type=Path,required=True)
parser.add_argument('--evidence-dir',type=Path,required=True)
args=parser.parse_args()
url=urllib.parse.urlsplit(args.database_url)
if url.scheme!='postgresql' or not url.path.lstrip('/').startswith('musiccore_go_probe_') or url.password:
    parser.error('Only a password-free, explicitly selected disposable management DB is allowed.')
params=dict(urllib.parse.parse_qsl(url.query))
if 'options' in params:parser.error('An unmodified disposable database connection is required.')
run=args.evidence_dir.resolve();run.mkdir(parents=True,mode=0o700,exist_ok=False)
binary=args.binary.resolve();pgbin=args.postgres_bin.resolve();music=run/'music';music.mkdir()
source_binary = args.source_binary.resolve() if args.source_binary else binary
target_revision = json.loads((ROOT/'server-go/schema/upgrade_manifest.json').read_text())['head']
original=args.corpus.resolve()/'tagged.flac';shutil.copyfile(original,music/'track.flac')
original_hash=hashlib.sha256(original.read_bytes()).hexdigest()
owner=secrets.token_urlsafe(32)
with socket.socket() as sock:sock.bind(('127.0.0.1',0));port=sock.getsockname()[1]
base=f'http://127.0.0.1:{port}'
cleanenv={k:v for k,v in os.environ.items() if not k.startswith(('MUSIC_','NAVIDROME_')) and k not in ('PGPASSWORD','PGPASSFILE','PGSERVICE','PGSERVICEFILE')}
# Optional existing developer FFmpeg binary is inherited; all data/config is owned here.
if 'MUSIC_TRANSCODE_BINARY' in os.environ:cleanenv['MUSIC_TRANSCODE_BINARY']=os.environ['MUSIC_TRANSCODE_BINARY']
checks=[];result={'checks':checks};databases=[];process=None;log=None;success=False
backup=run/'synthetic.dump';corrupt=run/'synthetic-truncated.dump'
def check(name):checks.append(name);print('PASS',name,flush=True)
def dsn(name):return urllib.parse.urlunsplit(url._replace(path='/'+name))
def command(argv,env=cleanenv,wanted=True):
    p=subprocess.run(argv,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=60)
    assert (p.returncode==0)==wanted,'owned subprocess failed; captured diagnostics are not exposed'
    return p
def request(path,method='GET',value=None,token=owner,wanted=200):
    headers={'Authorization':'Bearer '+token}
    body=None if value is None else json.dumps(value).encode()
    if body is not None:headers['Content-Type']='application/json'
    req=urllib.request.Request(base+path,data=body,headers=headers,method=method)
    try:
        with urllib.request.urlopen(req,timeout=15) as r:status=r.status;raw=r.read();kind=r.headers.get('Content-Type','')
    except urllib.error.HTTPError as e:status=e.code;raw=e.read();kind=e.headers.get('Content-Type','')
    assert status==wanted,(method,path.split('?')[0],status,wanted)
    return json.loads(raw) if 'application/json' in kind else raw
def stop():
    global process,log
    if process is not None and process.poll() is None:process.terminate();process.wait(timeout=10)
    process=None
    if log is not None:log.close();log=None
def start(name,label,server_binary=binary):
    global process,log
    env=dict(cleanenv,MUSIC_DATABASE_URL=dsn(name),MUSIC_CORE_TOKEN=owner,
        MUSIC_ALLOWED_ROOTS=json.dumps([str(music)]),MUSIC_CONTROLLER_DIR=str(args.controller_dir.resolve()),
        MUSIC_TRANSCODE_CACHE_DIR=str(run/(label+'-transcodes')),MUSIC_ARTWORK_CACHE_DIR=str(run/(label+'-artwork')),
        MUSIC_SCAN_ON_STARTUP='false',MUSIC_SCAN_INTERVAL_SECONDS='0',MUSIC_ARTWORK_PRECACHE='false')
    log=(run/(label+'-server.log')).open('wb')
    process=subprocess.Popen([str(server_binary),'-standalone','-listen',f'127.0.0.1:{port}'],cwd=run,env=env,stdout=log,stderr=log)
    for _ in range(100):
        assert process.poll() is None,'owned Go server exited'
        try:
            health=request('/health')
            assert health['python_fallback'] is False
            return
        except urllib.error.URLError:time.sleep(.05)
    raise AssertionError('owned Go readiness timeout')
def snapshot(name):
    with psycopg.connect(dsn(name)) as c:
        c.execute('SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY')
        tables=[r[0] for r in c.execute("SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relkind='r' ORDER BY relname")]
        return {table:[r[0] for r in c.execute(sql.SQL('SELECT row_to_json(r) FROM {} r ORDER BY row_to_json(r)::text').format(sql.Identifier('public',table)))] for table in tables}
def digest(value):return hashlib.sha256(json.dumps(value,ensure_ascii=False,sort_keys=True,separators=(',',':')).encode()).hexdigest()

def maintenance(server_binary, name, operation, wanted=True):
    env = dict(cleanenv, MUSIC_DATABASE_URL=dsn(name), MUSIC_CORE_TOKEN='')
    result = command([str(server_binary), operation], env, wanted=wanted)
    return json.loads(result.stdout) if wanted else None

def restore(name, archive, wanted=True):
    return command([str(pgbin/'pg_restore'), '--no-password', '--single-transaction',
                    '--exit-on-error', '--no-owner', '--no-acl', '--dbname', dsn(name), str(archive)],
                   wanted=wanted)

try:
    with psycopg.connect(args.database_url,autocommit=True) as manager:
        labels = ('source', 'restored', 'failed', 'rollback') if args.source_binary else ('source', 'restored', 'failed')
        for label in labels:
            name='musiccore_go_probe_restore_'+label+'_'+uuid.uuid4().hex
            manager.execute(sql.SQL('CREATE DATABASE {} TEMPLATE template0').format(sql.Identifier(name)))
            databases.append(name)
    source,restored,failed=databases[:3]
    command([str(source_binary),'-initialize-database'],dict(cleanenv,MUSIC_DATABASE_URL=dsn(source),MUSIC_CORE_TOKEN=''))
    source_plan = maintenance(source_binary, source, '-database-plan')
    assert source_plan['pending_revisions'] == []
    source_revision = source_plan['current_revision']
    result.update(source_revision=source_revision, target_revision=target_revision)
    if args.source_binary:
        assert source_revision != target_revision, 'historical mode requires an older schema'
    start(source,'source',source_binary)
    library=request('/api/libraries','POST',{'name':'Synthetic restore','path':str(music)},wanted=201)
    job=request('/api/libraries/'+library['id']+'/scans','POST',{},wanted=202)
    for _ in range(200):
        row=request('/api/scans/'+job['id'])
        if row['status'] not in ('queued','running'):assert row['status']=='complete';break
        time.sleep(.05)
    else:raise AssertionError('restore fixture scan timeout')
    catalog=request('/api/catalog/query','POST',{'library_ids':[library['id']]});assert catalog['total']==1
    asset=catalog['items'][0];aid=asset['id']
    track_pref=request('/api/assets/'+aid+'/preferences','PATCH',{'expected_version':0,'rating':4.5,'favorite':True})
    album_pref=request('/api/browse/albums/'+asset['release_id']+'/preferences','PATCH',{'expected_version':0,'rating':3.5})
    oldcredits=request('/api/assets/'+aid+'/artists')
    credits=request('/api/assets/'+aid+'/artists','PUT',{'expected_version':oldcredits['version'],'credits':[{'name':'Synthetic Manual & Credit','role':'primary'}]})
    rules_path='/api/libraries/'+library['id']+'/artist-rules'
    stored_rules = {'literal_names': [], 'version': 0}
    if source_revision == target_revision:
        rules={'literal_names':['Synthetic Manual & Credit'],'expected_version':0}
        proposed_rules=request(rules_path+'/preview','POST',rules)
        stored_rules=request(rules_path,'PUT',dict(rules,preview_revision=proposed_rules['preview_revision']))
    draft_id=str(uuid.uuid4());draft={'user_id':'owner','operation_id':str(uuid.uuid4()),'expected_version':0,'name':'Synthetic duplicate restore','entries':[aid,aid]}
    draft_path='/api/offline/playlists/'+draft_id+'/commit';saved=request(draft_path,'POST',draft)
    session_id=str(uuid.uuid4());session=request('/api/playback/sessions','POST',{'id':session_id,'name':'Synthetic restore queue'},wanted=201)
    session_path='/api/playback/sessions/'+session_id
    queued=request(session_path+'/commands','POST',{'command_id':str(uuid.uuid4()),'expected_version':session['version'],'action':'replace','source':{'asset_ids':[aid,aid]},'play_when_ready':False})['session']
    queued = request(session_path+'/commands', 'POST', {'command_id': str(uuid.uuid4()),
        'expected_version': queued['version'], 'action': 'seek', 'position': 1.25})['session']
    assert queued['desired_position'] == 1.25 and queued['desired_state'] == 'paused'
    event = {'event_id': str(uuid.uuid4()), 'asset_id': aid, 'source': 'synthetic-backup-probe',
             'session_id': session_id, 'played_at': '2020-02-03T00:04:05Z', 'listened_seconds': 1.5}
    request('/api/history', 'POST', event)
    content='Path,Love,Rating,Play Count,Last Played\ntrack.flac,true,3.5,7,2000-01-02T00:00:00Z'
    imported=request('/api/imports/musicbee/preview','POST',{'library_id':library['id'],'content_base64':base64.b64encode(content.encode()).decode()})
    applied=request('/api/imports/'+imported['id']+'/apply','POST',{'revision':imported['revision']})
    reader=request('/api/tokens','POST',{'user_id':'synthetic-reader','library_ids':[library['id']]},wanted=201)
    denied=request('/api/tokens','POST',{'user_id':'synthetic-denied','library_ids':[]},wanted=201)
    revoked=request('/api/tokens','POST',{'user_id':'synthetic-revoked','library_ids':[library['id']]},wanted=201)
    request('/api/tokens/'+revoked['id'],'DELETE')
    ticket=request('/api/assets/'+aid+'/playback-ticket','POST',{})
    assert hashlib.sha256(request(ticket['url'])).hexdigest()==original_hash
    check('source Go API creates scanned media preferences manual credits duplicate queue and import receipts')
    stop();before=snapshot(source)
    assert any(row['event_id'] == event['event_id'] and row['listened_seconds'] == 1.5 for row in before['listen_events'])
    result['source_rows']={k:len(v) for k,v in before.items()};result['source_sha256']=digest(before)
    command([str(pgbin/'pg_dump'),'--no-password','--format=custom','--file',str(backup),dsn(source)])
    result['backup_sha256']=hashlib.sha256(backup.read_bytes()).hexdigest();result['backup_bytes']=backup.stat().st_size
    check('cold custom-format backup made after Go owner shutdown')
    assert snapshot(restored)=={}
    restore(restored, backup)
    after=snapshot(restored);assert after==before
    result['restored_sha256']=digest(after)
    check('restore into a new empty database preserves every row and source table')
    plan = maintenance(binary, restored, '-database-plan')
    assert plan['current_revision'] == source_revision and plan['target_revision'] == target_revision
    assert snapshot(restored) == before
    if args.source_binary:
        assert plan['pending_revisions'] and not plan['applied']
        result['applied_revisions'] = plan['pending_revisions']
        upgraded = maintenance(binary, restored, '-upgrade-database')
        assert upgraded['applied'] and upgraded['pending_revisions'] == plan['pending_revisions']
        upgraded_plan = maintenance(binary, restored, '-database-plan')
        assert upgraded_plan['current_revision'] == target_revision and upgraded_plan['pending_revisions'] == []
        upgraded_rows = snapshot(restored)
        assert all(upgraded_rows[table] == rows for table, rows in before.items() if table != 'alembic_version')
        result['upgraded_sha256'] = digest(upgraded_rows)
        result['upgraded_tables'] = len(upgraded_rows)
        assert maintenance(binary, restored, '-upgrade-database')['pending_revisions'] == []
        assert snapshot(restored) == upgraded_rows
        check('historical schema plan is read-only and repeated upgrade preserves all original rows')
        maintenance(source_binary, restored, '-database-plan', wanted=False)
        assert snapshot(restored) == upgraded_rows
        check('historical binary rejects the upgraded schema without changing rows')
    else:
        # The executable's plan checks the complete embedded schema signature.
        assert plan['pending_revisions'] == []
        check('restored database passes actual Go structural plan without migrations')
    start(restored,'restored')
    assert request('/')[0:15].lower().find(b'<!doctype')>=0
    assert request('/api/catalog/query','POST',{'library_ids':[library['id']]})['items'][0]['id']==aid
    assert request('/api/assets/'+aid+'/preferences')==track_pref
    assert request('/api/browse/albums/'+asset['release_id']+'/preferences')==album_pref
    assert request('/api/assets/'+aid+'/artists')==credits
    assert request(rules_path)=={k:v for k,v in stored_rules.items() if k!='changed'}
    assert request('/api/playlists/'+draft_id)==saved
    assert request(draft_path,'POST',draft)==saved
    assert request('/api/imports/'+imported['id']+'/apply','POST',{'revision':imported['revision']})==applied
    check('restored Go and built Controller retain identity preferences credits duplicate playlist and immutable receipts')
    queue=request(session_path)
    for k in ('queue','current_entry_id','queue_version','desired_state','desired_position'):
        assert queue[k]==queued[k],k
    request('/api/history', 'POST', event)
    assert snapshot(restored)['listen_events'] == before['listen_events']
    check('restored queue retains duplicate entry identities and paused position, and history replay is idempotent')
    assert request('/api/catalog/query','POST',{},token=reader['token'])['total']==1
    assert request('/api/catalog/query','POST',{},token=denied['token'])['total']==0
    request('/api/catalog/query','POST',{},token=revoked['token'],wanted=401)
    request('/api/tokens','POST',{'user_id':'unauthorized','library_ids':[]},token=reader['token'],wanted=403)
    check('restored scopes revocation and administrator boundary remain enforced')
    assert hashlib.sha256(request(ticket['url'])).hexdigest()==original_hash
    assert (music/'track.flac').read_bytes()==original.read_bytes()
    check('restored media ticket and actual original audio bytes remain usable without editing music')
    if args.source_binary:
        changed = request('/api/assets/'+aid+'/preferences', 'PATCH', {'expected_version': track_pref['version'], 'rating': 2.0})
        assert changed['rating'] == 2.0
        stop()
        rollback = databases[3]
        restore(rollback, backup)
        assert snapshot(rollback) == before
        assert maintenance(source_binary, rollback, '-database-plan')['current_revision'] == source_revision
        start(rollback, 'rollback', source_binary)
        assert request('/api/assets/'+aid+'/preferences') == track_pref
        assert request('/api/assets/'+aid+'/artists') == credits
        assert request(session_path)['queue'] == queued['queue']
        assert hashlib.sha256(request(ticket['url'])).hexdigest() == original_hash
        assert snapshot(rollback)['listen_events'] == before['listen_events']
        check('historical binary reopens a separate copy of the original backup after new-version writes')
    stop();corrupt.write_bytes(backup.read_bytes()[:backup.stat().st_size//2])
    restore(failed, corrupt, wanted=False)
    assert snapshot(failed)=={}
    check('truncated archive fails atomically and leaves the new destination empty')
    success=True
except BaseException as e:
    result['error']=type(e).__name__
    raise
finally:
    stop()
    if success:
        with psycopg.connect(args.database_url,autocommit=True) as manager:
            for name in reversed(databases):
                assert name.startswith('musiccore_go_probe_restore_')
                manager.execute(sql.SQL('DROP DATABASE {}').format(sql.Identifier(name)))
        backup.unlink();corrupt.unlink()
        check('only newly owned databases and verified temporary archives removed')
    result['temporary_databases_removed']=success
    (run/'result.json').write_text(json.dumps(result,ensure_ascii=False,indent=2))
    print('Evidence:',run/'result.json',flush=True)
