"""Actual HTTP/CAS/receipt probe and matched measurements, disposable clone only."""
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import math
import os
from pathlib import Path
import socket
import statistics
import subprocess
import sys
import time
from uuid import uuid4

import httpx
from sqlalchemy import delete, select
from sqlalchemy.engine import make_url
from core.api import PreferenceInput
from core.models import (database, Library, Release, Recording, ReleaseTrack, FileAsset, ApiToken,
    CoreUserState, AlbumUserState, PreferenceReceipt, ProviderUserState, ReleaseRedirect)

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
libraries, releases, recordings, tracks = [[str(uuid4()) for _ in range(2)] for _ in range(4)]
assets = [str(uuid4()), 'synthetic-初音<&>🎵', str(uuid4())]
redirect = str(uuid4())
users = ['synthetic-prefs-main','synthetic-prefs-python','synthetic-prefs-go','synthetic-prefs-before']
tokens = ['synthetic-preferences-'+uuid4().hex for _ in users]
digests = [hashlib.sha256(token.encode()).hexdigest() for token in tokens]
with factory() as db:
    for i in range(2):
        db.add(Library(id=libraries[i],name='Synthetic preferences',root=str(stage/f'no-audio-{i}'),root_identity='synthetic',status='available'))
    db.flush()
    for i in range(2):
        db.add(Release(id=releases[i],library_id=libraries[i],grouping_key='synthetic-preference',title='Synthetic preferences'))
        db.add(Recording(id=recordings[i]))
    db.add(Release(id=redirect,library_id=libraries[0],grouping_key='synthetic-redirect',title='Synthetic alias'))
    db.flush()
    db.add(ReleaseRedirect(source_id=redirect,target_id=releases[0]))
    for i in range(2):db.add(ReleaseTrack(id=tracks[i],release_id=releases[i],recording_id=recordings[i]))
    db.flush()
    for i, asset in enumerate(assets):
        index = 1 if i==2 else 0
        db.add(FileAsset(id=asset,library_id=libraries[index],release_track_id=tracks[index],relative_path=f'no-media-{i}.flac',
            size='0',mtime_ns='0',content_hash='synthetic',status='available',tags={'title':'Synthetic','rating':2,'favorite':False},raw_tags={},search_text='synthetic'))
    for user,digest in zip(users,digests):db.add(ApiToken(user_id=user,digest=digest,library_ids=[libraries[0]]))
    db.flush()
    for user in users:
        for instance,values in [('navidrome:synthetic-a',{'rating':3,'favorite':False,'imported_play_count':2}),
                ('navidrome:synthetic-alias',{'rating':4.5,'favorite':False,'imported_play_count':1}),
                ('musicbee:synthetic',{'favorite':True,'imported_play_count':4})]:
            db.add(ProviderUserState(instance=instance,user_id=user,asset_id=assets[0],values=values))
    db.commit()

def port():
    with socket.socket() as sock:sock.bind(('127.0.0.1',0));return sock.getsockname()[1]

