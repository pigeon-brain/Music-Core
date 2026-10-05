"""Actual tag/index/history contracts and matched writes; disposable clone only."""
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
from sqlalchemy import delete, select, text
from sqlalchemy.engine import make_url
from core.models import (database, Library, Release, Recording, ReleaseTrack, FileAsset, ApiToken,
    ProviderUserState, ReleaseRedirect, UserTags, CatalogUserTags, ListenEvent)

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
libraries, releases, recordings, tracks = [[str(uuid4()) for _ in range(2)] for _ in range(4)]
assets = [str(uuid4()), 'synthetic-user-data-初音<&>🎵', str(uuid4())]
redirect = str(uuid4())
users = ['synthetic-data-main','synthetic-data-python','synthetic-data-go']
tokens = ['synthetic-preferences-'+uuid4().hex for _ in users]
digests = [hashlib.sha256(token.encode()).hexdigest() for token in tokens]
with factory() as db:
    for i in range(2):
        db.add(Library(id=libraries[i],name='Synthetic user data',root=str(stage/f'user-data-no-audio-{i}'),root_identity='synthetic',status='available'))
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
            size='0',mtime_ns='0',content_hash='synthetic',status='available',tags={'title':'Synthetic','rating':2,'favorite':False,'duration':120},raw_tags={},search_text='synthetic'))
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

def update(model, ident, **values):
    with factory() as db:
        item=db.scalar(select(ApiToken).where(ApiToken.digest==ident)) if model is ApiToken else db.get(model,ident)
        for key,value in values.items():setattr(item,key,value)
        db.commit()

