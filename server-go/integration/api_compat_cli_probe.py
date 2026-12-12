"""Exercise newly ported API contracts in a real Go process and new synthetic DB."""
import argparse
import base64
import hashlib
import json
import os
import secrets
import shutil
import socket
import struct
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
import zlib
from pathlib import Path
import psycopg
from psycopg import sql

p=argparse.ArgumentParser()
for name in ('binary','corpus','evidence-dir'):p.add_argument('--'+name,type=Path,required=True)
p.add_argument('--ffmpeg',type=Path,required=True)
p.add_argument('--controller-dir',type=Path,required=True)
p.add_argument('--database-url',required=True)
a=p.parse_args()
url=urllib.parse.urlsplit(a.database_url)
if url.scheme!='postgresql' or not url.path.lstrip('/').startswith('musiccore_go_probe_') or url.password or 'options' in dict(urllib.parse.parse_qsl(url.query)):
    p.error('An explicitly selected password-free disposable management DB is required.')
run=a.evidence_dir.resolve();run.mkdir(mode=0o700,parents=True,exist_ok=False)
music=run/'music';music.mkdir()
original=a.corpus.resolve()/'tagged.flac';shutil.copyfile(original,music/'track.flac')
def png_chunk(kind,data):return struct.pack('>I',len(data))+kind+data+struct.pack('>I',zlib.crc32(kind+data))
cover=b'\x89PNG\r\n\x1a\n'+png_chunk(b'IHDR',struct.pack('>IIBBBBB',2,2,8,6,0,0,0))+png_chunk(b'IDAT',zlib.compress((b'\x00'+b'\x20\x80\x40\xff'*2)*2))+png_chunk(b'IEND',b'')
(music/'cover.png').write_bytes(cover)
source_hash=hashlib.sha256(original.read_bytes()).hexdigest()
name='musiccore_go_probe_api_'+uuid.uuid4().hex
dsn=urllib.parse.urlunsplit(url._replace(path='/'+name))
owner=secrets.token_urlsafe(32)
with socket.socket() as s:s.bind(('127.0.0.1',0));port=s.getsockname()[1]
base=f'http://127.0.0.1:{port}'
env={k:v for k,v in os.environ.items() if not k.startswith(('MUSIC_','NAVIDROME_')) and k not in ('PGPASSWORD','PGPASSFILE','PGSERVICE','PGSERVICEFILE')}
env.update(MUSIC_DATABASE_URL=dsn,MUSIC_CORE_TOKEN=owner,MUSIC_ALLOWED_ROOTS=json.dumps([str(music)]),
    MUSIC_STATE_DIR=str(run/'state'),
    MUSIC_FFMPEG=str(a.ffmpeg.resolve()),MUSIC_CONTROLLER_DIR=str(a.controller_dir.resolve()),MUSIC_TRANSCODE_CACHE_DIR=str(run/'transcodes'),MUSIC_ARTWORK_CACHE_DIR=str(run/'artwork'),
    MUSIC_SCAN_ON_STARTUP='false',MUSIC_SCAN_INTERVAL_SECONDS='0',MUSIC_ARTWORK_PRECACHE='false')
checks=[];result={'checks':checks};process=None;created=False;success=False
def check(name):checks.append(name);print('PASS',name,flush=True)
def request(path,method='GET',value=None,token=owner,wanted=200):
    headers={'Authorization':'Bearer '+token}
    body=None if value is None else json.dumps(value).encode()
    if body is not None:headers['Content-Type']='application/json'
    req=urllib.request.Request(base+path,headers=headers,data=body,method=method)
    try:
        with urllib.request.urlopen(req,timeout=30) as r:status=r.status;raw=r.read();cache=r.headers.get('Cache-Control');kind=r.headers.get('Content-Type','')
    except urllib.error.HTTPError as e:status=e.code;raw=e.read();cache=e.headers.get('Cache-Control');kind=e.headers.get('Content-Type','')
    assert status==wanted,(method,path.split('?')[0],status,wanted)
    return (json.loads(raw) if 'application/json' in kind else raw),cache