def memory(pid):
    values={line.split(':',1)[0]:float(line.split(':',1)[1].split()[0])/1024
        for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib':values['Rss'],'uss_mib':values['Private_Clean']+values['Private_Dirty']}

def cpu(pid):
    fields=Path(f'/proc/{pid}/stat').read_text().rsplit(') ',1)[1].split()
    return (int(fields[11])+int(fields[12]))*1000/os.sysconf('SC_CLK_TCK')

def stats(values):
    return {'median_ms':round(statistics.median(values),3),'p95_ms':round(sorted(values)[math.ceil(len(values)*.95)-1],3),
            'trials':len(values),'raw_ms':values}

def reset(user=users[0], own=None, album=None):
    with factory() as db:
        db.execute(delete(CoreUserState).where(CoreUserState.user_id==user,CoreUserState.recording_id.in_(recordings)))
        db.execute(delete(AlbumUserState).where(AlbumUserState.user_id==user,AlbumUserState.release_id.in_(releases)))
        db.execute(delete(PreferenceReceipt).where(PreferenceReceipt.user_id==user))
        if own is not None:db.add(CoreUserState(user_id=user,recording_id=recordings[0],values=own,version=7))
        if album is not None:db.add(AlbumUserState(user_id=user,release_id=releases[0],values=album,version=7))
        db.commit()

def update(model, ident, **values):
    with factory() as db:
        item=db.scalar(select(ApiToken).where(ApiToken.digest==ident)) if model is ApiToken else db.get(model,ident)
        for key,value in values.items():setattr(item,key,value)
        db.commit()

ports=[port(),port()]
if os.environ.get('GO_CATALOG_BASELINE_BINARY'):ports.append(port())
env=dict(os.environ,MUSIC_SCAN_ON_STARTUP='false',MUSIC_SCAN_INTERVAL_SECONDS='0',MUSIC_ARTWORK_PRECACHE='false',
    MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
launch="""
from dataclasses import replace
from core.settings import Settings
from core.api import create_app
import uvicorn,sys
uvicorn.run(create_app(replace(Settings.from_env(),local_origins=[],tailscale_origins=[])),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')
"""
logs=[Path(label+'-preferences-private.log').open('w') for label in ('python','go')]
if len(ports)>2:logs.append(Path('go-before-preferences-private.log').open('w'))
processes=[]
checks=0
race_checks=0
try:
    processes.append(subprocess.Popen([sys.executable,'-c',launch,str(ports[0])],env=env,stdout=logs[0],stderr=logs[0]))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'],'-listen',f'127.0.0.1:{ports[1]}','-backend',f'http://127.0.0.1:{ports[0]}'],env=env,stdout=logs[1],stderr=logs[1]))
    if len(ports)>2:
        processes.append(subprocess.Popen([os.environ['GO_CATALOG_BASELINE_BINARY'],'-listen',f'127.0.0.1:{ports[2]}','-backend',f'http://127.0.0.1:{ports[0]}'],env=env,stdout=logs[2],stderr=logs[2]))
    clients=[httpx.Client(base_url=f'http://127.0.0.1:{p}',headers={'Authorization':'Bearer '+tokens[0]},timeout=30) for p in ports[:2]]
    py,go=clients
    for client,path,process in zip(clients,('/health','/go/health'),processes):
        for _ in range(100):
            try:
                if client.get(path).status_code==200:break
            except httpx.TransportError:pass
            if process.poll() is not None:raise RuntimeError('preferences probe startup failed')
            time.sleep(.1)
        else:raise RuntimeError('preferences probe startup timeout')
    track=f'/api/assets/{assets[0]}/preferences'
    album=f'/api/browse/albums/{releases[0]}/preferences'
    alias=f'/api/browse/albums/{redirect}/preferences'
    unicode_track=f'/api/assets/{assets[1]}/preferences'
    def same(path=track,method='GET',body=None,status=200,reset_values=False,native=True,headers=None):
        global checks
        results=[]
        for client in clients:
            if reset_values:reset(own={'unrelated':'keep','favorite':False,'rating':0},album={'unrelated':'keep','rating':0})
            response=client.request(method,path,json=body,headers=headers)
            results.append(response)
        a,b=results
        assert a.status_code==b.status_code==status,f'preferences status {a.status_code}/{b.status_code}, expected {status}'
        assert a.json()==b.json(), 'preferences response contract differs'
        if status==200 and native:
            assert b.headers.get('x-music-core-preferences')=='go-postgresql','preferences delegated unexpectedly'
            assert b.headers.get('cache-control')=='no-store'
        checks+=1
        return a.json()
    initial=same()
    assert initial=={'version':0,'overrides':{},'favorite':True,'rating':4.5}
    same(album);same(alias);same(unicode_track)
    # Actual legacy override values, including explicit false/zero/null.
    for fields in ({'extra':'keep','favorite':False,'rating':0},{'extra':'keep','rating':None},{'extra':'keep','favorite':None}):
        reset(own=fields,album=fields)
        same();same(album)
    for path in (track,album,alias,unicode_track):
        for body in ({'expected_version':7,'favorite':True},{'expected_version':7,'rating':.5},
            {'expected_version':7,'favorite':None,'rating':None},{'expected_version':'7.0','favorite':'OFF'},
            {'expected_version':7,'rating':-0.0}, {'expected_version':7,'rating':5,'operation_id':str(uuid4())}):
            same(path,'PATCH',body,reset_values=True)
            same(path)
        same(path,'PATCH',{'expected_version':0,'favorite':True},status=409)
    # Invalid inputs preserve the original validation schema through delegation.
    for body in ({},{'favorite':True},{'expected_version':0},{'expected_version':0,'rating':True},
        {'expected_version':0,'rating':'1.5'},{'expected_version':-1,'favorite':True},
        {'expected_version':0,'rating':.25},{'expected_version':0,'favorite':True,'extra':1}):
        same(method='PATCH',body=body,status=422,native=False)
    same('/api/assets/not-found/preferences',status=404)
    same(f'/api/assets/{assets[2]}/preferences',status=404)
    same(f'/api/browse/albums/{releases[1]}/preferences',status=404)
    same(headers={'Authorization':''},status=401)
    same(headers={'Authorization':'Basic synthetic'},status=401)
    # Unavailable files still allow track edits, but album edits require access
    # to at least one available file in an online library.
    update(Library,libraries[0],status='unavailable')
    same();same(album,status=404)
    update(Library,libraries[0],status='available')
    update(FileAsset,assets[0],status='missing')
    same();same(album)
    update(FileAsset,assets[0],status='available')
    # Offline receipts must cross both server implementations with Python's
    # exact normalized request hash (not a different JSON serializer's bytes).
    for creator,replayer in ((py,go),(go,py)):
        for path in (track,unicode_track):
            reset()
            operation=str(uuid4())
            body={'expected_version':False,'rating':1,'favorite':'YES','operation_id':'{'+operation.upper()+'}'}
            first=creator.patch(path,json=body)
            assert first.status_code==200
            normalized=PreferenceInput.model_validate(body).model_dump(mode='json',exclude_unset=True)
            asset=assets[0] if path==track else assets[1]
            expected_hash=hashlib.sha256(json.dumps({'asset_id':asset,**normalized},sort_keys=True).encode()).hexdigest()
            with factory() as db:assert db.get(PreferenceReceipt,(users[0],operation)).request_hash==expected_hash
            assert replayer.patch(path,json=body).json()==first.json()
            assert creator.patch(path,json={'expected_version':1,'rating':4}).status_code==200
            replay=replayer.patch(path,json=body)
            assert replay.status_code==200 and replay.json()==first.json(),'receipt must replay historical result'
            altered={**body,'rating':2}
            assert replayer.patch(path,json=altered).status_code==409
            assert replayer.get(path).json()['version']==2
            checks+=5
    # True concurrent HTTP writes (Go/Go, Python/Python and mixed) use the same
    # recording/user/version. The receipt and preference must commit atomically.
    def race(pair, paths, bodies):
        global race_checks
        with ThreadPoolExecutor(max_workers=2) as executor:
            jobs=[executor.submit(client.patch,path,json=body) for client,path,body in zip(pair,paths,bodies)]
            results=[job.result() for job in jobs]
        race_checks+=1
        return results
    for pair in ((go,go),(py,py),(py,go)):
        for _ in range(4):
            reset()
            results=race(pair,(track,unicode_track),({'expected_version':0,'rating':1},{'expected_version':0,'rating':5}))
            assert sorted(r.status_code for r in results)==[200,409]
            assert go.get(track).json()['version']==1
            reset()
            body={'expected_version':0,'rating':2.5,'operation_id':str(uuid4())}
            results=race(pair,(track,track),(body,body))
            assert [r.status_code for r in results]==[200,200] and results[0].json()==results[1].json()
            assert go.get(track).json()['version']==1
            reset()
            body={'expected_version':0,'favorite':True,'operation_id':str(uuid4())}
            results=race(pair,(track,unicode_track),(body,body))
            assert sorted(r.status_code for r in results)==[200,409]
            assert go.get(track).json()['version']==1
            reset()
            results=race(pair,(album,alias),({'expected_version':0,'rating':1},{'expected_version':0,'rating':5}))
            assert sorted(r.status_code for r in results)==[200,409]
            assert go.get(album).json()['version']==1
        # Distinct recordings can both win the version guard. Only one may
        # commit a shared operation ID; the losing receipt rolls back its state.
        reset()
        update(ApiToken,digests[0],library_ids=libraries)
        body={'expected_version':0,'rating':2,'operation_id':str(uuid4())}
        results=race(pair,(track,f'/api/assets/{assets[2]}/preferences'),(body,body))
        assert sorted(r.status_code for r in results)==[200,409]
        with factory() as db:
            states=list(db.scalars(select(CoreUserState).where(CoreUserState.user_id==users[0],CoreUserState.recording_id.in_(recordings))))
            assert len(states)==1 and states[0].version==1,'failed receipt left a preference committed'
        update(ApiToken,digests[0],library_ids=[libraries[0]])
    # Changed library grants and revocation apply even when replaying a receipt.
    reset()
    body={'expected_version':0,'favorite':True,'operation_id':str(uuid4())}
    assert go.patch(track,json=body).status_code==200
    update(ApiToken,digests[0],library_ids=[])
    same(status=404);same(method='PATCH',body=body,status=404);same(album,status=404)
    update(ApiToken,digests[0],library_ids=[libraries[0]],revoked=True)
    same(status=401);same(method='PATCH',body=body,status=401)
    update(ApiToken,digests[0],revoked=False)
    # Matched ABBA workload: same source state/file, independent users, current
    # versions for every accepted write. Timed client/HTTP/DB/JSON work included.
    measured=[httpx.Client(base_url=f'http://127.0.0.1:{p}',headers={'Authorization':'Bearer '+tokens[i+1]},timeout=30)
              for i,p in enumerate(ports)]
    versions=[[0,0] for _ in ports]
    def operation(index,kind):
        client=measured[index]
        path=album if 'album' in kind else track
        if kind.startswith('get'):response=client.get(path)
        else:
            column=1 if 'album' in kind else 0
            body={'expected_version':versions[index][column],'rating':3.5}
            if column==0:body['operation_id']=str(uuid4())
            response=client.patch(path,json=body)
            versions[index][column]+=1
        assert response.status_code==200
        if index>=1:assert response.headers.get('x-music-core-preferences')=='go-postgresql'
    measurements={}
    for kind in ('get-track','get-album','patch-track-receipt','patch-album'):
        for index in (0,1):
            for _ in range(10):operation(index,kind)
        samples=[[],[]];cpu_used=[0,0]
        for index in (0,1,1,0):
            before=cpu(processes[index].pid)
            for _ in range(40):
                begin=time.perf_counter();operation(index,kind)
                samples[index].append((time.perf_counter()-begin)*1000)
            cpu_used[index]+=cpu(processes[index].pid)-before
        measurements[kind]={label:{**stats(samples[index]),'application_cpu_ms_per_request':round(cpu_used[index]/80,3)}
                            for index,label in enumerate(('python','go'))}
    before_after={}
    if len(ports)>2:
        kind='patch-album'
        for index in (2,1):
            for _ in range(10):operation(index,kind)
        samples={2:[],1:[]};cpu_used={2:0,1:0}
        for index in (2,1,1,2):
            before=cpu(processes[index].pid)
            for _ in range(40):
                begin=time.perf_counter();operation(index,kind)
                samples[index].append((time.perf_counter()-begin)*1000)
            cpu_used[index]+=cpu(processes[index].pid)-before
        before_after={label:{**stats(samples[index]),'application_cpu_ms_per_request':round(cpu_used[index]/80,3)}
                      for index,label in ((2,'before'),(1,'after'))}
    memory_values={label:memory(process.pid) for label,process in zip(('python','go'),processes)}
    for client in measured:client.close()
    reset()
    expected=py.get(track).json()
    processes[0].terminate();processes[0].wait(timeout=15)
    assert go.get(track).json()==expected
    response=go.patch(track,json={'expected_version':0,'favorite':False,'operation_id':str(uuid4())})
    assert response.status_code==200 and response.json()['version']==1 and response.json()['favorite'] is False
    response=go.patch(album,json={'expected_version':0,'rating':.5})
    assert response.status_code==200 and response.json()['rating']==.5
    assert go.get(alias).json()==response.json()
    for client in clients:client.close()
    print(json.dumps({'http_contracts_passed':checks,'concurrent_pairs_passed':race_checks,'python_stopped_preferences_passed':True,
        'conditions':{'database':'disposable PostgreSQL production clone; synthetic preference targets only','transport':'loopback HTTP keep-alive',
            'sequence':'ABBA 40 requests per block; 80 per implementation/operation','warmup_per_operation':10,
            'memory':'one observation after mixed preference operations; PostgreSQL excluded'},'http':measurements,
            'album_write_before_after':before_after,'process_memory':memory_values}))
finally:
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try:process.wait(timeout=15)
            except subprocess.TimeoutExpired:process.kill();process.wait()
    for log in logs:log.close()
    engine.dispose()
