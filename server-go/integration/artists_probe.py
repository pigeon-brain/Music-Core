"""Artist list/detail contracts and matching workloads on a disposable clone."""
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
from sqlalchemy import select
from sqlalchemy.engine import make_url
from core.models import (database, Library, Release, Recording, ReleaseTrack, FileAsset,
    ApiToken, Artist, ArtistIndex, TrackArtist, ArtistProfile, ArtistRedirect)
from core.rules import normalize

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
stage=Path.cwd().resolve()
assert stage.parent==Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine,factory=database(os.environ['MUSIC_DATABASE_URL'])
libraries=[str(uuid4()) for _ in range(2)]
releases=[str(uuid4()) for _ in range(2)]
assets=[str(uuid4()) for _ in range(5)]
artists=[str(uuid4()) for _ in range(5)]
token='synthetic-artists-'+uuid4().hex
digest=hashlib.sha256(token.encode()).hexdigest()
names=['Synthetic Straße','Synthetic B','Synthetic Composer','Synthetic Private','Synthetic Alias']
with factory() as db:
    for i in range(2):
        db.add(Library(id=libraries[i],name='Synthetic artist library',root=str(stage/f'artist-no-audio-{i}'),root_identity='synthetic',status='available'))
    db.flush()
    for i in range(2):db.add(Release(id=releases[i],library_id=libraries[i],grouping_key='synthetic',title='Synthetic album'))
    for ident,name in zip(artists,names):db.add(Artist(id=ident,name=name,name_key=normalize(name)))
    db.flush()
    for i,asset in enumerate(assets):
        recording,track=str(uuid4()),str(uuid4())
        db.add(Recording(id=recording));db.flush()
        index=1 if i==1 else 0
        db.add(ReleaseTrack(id=track,release_id=releases[index],recording_id=recording));db.flush()
        db.add(FileAsset(id=asset,library_id=libraries[index],release_track_id=track,relative_path=f'no-audio-{i}.flac',
            content_hash='synthetic',size='0',mtime_ns='0',status='missing' if i==2 else 'available',catalog_duplicate=i==3,
            tags={'duration':10.25+i,'genre':['A','初音','한글'] if i==0 else 'B','year':2020+i,'codec':'flac'},raw_tags={},search_text='synthetic'))
        db.flush()
        credits=[(0,'primary','Synthetic Straße'),(0,'featured','Synthetic Ａlias'),(0,'featured','Synthetic %_!literal\\'),(1,'featured','Synthetic B'),(2,'composer','Synthetic Composer')] if i==0 else (
            [(0,'primary','Synthetic PRIVATE ALIAS'),(3,'primary','Synthetic Private')] if i==1 else (
            [(2,'primary','Synthetic Missing')] if i==2 else ([(0,'primary','Synthetic Duplicate')] if i==3 else [(2,'album','Synthetic Album Artist')])))
        for position,(artist,role,name) in enumerate(credits):
            db.add(TrackArtist(asset_id=asset,release_track_id=track,artist_id=artists[artist],role=role,position=position,
                credited_name=name,name_key=normalize(name),source='manual'))
        # These are already derived, manually credited fixtures. Without the
        # index row Python startup backfills the deliberately tag-less file and
        # replaces its synthetic TrackArtist relations before HTTP comparison.
        db.add(ArtistIndex(asset_id=asset,source_hash='s'*64,values={'artist_credits':[]},file_credits={},override=[],version=1))
    db.add(ArtistRedirect(source_id=artists[4],target_id=artists[0]))
    db.add(ArtistProfile(artist_id=artists[0],values={'biography':'Synthetic local profile','links':[]},updated_at='2020-01-01T00:00:00+00:00'))
    db.add(ApiToken(user_id='synthetic-artist-reader',digest=digest,library_ids=[libraries[0]]))
    db.commit()

def port():
    with socket.socket() as sock:sock.bind(('127.0.0.1',0));return sock.getsockname()[1]

def cpu(pid):
    fields=Path(f'/proc/{pid}/stat').read_text().rsplit(') ',1)[1].split()
    return (int(fields[11])+int(fields[12]))*1000/os.sysconf('SC_CLK_TCK')