def start(log):
    global process
    process=subprocess.Popen([str(a.binary.resolve()),'-standalone','-listen',f'127.0.0.1:{port}'],cwd=run,env=env,stdout=log,stderr=log)
    for _ in range(100):
        assert process.poll() is None,'owned Go server exited'
        try:
            health,_=request('/health');assert health['python_fallback'] is False;return
        except urllib.error.URLError:time.sleep(.05)
    raise AssertionError('Go startup timed out')
try:
    with psycopg.connect(a.database_url,autocommit=True) as c:
        c.execute(sql.SQL('CREATE DATABASE {} TEMPLATE template0').format(sql.Identifier(name)))
        created=True
    initialized=subprocess.run([str(a.binary.resolve()),'-initialize-database'],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=30)
    assert initialized.returncode==0,'owned DB initialization failed'
    with (run/'server.log').open('wb') as log:
        start(log)
        schema,cache=request('/api/openapi.json')
        assert cache=='no-store' and '/api/libraries/{library_id}/scan' in schema['paths'] and 'components' in schema
        request('/api/openapi.json',token='synthetic-invalid',wanted=401)
        request('/api/openapi.json','POST',{},wanted=405)
        check('native admin schema contains original scan contract and rejects invalid token and method')
        library,_=request('/api/libraries','POST',{'name':'Synthetic compatibility','path':str(music)},wanted=201)
        lib=library['id'];scanpath='/api/libraries/'+lib+'/scan'
        request(scanpath,wanted=405)
        reader,_=request('/api/tokens','POST',{'user_id':'synthetic-reader','library_ids':[lib]},wanted=201)
        request('/api/tokens','POST',{},wanted=422)
        request('/api/tokens','POST',{},token=reader['token'],wanted=403)
        request('/api/tokens','POST',{},token='synthetic-invalid',wanted=401)
        for path,method in [('/api/playlists','POST'),('/api/assets/synthetic/preferences','PATCH'),('/api/assets/synthetic/user-tags','PUT'),('/api/history','POST'),('/api/offline/history','POST')]:
            request(path,method,{},wanted=422)
            request(path,method,{},token='synthetic-invalid',wanted=401)
        request('/api/playlists/synthetic?expected_version=bad','DELETE',wanted=422)
        request('/api/tokens','GET',wanted=405)
        check('native request validation preserves model auth and admin precedence without unported-API errors')
        request('/api/openapi.json',token=reader['token'],wanted=403)
        request(scanpath,'POST',{},token=reader['token'],wanted=403)
        request('/api/libraries/synthetic-missing/scan','POST',{},wanted=404)
        check('native synchronous scan preserves admin and missing-library boundaries')
        report,cache=request(scanpath,'POST',{})
        assert cache=='no-store' and report['status']=='complete' and report['added']==1 and 'id' not in report
        jobs,_=request('/api/scans')
        assert len(jobs)==1 and jobs[0]['library_id']==lib and jobs[0]['status']=='complete' and jobs[0]['progress']==report
        catalog,_=request('/api/catalog/query','POST',{'library_ids':[lib]})
        assert catalog['total']==1
        asset=catalog['items'][0]
        check('native synchronous scan waits for real Linux metadata and durable catalog publication')
        aid=asset['id'];propspath='/api/assets/'+aid+'/properties?album=true&release_id='+asset['release_id']
        props,cache=request(propspath)
        assert cache=='no-store' and props['metadata']==asset['metadata'] and props['total_tracks']==1 and props['album_size_bytes']==(music/'track.flac').stat().st_size
        assert props['tracks']==[{'id':aid,'title':asset['metadata']['title'],'path':'track.flac'}]
        assert props['artwork_candidates']==[{'filename':'cover.png','size_bytes':len(cover)}]
        html,_=request('/');assert b'<!doctype' in html[:32].lower()
        location,_=request('/api/assets/'+aid+'/file-location',token=reader['token'])
        scoped,_=request(propspath,token=reader['token'])
        assert location['root']==location['windows_root']=='' and scoped['path']=='track.flac'
        request('/api/assets/'+aid+'/properties?album=bad',wanted=422)
        check('actual Controller property contract includes technical metadata candidates album totals and scoped paths')
        saved,_=request('/api/assets/'+aid+'/user-tags','PUT',{'expected_version':0,'values':{'classification':['synthetic live']}})
        custom,_=request('/api/assets/'+aid+'/artwork-override','PUT',{'expected_version':props['artwork_state']['version'],'filename':'cover.png'})
        edited,_=request(propspath)
        assert saved['version']==edited['user_tags_version']==1 and edited['metadata']['user.classification']==['synthetic live'] and edited['custom_artwork'] is True
        assert edited['artwork_state']['version']==custom['version'] and hashlib.sha256((music/'track.flac').read_bytes()).hexdigest()==source_hash
        check('property panel tag and selected-cover edits persist independently of original music')
        playlist,_=request('/api/playlists','POST',{'name':'Synthetic native playlist','kind':'STATIC','entries':[aid]},wanted=201)
        playlistpath='/api/playlists/'+playlist['id']
        request(playlistpath,'PUT',{'name':'Invalid update','kind':'STATIC','expected_version':0},wanted=422)
        request(playlistpath,'PUT',{'name':'Conflicting update','kind':'STATIC','expected_version':2},wanted=409)
        unchanged,_=request(playlistpath);assert unchanged==playlist
        updated,_=request(playlistpath,'PUT',{'name':'Synthetic renamed playlist','kind':'STATIC','entries':[aid],'expected_version':1})
        assert updated['version']==2 and updated['entries']==[aid]
        request(playlistpath+'?expected_version=bad','DELETE',wanted=422)
        unchanged,_=request(playlistpath);assert unchanged==updated
        request(playlistpath+'?expected_version=2','DELETE')
        request(playlistpath,wanted=404)
        check('native playlist malformed and stale requests preserve valid create edit and delete transactions')
        mappingpath='/api/provider-mappings'
        request(mappingpath,'POST',{},token='synthetic-invalid',wanted=401)
        request(mappingpath,'POST',{},token=reader['token'],wanted=403)
        request(mappingpath,'POST',{},wanted=422)
        request(mappingpath,wanted=405)
        mapping={'instance':'synthetic-cli','external_id':'synthetic-track','asset_id':aid}
        request(mappingpath,'POST',mapping,wanted=201)
        request(mappingpath,'POST',mapping,wanted=409)
        provenance,_=request('/api/assets/'+aid+'/provenance',token=reader['token'])
        assert provenance['mappings']==[dict(instance='synthetic-cli',external_id='synthetic-track',method='manual')]
        check('standalone mapping validates admin access and publishes provenance once')
        draftpath='/api/offline/playlists/'+str(uuid.uuid4())+'/commit'
        draft=dict(operation_id=str(uuid.uuid4()),user_id='owner',expected_version=0,name='Synthetic durable draft',entries=[aid,aid])
        request(draftpath,'POST',{},token='synthetic-invalid',wanted=401)
        request(draftpath,'POST',{},wanted=422)
        request(draftpath,wanted=405)
        durable,_=request(draftpath,'POST',draft)
        replay,_=request(draftpath,'POST',draft)
        assert durable==replay and durable['version']==1 and durable['entries']==[aid,aid]
        check('standalone offline playlist commits and replays an immutable duplicate-entry draft')
        collectionpath='/api/browse/collections/playlist/'+durable['id']
        collection,_=request(collectionpath)
        expected=hashlib.sha256(json.dumps(dict(kind='playlist',id=durable['id'],version=1,entries=[[aid,True],[aid,True]]),sort_keys=True,separators=(',',':')).encode()).hexdigest()
        assert collection['revision']==expected and collection['total']==2 and collection['unavailable_count']==0
        assert [item['id'] for item in collection['items']]==[aid,aid]
        page,_=request(collectionpath+'?offset=1.0&limit=1.0&expected_revision='+expected)
        assert page['items']==collection['items'][1:] and page['offset']==1 and page['total']==2
        huge,_=request(collectionpath+'?offset='+'9'*100)
        assert huge['items']==[] and huge['offset']==int('9'*100)
        for query in ('?offset=-1','?limit=0','?expected_revision=bad'):
            request(collectionpath+query,wanted=422)
            request(collectionpath+query,token='synthetic-invalid',wanted=401)
        request(collectionpath+'?expected_revision='+'0'*64,wanted=409)
        request(collectionpath,'POST',{},wanted=405)
        album,_=request('/api/browse/collections/album/'+asset['release_id'])
        assert album['total']==1 and album['version'] is None and [item['id'] for item in album['items']]==[aid]
        session,_=request('/api/playback/sessions','POST',dict(id=str(uuid.uuid4()),name='Synthetic collection playback'),wanted=201)
        sessionpath='/api/playback/sessions/'+session['id']
        source=dict(collection=dict(kind='playlist',id=durable['id'],expected_revision=expected))
        request(sessionpath+'/commands','POST',dict(command_id=str(uuid.uuid4()),expected_version=session['version'],action='replace',source=source,play_when_ready=False))
        queued,_=request(sessionpath)
        assert [item['asset_id'] for item in queued['queue']]==[aid,aid]
        with psycopg.connect(dsn) as c:
            saved_queue=c.execute('SELECT queue,version,queue_version FROM playback_sessions WHERE id=%s',(session['id'],)).fetchone()
        with psycopg.connect(dsn,autocommit=True) as c:c.execute("UPDATE file_assets SET status='missing' WHERE id=%s",(aid,))
        changed,_=request(collectionpath)
        assert changed['revision']!=expected and changed['items']==[] and changed['unavailable_count']==2
        request(collectionpath+'?expected_revision='+expected,wanted=409)
        request(sessionpath+'/commands','POST',dict(command_id=str(uuid.uuid4()),expected_version=queued['version'],action='replace',source=source,play_when_ready=False),wanted=409)
        untouched,_=request(sessionpath)
        assert [(item['id'],item['asset_id']) for item in untouched['queue']]==[(item['id'],item['asset_id']) for item in queued['queue']]
        assert untouched['version']==queued['version'] and untouched['queue_version']==queued['queue_version']
        with psycopg.connect(dsn) as c:
            assert c.execute('SELECT queue,version,queue_version FROM playback_sessions WHERE id=%s',(session['id'],)).fetchone()==saved_queue
        with psycopg.connect(dsn,autocommit=True) as c:c.execute("UPDATE file_assets SET status='available' WHERE id=%s",(aid,))
        check('native collection paging revision and availability protect duplicate playback occurrences from stale commands')
        importpath='/api/imports/musicbee/preview'
        request(importpath,'POST',{},token='synthetic-invalid',wanted=401)
        request(importpath,'POST',{},wanted=422)
        request(importpath,wanted=405)
        document='Path,Love,Rating,Play Count,Last Played\ntrack.flac,yes,3.5,7,2000-01-02T00:00:00Z'
        preview,_=request(importpath,'POST',dict(library_id=lib,content_base64=base64.b64encode(document.encode()).decode()))
        applypath='/api/imports/'+preview['id']+'/apply'
        operation=dict(revision=preview['revision'])
        applied,_=request(applypath,'POST',operation)
        replay,_=request(applypath,'POST',operation)
        assert replay==applied
        check('standalone MusicBee preview and atomic apply preserve immutable replay')
        prepared,_=request('/api/browse/album-projection','POST',{})
        assert prepared['rebuilt'] is True and prepared['count']==1
        warm,_=request('/api/browse/album-projection','POST',{})
        assert warm=={'scope_id':prepared['scope_id'],'rebuilt':False}
        facets,_=request('/api/browse/album-facets?years_only=true',token=reader['token'])
        assert facets['libraries']==[{'id':lib,'name':'Synthetic compatibility'}] and facets['formats']==['FLAC']
        check('native projection prepares once and Controller facets reflect the real scanned library')
        empty,_=request('/api/tokens','POST',{'user_id':'synthetic-empty','library_ids':[]},wanted=201)
        facets,_=request('/api/browse/album-facets',token=empty['token'])
        assert len(facets)==5 and all(value==[] for value in facets.values())
        request('/api/tokens/'+reader['id'],'DELETE')
        request('/api/browse/album-facets',token=reader['token'],wanted=401)
        check('native facets exclude empty scopes and reject a newly revoked reader')
        ticket,_=request('/api/assets/'+asset['id']+'/playback-ticket','POST',{})
        content,_=request(ticket['url'])
        assert hashlib.sha256(content).hexdigest()==source_hash
        assert hashlib.sha256((music/'track.flac').read_bytes()).hexdigest()==source_hash
        result['original_media_sha256']=source_hash
        check('new synchronous scan result plays original FLAC byte-for-byte without changing source')
        repeated,_=request(scanpath,'POST',{})
        assert repeated['status']=='complete' and repeated['added']==0
        catalog,_=request('/api/catalog/query','POST',{'library_ids':[lib]})
        assert catalog['total']==1 and catalog['items'][0]['id']==asset['id']
        check('native synchronous rescan preserves asset identity and avoids duplicate catalog rows')

        diagnostics = '/api/libraries/'+lib+'/diagnostics'
        held_root = run/'music-original'
        music.rename(held_root)
        detached,_ = request(diagnostics)
        assert detached['root_status'] == 'unreachable'
        blocked,_ = request(scanpath,'POST',{})
        assert blocked['status'] == 'unavailable' and blocked['missing'] == 0
        stored,_ = request(diagnostics)
        assert stored['available'] == 1 and stored['missing'] == 0
        offline_queue,_ = request(sessionpath)
        assert [row['track']['available'] for row in offline_queue['queue']] == [False,False]
        assert [row['id'] for row in offline_queue['queue']] == [row['id'] for row in queued['queue']]
        request(ticket['url'],wanted=409)
        music.mkdir()
        shutil.copy2(held_root/'track.flac',music/'track.flac')
        replacement,_ = request(diagnostics)
        assert replacement['root_status'] == 'identity_changed'
        blocked,_ = request(scanpath,'POST',{})
        assert blocked['status'] == 'unavailable' and blocked['missing'] == 0
        request(ticket['url'],wanted=409)
        music.rename(run/'music-replacement')
        held_root.rename(music)
        restored_root,_ = request(scanpath,'POST',{})
        assert restored_root['status'] == 'complete' and restored_root['unchanged'] == 1
        stored,_ = request(diagnostics)
        assert stored['root_status'] == 'accessible' and stored['missing'] == 0
        restored_catalog,_ = request('/api/catalog/query','POST',{'library_ids':[lib]})
        assert restored_catalog['items'][0]['id'] == aid
        restored_queue,_ = request(sessionpath)
        assert restored_queue['queue'] == queued['queue']
        content,_ = request(ticket['url'])
        assert hashlib.sha256(content).hexdigest() == source_hash
        check('detached root and byte-identical replacement are rejected, and the original root restores the same asset and queue')

        subprocess.run([str(a.ffmpeg.resolve()), '-nostdin', '-v', 'error', '-f', 'lavfi', '-i',
                        'sine=frequency=660:duration=3', '-c:a', 'flac', '-metadata',
                        'title=Synthetic Present Track', str(music/'present.flac')],env=env,check=True,timeout=20)
        present,_ = request(scanpath,'POST',{})
        assert present['status'] == 'complete' and present['added'] == 1
        both,_ = request('/api/catalog/query','POST',{'library_ids':[lib]})
        second = next(row['id'] for row in both['items'] if row['id'] != aid)
        cache_session,_ = request('/api/playback/sessions','POST',
                                  {'id':str(uuid.uuid4()),'name':'Synthetic cached queue'},wanted=201)
        cached_path = '/api/playback/sessions/'+cache_session['id']
        def queue_command(action, version, **values):
            response,_ = request(cached_path+'/commands','POST',dict(command_id=str(uuid.uuid4()),
                expected_version=version,action=action,**values))
            return response['session']
        playing = queue_command('replace', cache_session['version'], source={'asset_ids':[second,aid,aid]},
                                play_when_ready=False)
        playing = queue_command('seek', playing['version'], position=1.25)
        held_track = run/'temporarily-missing.flac'
        (music/'track.flac').rename(held_track)
        missing,_ = request(scanpath,'POST',{})
        assert missing['status'] == 'complete' and missing['missing'] == 1
        unavailable,_ = request(cached_path)
        assert [row['track']['available'] for row in unavailable['queue']] == [True,False,False]
        repeated_missing,_ = request(scanpath,'POST',{})
        assert repeated_missing['status'] == 'complete' and repeated_missing['missing'] == 1
        unchanged_missing,_ = request(cached_path)
        held_track.rename(music/'track.flac')
        found,_ = request(scanpath,'POST',{})
        assert found['status'] == 'complete' and found['unchanged'] == 2 and found['missing'] == 0
        refreshed,_ = request(cached_path+'?known_queue_version='+str(unchanged_missing['queue_version']))
        assert refreshed['queue_version'] == unchanged_missing['queue_version'] + 1, 'restored unchanged file did not invalidate the cached queue once'
        assert [row['track']['available'] for row in refreshed['queue']] == [True,True,True]
        assert [row['id'] for row in refreshed['queue']] == [row['id'] for row in playing['queue']]
        assert refreshed['current_entry_id'] == playing['current_entry_id'] and refreshed['desired_position'] == 1.25
        assert unchanged_missing['queue_version'] == unavailable['queue_version'], 'unchanged missing file invalidated the queue again'
        assert repeated_missing['album_groups']['skipped_unchanged'] is True
        result['storage_recovery'] = {'original_root_preserved':True,'unregistered_replacement_rejected':True,
                                      'restored_original_kept_asset_and_queue_ids':True,
                                      'restored_noncurrent_entries_refreshed':2,'paused_position_seconds':1.25}
        check('unchanged restored file invalidates the cached queue once without changing occurrences or pause position')
        process.terminate();process.wait(timeout=10);process=None
        start(log)
        restored,_=request(propspath)
        restored_draft,_=request('/api/playlists/'+durable['id'])
        restored_import,_=request(applypath,'POST',operation)
        assert restored_draft==durable and restored_import==applied
        restored_session,_=request(sessionpath)
        assert [item['asset_id'] for item in restored_session['queue']]==[aid,aid]
        assert restored['user_tags']==edited['user_tags'] and restored['user_tags_version']==edited['user_tags_version'] and restored['custom_artwork'] is True and restored['artwork_state']==edited['artwork_state']
        ticket,_=request('/api/assets/'+aid+'/playback-ticket','POST',{})
        content,_=request(ticket['url']);assert hashlib.sha256(content).hexdigest()==source_hash
        check('real Go restart preserves property edits and plays the original FLAC')
        success=True
except Exception as e:
    result['error_type']=type(e).__name__
    raise
finally:
    if process is not None and process.poll() is None:process.terminate();process.wait(timeout=10)
    if success and created:
        with psycopg.connect(a.database_url,autocommit=True) as c:
            c.execute(sql.SQL('DROP DATABASE {}').format(sql.Identifier(name)))
        result['temporary_database_removed']=True
    else:result['temporary_database_retained']=name if created else None
    (run/'result.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n',encoding='utf8')