ports=[port(),port()]
env=dict(os.environ,MUSIC_SCAN_ON_STARTUP='false',MUSIC_SCAN_INTERVAL_SECONDS='0',MUSIC_ARTWORK_PRECACHE='false',
    MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
launch="""
from dataclasses import replace
from core.settings import Settings
from core.api import create_app
import uvicorn,sys
uvicorn.run(create_app(replace(Settings.from_env(),local_origins=[],tailscale_origins=[])),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')
"""
logs=[Path(label+'-user-data-private.log').open('w') for label in ('python','go')]
processes=[]
checks=0
race_checks=0
try:
    processes.append(subprocess.Popen([sys.executable,'-c',launch,str(ports[0])],env=env,stdout=logs[0],stderr=logs[0]))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'],'-listen',f'127.0.0.1:{ports[1]}','-backend',f'http://127.0.0.1:{ports[0]}'],env=env,stdout=logs[1],stderr=logs[1]))
    clients=[httpx.Client(base_url=f'http://127.0.0.1:{p}',headers={'Authorization':'Bearer '+tokens[0]},timeout=30) for p in ports[:2]]
    py,go=clients
    for client,path,process in zip(clients,('/health','/go/health'),processes):
        for _ in range(100):
            try:
                if client.get(path).status_code==200:break
            except httpx.TransportError:pass
            if process.poll() is not None:raise RuntimeError('user data probe startup failed')
            time.sleep(.1)
        else:raise RuntimeError('user data probe startup timeout')
    tags_path=f'/api/assets/{assets[0]}/user-tags'
    history_path='/api/history'
    offline_path='/api/offline/history'
    def reset_data(user=users[0],tags=None):
        with factory() as db:
            for model in (UserTags,CatalogUserTags):
                db.execute(delete(model).where(model.user_id==user,model.recording_id.in_(recordings)))
            db.execute(delete(ListenEvent).where(ListenEvent.user_id==user))
            if tags is not None:db.add(UserTags(user_id=user,recording_id=recordings[0],values=tags,version=7))
            db.commit()
    def stored():
        with factory() as db:
            tags=db.get(UserTags,(users[0],recordings[0]))
            indexed=db.get(CatalogUserTags,(users[0],recordings[0]))
            events=list(db.scalars(select(ListenEvent).where(ListenEvent.user_id==users[0]).order_by(ListenEvent.event_id)))
            return {'tags':(tags.version,tags.values) if tags else None,'index':indexed.texts if indexed else None,
                'events':[(v.user_id,v.recording_id,v.source,v.session_id,v.played_at,v.listened_seconds) for v in events]}
    def same(path,body,status=200,method='POST',reset=False,seed=None,native=True,headers=None):
        global checks
        replies=[];states=[]
        for client in clients:
            if reset:reset_data(tags=seed)
            response=client.request(method,path,json=body,headers=headers)
            assert response.status_code==status,f'user data status {response.status_code}, expected {status}'
            replies.append(response.json());states.append(stored())
            if client is go and native and status==200:
                assert response.headers.get('x-music-core-user-data')=='go-postgresql','user data delegated'
                assert response.headers.get('cache-control')=='no-store'
        assert replies[0]==replies[1],'user data response differs'
        assert states[0]==states[1],'stored user state/index/history differs'
        checks+=1
        return replies[0]
    # User tags retain their display spelling and update normalized search data
    # atomically for all file encodings of the same recording.
    for values in ({},{'mood':[' Calm ','Straße','ＦＦＩ','Σς','初音ミク','한글'],'empty':[]},
                   {'Ⅻ_연주-1':['Ⅻ','🎵']},{'mood':[]},{'mood':['x'*200]}):
        for version,seed in ((0,None),(7,{'prior':['keep']})):
            same(tags_path,{'values':values,'expected_version':version},method='PUT',reset=True,seed=seed)
            for asset in assets[:2]:
                request={'asset_ids':[asset],'limit':10}
                a,b=[c.post('/api/catalog/query',json=request) for c in clients]
                assert a.json()==b.json() and b.json()['items'][0]['user_tags']==values
            with factory() as db:
                from core.catalog_index import normalized_texts
                assert db.get(CatalogUserTags,(users[0],recordings[0])).texts==normalized_texts(values,True)
    same(tags_path,{'values':{},'expected_version':1},method='PUT',status=409,reset=True)
    same(tags_path,{'values':{},'expected_version':0},method='PUT',status=409,reset=True,seed={'mood':['old']})
    for values in ({'a.b':['x']},{'a':[' ']},{'a':[1]},{'a':['x'*201]},{'a':['x']*51}):
        same(tags_path,{'values':values,'expected_version':0},method='PUT',status=422,native=False)
    for client in clients:
        reset_data()
        assert client.put(tags_path,json={'values':{'mood':['ＦＦＩ','Straße']},'expected_version':0}).status_code==200
        for value in ('ffi','STRASSE'):
            rule={'kind':'condition','field':'user.mood','op':'eq','value':value}
            data=client.post('/api/catalog/query',json={'asset_ids':assets[:2],'rule':rule,'limit':10}).json()
            assert data['total']==2 and len(data['items'])==2,'tag index was not visible immediately'
    # Inject an index failure only inside the disposable DB. The primary tags
    # and their version must roll back if the derived index cannot be written.
    reset_data(tags={'mood':['keep']})
    before=stored()
    with factory() as db:
        db.execute(text("ALTER TABLE catalog_user_tags ADD CONSTRAINT synthetic_data_index_failure CHECK (user_id <> 'synthetic-data-main' OR NOT (texts::jsonb ? 'reject')) NOT VALID"));db.commit()
    try:
        same(tags_path,{'values':{'reject':['fail']},'expected_version':7},method='PUT',status=409)
        assert stored()==before,'index failure left tags committed'
    finally:
        with factory() as db:db.execute(text('ALTER TABLE catalog_user_tags DROP CONSTRAINT synthetic_data_index_failure'));db.commit()
    base={'event_id':str(uuid4()),'asset_id':assets[0],'source':'synthetic-core','session_id':'synthetic-session',
          'played_at':'2020-02-03T09:04:05.123456789+09:00','listened_seconds':30}
    same(history_path,base,reset=True)
    same(history_path,base)
    same(history_path,{**base,'asset_id':assets[1]})
    for change in ({'source':'other'},{'session_id':'other'},{'listened_seconds':31},{'played_at':'2020-02-03T00:00:00Z'}):
        same(history_path,{**base,**change},status=409)
    for change in ({'listened_seconds':0},{'listened_seconds':86401},{'played_at':'2020-01-01'},
                   {'played_at':'9999-01-01T00:00:00Z'},{'event_id':'bad'},{'user_id':users[0]}):
        same(history_path,{**base,**change},status=422,native=False)
    offline={**base,'event_id':str(uuid4()),'source':'android-offline-v2','user_id':users[0]}
    for duration,threshold in ((120,60),(20,10),(800,240),(None,240),('120',240),(True,.5)):
        update(FileAsset,assets[0],tags={'duration':duration})
        ident={**offline,'event_id':str(uuid4())}
        same(offline_path,{**ident,'listened_seconds':threshold-.1},reset=True)
        assert stored()['events']==[]
        same(offline_path,{**ident,'listened_seconds':threshold},reset=True)
        for progress in (threshold+30,threshold,1,threshold+40):
            same(offline_path,{**ident,'listened_seconds':progress},reset=True)
            # Same() resets each implementation to compare a new checkpoint;
            # below-threshold late delivery is tested against an existing event below.
    update(FileAsset,assets[0],tags={'duration':120})
    for client in clients:
        reset_data()
        for seconds,counted in ((20,False),(45,False),(60,True),(100,True),(20,True),(110,True)):
            response=client.post(offline_path,json={**offline,'listened_seconds':seconds})
            assert response.status_code==200 and response.json()['counted']==counted
        assert len(stored()['events'])==1 and stored()['events'][0][-1]==110
        assert client.post(offline_path,json={k:v for k,v in {**offline,'listened_seconds':110}.items() if k!='source'}).json()['counted']
    for change in ({'session_id':'other'},{'played_at':'2020-02-03T00:00:00Z'}):
        same(offline_path,{**offline,**change,'listened_seconds':120},status=409)
    same(offline_path,{**offline,'user_id':'other','listened_seconds':60},status=403)
    for change in ({'source':'other'},{'listened_seconds':0},{'user_id':''}):
        same(offline_path,{**offline,**change},status=422,native=False)
    # Events cross servers without double-counting, including equal timestamps
    # expressed with different UTC offsets and file encodings.
    for creator,replayer in ((py,go),(go,py)):
        reset_data()
        body={**base,'event_id':str(uuid4())}
        assert creator.post(history_path,json=body).json()['duplicate'] is False
        other={**body,'played_at':'2020-02-03T00:04:05.123456Z','asset_id':assets[1]}
        assert replayer.post(history_path,json=other).json()['duplicate'] is True
        reset_data()
        body={**offline,'event_id':str(uuid4()),'listened_seconds':60}
        assert creator.post(offline_path,json=body).json()['counted']
        assert replayer.post(offline_path,json={**body,'listened_seconds':150}).json()['counted']
        assert creator.post(offline_path,json={**body,'listened_seconds':80}).json()['counted']
        assert stored()['events'][0][-1]==150
    def race(pair,path,bodies):
        global race_checks
        with ThreadPoolExecutor(max_workers=len(bodies)) as pool:
            results=[job.result() for job in [pool.submit(pair[i%len(pair)].request,'PUT' if path==tags_path else 'POST',path,json=body) for i,body in enumerate(bodies)]]
        race_checks+=1
        return results
    for pair in ((go,go),(py,py),(py,go)):
        for _ in range(3):
            for seed,version in ((None,0),({'mood':['old']},7)):
                reset_data(tags=seed)
                results=race(pair,tags_path,[{'expected_version':version,'values':{'mood':[str(i)]}} for i in range(4)])
                assert sorted(r.status_code for r in results)==[200,409,409,409]
                tags=stored()['tags'];indexed=stored()['index']
                assert tags[0]==version+1 and tags[1]==indexed
            reset_data()
            body={**base,'event_id':str(uuid4())}
            results=race(pair,history_path,[body]*4)
            assert all(r.status_code==200 for r in results)
            assert sum(not r.json()['duplicate'] for r in results)==1 and len(stored()['events'])==1
            reset_data()
            body={**offline,'event_id':str(uuid4())}
            results=race(pair,offline_path,[{**body,'listened_seconds':n} for n in (60,100,70,100)])
            assert all(r.status_code==200 and r.json()['counted'] for r in results)
            assert len(stored()['events'])==1 and stored()['events'][0][-1]==100
            results=race(pair,offline_path,[{**body,'listened_seconds':n} for n in (120,180,150,160)])
            assert all(r.status_code==200 for r in results) and stored()['events'][0][-1]==180
    update(ApiToken,digests[0],library_ids=[])
    same(tags_path,{'values':{},'expected_version':0},method='PUT',status=404)
    same(history_path,base,status=404);same(offline_path,offline,status=404)
    update(ApiToken,digests[0],library_ids=[libraries[0]],revoked=True)
    same(history_path,base,status=401)
    update(ApiToken,digests[0],revoked=False)
    same(history_path,base,status=401,headers={'Authorization':''})
    same(history_path,base,status=401,headers={'Authorization':'Basic synthetic'})
    update(FileAsset,assets[0],status='missing')
    same(history_path,{**base,'event_id':str(uuid4())},reset=True)
    update(FileAsset,assets[0],status='available')
    measured=[httpx.Client(base_url=f'http://127.0.0.1:{p}',headers={'Authorization':'Bearer '+tokens[i+1]},timeout=30) for i,p in enumerate(ports[:2])]
    versions=[0,0]
    progress_ids=[str(uuid4()),str(uuid4())]
    progress=[60,60]
    for user in users[1:3]:reset_data(user=user)
    def operation(index,kind):
        client=measured[index]
        if kind=='tags':
            response=client.put(tags_path,json={'values':{'mood':[' calm ','Straße','ＦＦＩ']},'expected_version':versions[index]})
            versions[index]+=1
        else:
            body={**base,'event_id':str(uuid4())}
            if kind=='offline-progress':
                body.update(event_id=progress_ids[index],user_id=users[index+1],source='android-offline-v2',listened_seconds=progress[index])
                progress[index]+=1
            response=client.post(offline_path if kind=='offline-progress' else history_path,json=body)
        assert response.status_code==200
        if index==1:assert response.headers.get('x-music-core-user-data')=='go-postgresql'
    measurements={}
    for kind in ('tags','history','offline-progress'):
        for index in (0,1):
            for _ in range(10):operation(index,kind)
        samples=[[],[]];cpu_used=[0,0]
        for index in (0,1,1,0):
            before=cpu(processes[index].pid)
            for _ in range(40):
                started=time.perf_counter();operation(index,kind);samples[index].append((time.perf_counter()-started)*1000)
            cpu_used[index]+=cpu(processes[index].pid)-before
        measurements[kind]={label:{**stats(samples[index]),'application_cpu_ms_per_request':round(cpu_used[index]/80,3)} for index,label in enumerate(('python','go'))}
    memory_values={label:memory(process.pid) for label,process in zip(('python','go'),processes)}
    for client in measured:client.close()
    processes[0].terminate();processes[0].wait(timeout=15)
    reset_data()
    assert go.put(tags_path,json={'values':{'mood':['独立']},'expected_version':0}).json()=={'version':1}
    body={**base,'event_id':str(uuid4())}
    assert go.post(history_path,json=body).json()['duplicate'] is False
    assert go.post(history_path,json=body).json()['duplicate'] is True
    body={**offline,'event_id':str(uuid4()),'listened_seconds':60}
    assert go.post(offline_path,json=body).json()['counted']
    assert go.post(offline_path,json={**body,'listened_seconds':120}).json()['counted']
    rule={'kind':'condition','field':'user.mood','op':'eq','value':'独立'}
    response=go.post('/api/catalog/query',json={'asset_ids':assets[:2],'rule':rule}).json()
    assert response['total']==2 and all(row['metadata']['play_count']==2 for row in response['items'])
    for client in clients:client.close()
    print(json.dumps({'http_contracts_passed':checks,'concurrent_groups_passed':race_checks,'python_stopped_user_data_passed':True,
        'tag_index_failure_rollback_passed':True,'conditions':{'database':'disposable PostgreSQL production clone; synthetic targets only',
            'transport':'loopback HTTP keep-alive','sequence':'ABBA 40 requests per block; 80 per implementation/operation',
            'warmup_per_operation':10,'memory':'one observation after mixed tag/history writes; PostgreSQL excluded'},
        'http':measurements,'process_memory':memory_values}))
finally:
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try:process.wait(timeout=15)
            except subprocess.TimeoutExpired:process.kill();process.wait()
    for log in logs:log.close()
    engine.dispose()