def memory(pid):
    values={line.split(':',1)[0]:float(line.split(':',1)[1].split()[0])/1024
        for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib':values['Rss'],'uss_mib':values['Private_Clean']+values['Private_Dirty']}

def update(model,ident,**values):
    with factory() as db:
        item=db.scalar(select(ApiToken).where(ApiToken.digest==ident)) if model is ApiToken else db.get(model,ident)
        for name,value in values.items():setattr(item,name,value)
        if model in (Library,FileAsset):
            library=item if model is Library else db.get(Library,item.library_id)
            library.catalog_revision+=1
        db.commit()

ports=[port(),port()]
if os.environ.get('GO_ARTISTS_BASELINE_BINARY'):ports.append(port())
env=dict(os.environ,MUSIC_SCAN_ON_STARTUP='false',MUSIC_SCAN_INTERVAL_SECONDS='0',MUSIC_ARTWORK_PRECACHE='false',MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
launch="""
from dataclasses import replace
from core.settings import Settings
from core.api import create_app
import uvicorn,sys
uvicorn.run(create_app(replace(Settings.from_env(),local_origins=[],tailscale_origins=[])),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')
"""
logs=[Path(label+'-artists-private.log').open('w') for label in ('python','go')]
if len(ports)>2:logs.append(Path('go-before-artists-private.log').open('w'))
processes=[]
checks=0
try:
    processes.append(subprocess.Popen([sys.executable,'-c',launch,str(ports[0])],env=env,stdout=logs[0],stderr=logs[0]))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'],'-listen',f'127.0.0.1:{ports[1]}','-backend',f'http://127.0.0.1:{ports[0]}'],env=env,stdout=logs[1],stderr=logs[1]))
    if len(ports)>2:
        processes.append(subprocess.Popen([os.environ['GO_ARTISTS_BASELINE_BINARY'],'-listen',f'127.0.0.1:{ports[2]}','-backend',f'http://127.0.0.1:{ports[0]}'],env=env,stdout=logs[2],stderr=logs[2]))
    readers=[httpx.Client(base_url=f'http://127.0.0.1:{p}',headers={'Authorization':'Bearer '+token},timeout=30) for p in ports[:2]]
    owners=[httpx.Client(base_url=f'http://127.0.0.1:{p}',headers={'Authorization':'Bearer '+os.environ['MUSIC_CORE_TOKEN']},timeout=30) for p in ports]
    for client,path,process in zip(owners,('/health','/go/health','/go/health'),processes):
        for _ in range(100):
            try:
                if client.get(path).status_code==200:break
            except httpx.TransportError:pass
            if process.poll() is not None:raise RuntimeError('artist startup failed')
            time.sleep(.1)
        else:raise RuntimeError('artist startup timeout')
    path='/api/browse/artists'
    def same(route=path,params=None,status=200,clients=None,native=True,headers=None):
        global checks
        pair=(clients or readers)[:2]
        replies=[client.get(route,params=params,headers=headers) for client in pair]
        assert all(r.status_code==status for r in replies),f'artist status {replies[0].status_code}/{replies[1].status_code}, expected {status}'
        a,b=[r.json() for r in replies]
        if 'duration' in a:
            assert math.isclose(a['duration'],b['duration'],rel_tol=0,abs_tol=1e-9),'artist aggregate duration differs'
            a['duration']=b['duration']
        assert a==b,'artist response differs'
        if native and status==200:
            assert replies[1].headers.get('x-music-core-artists')=='go-postgresql','artist delegated'
            assert replies[1].headers.get('cache-control')=='no-store'
        checks+=1
        return a
    for query in ('','synthetic','STRASSE','Ａlias','PRIVATE ALIAS','Composer','%','_','%_','!literal\\','初音','Ⅻ','no-such-name'):
        for offset,limit in ((0,1),(0,100),(1,2),(100,48)):
            same(params={'query':query,'offset':offset,'limit':limit})
    list_data=same()
    assert list_data['total']==2 and {r['id'] for r in list_data['items']}==set(artists[:2])
    assert same(params={'query':'ALIAS'})['items'][0]['tracks']==1
    assert same(params={'query':'PRIVATE ALIAS'})['total']==0
    for ident in artists[:3]:same(path+'/'+ident)
    # A stored redirect must use the canonical spelling, not the stale alias ID.
    # Startup reconciliation can discard an inconsistent manually fabricated
    # redirect, so install it after startup just as a derived identity update.
    with factory() as db:
        current=db.get(ArtistRedirect,artists[4])
        if current:current.target_id=artists[0]
        else:db.add(ArtistRedirect(source_id=artists[4],target_id=artists[0]))
        db.commit()
    same(path+'/'+artists[4])
    same(path+'/'+artists[3],status=404)
    same(path+'/'+str(uuid4()),status=404)
    same(path+'/bad',status=422,native=False)
    for params in ({'limit':0},{'limit':101},{'offset':-1},{'query':'x'*501},{'limit':'1.5'}):same(params=params,status=422,native=False)
    # Same actor's library permissions are checked afresh, without cached leaks.
    update(ApiToken,digest,library_ids=libraries)
    assert same(params={'query':'PRIVATE ALIAS'})['total']==1
    assert same(path+'/'+artists[0])['tracks']==3
    same(path+'/'+artists[3])
    update(ApiToken,digest,library_ids=[])
    assert same()['total']==0
    same(path+'/'+artists[0],status=404)
    update(ApiToken,digest,library_ids=[libraries[0]],revoked=True)
    same(status=401);same(path+'/'+artists[0],status=401)
    update(ApiToken,digest,revoked=False)
    same(status=401,headers={'Authorization':''});same(status=401,headers={'Authorization':'Basic synthetic'})
    # Status/revision and cover identity changes must invalidate any list cache.
    update(FileAsset,assets[0],status='missing')
    assert same()['total']==0
    same(path+'/'+artists[0]) # detail still includes the available duplicate.
    update(FileAsset,assets[0],status='available')
    update(Library,libraries[0],status='unavailable')
    assert same()['total']==0
    same(path+'/'+artists[0],status=404)
    update(Library,libraries[0],status='available')
    # Preserve the detail contract's one redirect lookup plus artist_assets lookup.
    with factory() as db:
        db.add(ArtistRedirect(source_id=artists[0],target_id=artists[1]));db.commit()
    same(path+'/'+artists[4])
    with factory() as db:db.delete(db.get(ArtistRedirect,artists[0]));db.commit()
    same(path+'/'+artists[4])
    # Compare every page and bounded real detail reads; no media/network reads.
    first=same(params={'limit':100},clients=owners)
    for offset in range(100,first['total'],100):same(params={'limit':100,'offset':offset},clients=owners)
    for row in first['items'][:12]:same(path+'/'+row['id'],clients=owners)
    representative=next(row for row in first['items'] if row['id'] not in artists)
    search=representative['name'][:3]
    for query in (search,'%','_','初音ミク','Cory','Ado'):same(params={'query':query,'limit':50},clients=owners)
    workloads={'list':(path,{'limit':50}),'alias-search':(path,{'query':search,'limit':50}),
               'detail':(path+'/'+representative['id'],None)}
    measurements={}
    for kind,(route,params) in workloads.items():
        for client in owners[:2]:
            for _ in range(10):assert client.get(route,params=params).status_code==200
        samples=[[],[]];cpu_used=[0,0]
        for index in (0,1,1,0):
            before=cpu(processes[index].pid)
            for _ in range(40):
                started=time.perf_counter();r=owners[index].get(route,params=params)
                assert r.status_code==200
                if index==1:assert r.headers.get('x-music-core-artists')=='go-postgresql'
                samples[index].append((time.perf_counter()-started)*1000)
            cpu_used[index]+=cpu(processes[index].pid)-before
        measurements[kind]={label:{'median_ms':round(statistics.median(samples[i]),3),
            'p95_ms':round(sorted(samples[i])[math.ceil(len(samples[i])*.95)-1],3),'trials':80,
            'raw_ms':samples[i],'application_cpu_ms_per_request':round(cpu_used[i]/80,3)} for i,label in enumerate(('python','go'))}
    # Keep the plan diagnostic numeric: no names, paths, query text or IDs.
    import psycopg,re
    plans={}
    with factory() as db:scope=list(db.scalars(select(Library.id)))
    for kind,needle in (('list',''),('alias-search',normalize(search))):
        sql=Path('artist-query.sql').read_text().replace('%','%%')
        arguments=[];values={1:scope,2:needle,3:0,4:50}
        def bind(match):arguments.append(values[int(match.group(1))]);return '%s'
        sql=re.sub(r'\$(\d+)',bind,sql)
        with psycopg.connect(make_url(os.environ['MUSIC_DATABASE_URL']).set(drivername='postgresql').render_as_string(hide_password=False)) as conn:
            plan=conn.execute('EXPLAIN (ANALYZE,FORMAT JSON) '+sql,arguments,prepare=False).fetchone()[0][0]
        def numeric(node):
            result={k:v for k,v in node.items() if k in ('Node Type','Relation Name','Actual Rows','Actual Loops','Actual Total Time','Rows Removed by Filter')}
            result['Plans']=[numeric(child) for child in node.get('Plans',[])]
            return result
        plans[kind]={'execution_ms':plan['Execution Time'],'planning_ms':plan['Planning Time'],'jit':plan.get('JIT',{}).get('Timing',{}),'tree':numeric(plan['Plan'])}
    before_after={}
    if len(owners)>2:
        for kind,(route,params) in workloads.items():
            assert owners[2].get(route,params=params).json()==owners[1].get(route,params=params).json()
            for index in (2,1):
                for _ in range(10):assert owners[index].get(route,params=params).status_code==200
            samples={1:[],2:[]};cpu_used={1:0,2:0}
            for index in (2,1,1,2):
                before=cpu(processes[index].pid)
                for _ in range(40):
                    started=time.perf_counter();response=owners[index].get(route,params=params)
                    assert response.status_code==200 and response.headers.get('x-music-core-artists')=='go-postgresql'
                    samples[index].append((time.perf_counter()-started)*1000)
                cpu_used[index]+=cpu(processes[index].pid)-before
            before_after[kind]={label:{'median_ms':round(statistics.median(samples[i]),3),
                'p95_ms':round(sorted(samples[i])[math.ceil(len(samples[i])*.95)-1],3),'trials':80,
                'raw_ms':samples[i],'application_cpu_ms_per_request':round(cpu_used[i]/80,3)} for i,label in ((2,'before'),(1,'after'))}
    mem={label:memory(p.pid) for label,p in zip(('python','go'),processes)}
    processes[0].terminate();processes[0].wait(timeout=15)
    assert readers[1].get(path).json()['total']==2
    assert readers[1].get(path,params={'query':'ALIAS'}).json()['total']==1
    assert readers[1].get(path+'/'+artists[4]).json()['id']==artists[0]
    update(FileAsset,assets[0],status='missing')
    assert readers[1].get(path).json()['total']==0
    update(FileAsset,assets[0],status='available')
    with ThreadPoolExecutor(max_workers=4) as pool:
        results=list(pool.map(lambda _:readers[1].get(path),range(4)))
    assert all(r.status_code==200 and r.json()['total']==2 for r in results)
    for client in readers+owners:client.close()
    print(json.dumps({'http_contracts_passed':checks,'python_stopped_artists_passed':True,
        'concurrent_reads_passed':4,'full_catalog_pages_matched':True,'artist_total':first['total'],
        'conditions':{'database':'disposable PostgreSQL production clone; synthetic mutations only',
            'transport':'loopback HTTP keep-alive','sequence':'ABBA 40 per block; 80 per implementation/workload',
            'warmup_per_workload':10,'memory':'one observation after list/search/detail reads; PostgreSQL excluded'},
        'http':measurements,'go_before_after':before_after,'query_plans':plans,'process_memory':mem}))
finally:
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try:process.wait(timeout=15)
            except subprocess.TimeoutExpired:process.kill();process.wait()
    for log in logs:log.close()
    engine.dispose()
