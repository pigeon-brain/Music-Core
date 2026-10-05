"""Linux HTTP/permission/lease and byte-integrity probe, disposable DB only.

Only generated files beneath the runner's temporary working directory are read
or changed. Existing library originals are never opened by this probe.
"""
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
import wave

import httpx
from sqlalchemy.engine import make_url
from core.media import issue_ticket
from core.models import database, Library, Release, Recording, ReleaseTrack, FileAsset, ApiToken, PlaybackSession
from core.scanner import root_identity

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
original_root = stage / 'synthetic-originals'
original_root.mkdir()
name = original_root / 'sample.wav'
with wave.open(str(name), 'wb') as output:
    output.setparams((2, 2, 44100, 0, 'NONE', 'not compressed'))
    output.writeframes(bytes(range(256)) * 32768)
original = name.read_bytes()
original_hash = hashlib.sha256(original).hexdigest()
stat = name.stat()
large = original_root / 'large.wav'
with large.open('wb') as output:
    output.write(original[:44])
    output.truncate(128 * 1024 * 1024)
large_stat = large.stat()
library, release, recording, track, asset, big_asset, session = [str(uuid4()) for _ in range(7)]
token = 'synthetic-reader-' + uuid4().hex
digest = hashlib.sha256(token.encode()).hexdigest()
owner_digest = hashlib.sha256(os.environ['MUSIC_CORE_TOKEN'].encode()).hexdigest()
with factory() as db:
    db.add(Library(id=library, name='Synthetic media', root=str(original_root), root_identity=root_identity(original_root), status='available'))
    db.flush()
    db.add(Release(id=release, library_id=library, grouping_key='synthetic-media', title='Synthetic media'))
    db.add(Recording(id=recording))
    db.flush()
    db.add(ReleaseTrack(id=track, release_id=release, recording_id=recording))
    db.flush()
    for ident, path, info, content_hash in [(asset, name, stat, original_hash), (big_asset, large, large_stat, 'synthetic-large')]:
        db.add(FileAsset(id=ident, library_id=library, release_track_id=track, relative_path=path.name,
            size=str(info.st_size), mtime_ns=str(info.st_mtime_ns), content_hash=content_hash,
            status='available', tags={'title':'Synthetic original','codec':'WAV'}, raw_tags={}, search_text='synthetic'))
    db.add(ApiToken(user_id='synthetic-media-reader', digest=digest, library_ids=[library]))
    db.add(PlaybackSession(id=session, owner_id='owner', name='Synthetic media', queue=[
        {'id':'current-entry','asset_id':asset}, {'id':'pending-entry','asset_id':big_asset}],
        current_entry_id='current-entry', playback_id='synthetic-playback', desired_state='playing',
        output_generation=3, lease_digest='synthetic-lease', lease_until=time.time()+600, version=7, transport_revision=5))
    db.commit()

def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]

def memory(pid):
    values = {line.split(':',1)[0]:float(line.split(':',1)[1].split()[0])/1024
        for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib':values['Rss'],'uss_mib':values['Private_Clean']+values['Private_Dirty']}

def cpu(pid):
    fields = Path(f'/proc/{pid}/stat').read_text().rsplit(') ',1)[1].split()
    return (int(fields[11])+int(fields[12]))*1000/os.sysconf('SC_CLK_TCK')

def stats(samples):
    return {'median_ms':round(statistics.median(samples),3),
        'p95_ms':round(sorted(samples)[math.ceil(.95*len(samples))-1],3),'trials':len(samples)}

def update(model, ident, **values):
    with factory() as db:
        row = db.get(model, ident)
        for key, value in values.items():setattr(row,key,value)
        db.commit()

ports = [port(),port()]
env = dict(os.environ, MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0',
    MUSIC_ARTWORK_PRECACHE='false', MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
launch = """
from dataclasses import replace
from core.settings import Settings
from core.api import create_app
import uvicorn,sys
s=replace(Settings.from_env(),local_origins=[],tailscale_origins=[])
uvicorn.run(create_app(s),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')
"""
logs = [Path(label+'-media-private.log').open('w') for label in ('python','go')]
processes = []
checks = 0
try:
    processes.append(subprocess.Popen([sys.executable,'-c',launch,str(ports[0])],env=env,stdout=logs[0],stderr=logs[0]))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'],'-listen',f'127.0.0.1:{ports[1]}',
        '-backend',f'http://127.0.0.1:{ports[0]}'],env=env,stdout=logs[1],stderr=logs[1]))
    owner = {'Authorization':'Bearer '+os.environ['MUSIC_CORE_TOKEN']}
    with httpx.Client(base_url=f'http://127.0.0.1:{ports[0]}',headers=owner,timeout=30) as py, \
         httpx.Client(base_url=f'http://127.0.0.1:{ports[1]}',headers=owner,timeout=30) as go:
        for client, path, process in zip((py,go),('/health','/go/health'),processes):
            for _ in range(100):
                try:
                    if client.get(path).status_code==200:break
                except httpx.TransportError:pass
                if process.poll() is not None:raise RuntimeError('media probe exited during startup')
                time.sleep(.1)
            else:raise RuntimeError('media probe did not start')
        direct = f'/api/assets/{asset}/stream'
        def compare(path=direct, method='GET', headers=None, status=200):
            global checks
            a,b = [client.request(method,path,headers=headers) for client in (py,go)]
            assert a.status_code==b.status_code==status, f'media status {a.status_code}/{b.status_code}, expected {status}'
            json_response=a.headers.get('content-type','').startswith('application/json')
            if json_response:
                if method!='HEAD':assert a.json()==b.json(), 'media JSON contract differs'
                assert b.headers.get('cache-control')=='no-store'  # Deliberate protection for ticket/error JSON.
            else:
                assert a.content==b.content, 'media response bytes differ'
            if status in (200,206):
                assert b.headers.get('x-music-core-media')=='go-postgresql', 'media silently delegated'
            for key in ('content-type','content-length','content-range','etag','last-modified','accept-ranges','cache-control','referrer-policy'):
                if json_response and key in ('content-length','cache-control'):continue
                assert a.headers.get(key)==b.headers.get(key), f'media header {key} differs'
            checks += 1
            return a,b
        a,b = compare()
        assert hashlib.sha256(b.content).hexdigest()==original_hash
        for method in ('GET','HEAD'):
            for header,status in [('bytes=0-262143',206),('bytes=-17',206),('bytes=0-0',206),
                ('bytes=0-',206),('bad',400),('bytes=',400),('items=0-1',400),
                ('bytes=999999999-',416),('bytes=0-1,999999999-',416),('bytes=9-2',400)]:
                compare(method=method,headers={'Range':header},status=status)
            compare(method=method,headers={'Range':'bytes=0-2','If-Range':a.headers['etag']},status=206)
            compare(method=method,headers={'Range':'bytes=0-2','If-Range':'"wrong"'})
            compare(method=method,headers={'If-None-Match':a.headers['etag']})
        issue = f'/api/assets/{asset}/playback-ticket'
        tickets=[]
        for client in (py,go):
            response=client.post(issue,headers={'Authorization':'Bearer '+token})
            assert response.status_code==200
            data=response.json()
            assert data['expires_in']==21600 and data['transport']=='browser-original' and data['dsp'] is False
            tickets.append(data['url'])
            checks += 1
        for link in tickets:compare(link,headers={'Authorization':''})
        invalid = issue_ticket(os.environ['MUSIC_CORE_TOKEN'],asset,digest,ttl=-1)
        compare(f'/api/media/{asset}?ticket={invalid}',status=401)
        valid = issue_ticket(os.environ['MUSIC_CORE_TOKEN'],asset,digest)
        link = f'/api/media/{asset}?ticket={valid}'
        compare(link,headers={'Authorization':''})
        with factory() as db:
            row=db.query(ApiToken).filter_by(digest=digest).one();row.library_ids=[];db.commit()
        compare(link,status=403)
        compare(headers={'Authorization':'Bearer '+token},status=404)
        with factory() as db:
            row=db.query(ApiToken).filter_by(digest=digest).one();row.library_ids=[library];row.revoked=True;db.commit()
        compare(link,status=403)
        compare(headers={'Authorization':'Bearer '+token},status=401)
        with factory() as db:
            db.query(ApiToken).filter_by(digest=digest).one().revoked=False;db.commit()
        active = {'session':session,'generation':3,'playback':'synthetic-playback'}
        pending = {'session':session,'generation':3,'v':7,'t':5,'from':'synthetic-playback',
            'entry':'pending-entry','exp':time.time()+90}
        def bound(binding, ident=asset, status=200):
            ticket=issue_ticket(os.environ['MUSIC_CORE_TOKEN'],ident,owner_digest,playback=binding)
            # Use HEAD for the large preloaded original; do not consume 128MiB.
            compare(f'/api/media/{ident}?ticket={ticket}',method='HEAD' if status==200 else 'GET',status=status)
        bound(active)
        bound(pending,big_asset)
        for changed in ({'generation':4},{'playback':'wrong'},{'session':'missing'}):bound(dict(active,**changed),status=409)
        for changed in ({'generation':4},{'v':8},{'t':6},{'from':'wrong'},{'entry':'missing'},{'exp':time.time()-1}):
            bound(dict(pending,**changed),big_asset,status=409)
        update(PlaybackSession,session,desired_state='paused')
        bound(active)
        bound(pending,big_asset,status=409)
        update(PlaybackSession,session,desired_state='playing',lease_until=time.time()-1)
        bound(active,status=409)
        update(PlaybackSession,session,lease_until=time.time()+600)
        revision=issue_ticket(os.environ['MUSIC_CORE_TOKEN'],asset,owner_digest,revision=original_hash)
        compare(f'/api/media/{asset}?ticket={revision}')
        wrong=issue_ticket(os.environ['MUSIC_CORE_TOKEN'],asset,owner_digest,revision='wrong')
        compare(f'/api/media/{asset}?ticket={wrong}',status=409)
        for state in ('missing','unavailable'):
            update(FileAsset,asset,status=state);compare(status=409)
        update(FileAsset,asset,status='available')
        for state in ('not_scanned','unavailable'):
            update(Library,library,status=state);compare(status=409)
        update(Library,library,status='available')
        identity=root_identity(original_root)
        update(Library,library,root_identity='changed');compare(status=409)
        update(Library,library,root_identity=identity)
        for relative in ('../sample.wav','absent.wav'):
            update(FileAsset,asset,relative_path=relative);compare(status=409)
        update(FileAsset,asset,relative_path=name.name)
        os.symlink(name.name, original_root/'link.wav')
        update(FileAsset,asset,relative_path='link.wav');compare(status=409)
        update(FileAsset,asset,relative_path=name.name)
        os.utime(name,ns=(stat.st_atime_ns,stat.st_mtime_ns+1000000))
        compare(status=409)
        compare(f'/api/media/{asset}?ticket={revision}',status=409)
        os.utime(name,ns=(stat.st_atime_ns,stat.st_mtime_ns))
        # Abort an original transfer repeatedly, then verify normal requests and
        # a pool-limited HEAD remain responsive. No original is loaded whole.
        for _ in range(8):
            with go.stream('GET',f'/api/assets/{big_asset}/stream') as response:
                assert response.status_code==200
                next(response.iter_bytes(chunk_size=4096))
        compare(method='HEAD')
        timings={}
        actors=[('python',py,processes[0]),('go',go,processes[1])]
        for label,method,path,extra in [('range_256k','GET',direct,{'Range':'bytes=0-262143'}),
            ('head','HEAD',direct,{}),('ticket','POST',issue,{})]:
            samples={name:[] for name,_,_ in actors};used={name:0 for name,_,_ in actors}
            for _,client,_ in actors:
                for _ in range(10):client.request(method,path,headers=extra).raise_for_status()
            for actor in [actors[0],actors[1],actors[1],actors[0]]:
                actor_name,client,process=actor;start_cpu=cpu(process.pid)
                for _ in range(20):
                    start=time.perf_counter();response=client.request(method,path,headers=extra)
                    samples[actor_name].append((time.perf_counter()-start)*1000)
                    response.raise_for_status()
                used[actor_name]+=cpu(process.pid)-start_cpu
            timings[label]={name:dict(stats(values),app_cpu_ms_per_request=round(used[name]/len(values),3)) for name,values in samples.items()}
        resources={name:memory(process.pid) for name,_,process in actors}
        processes[0].terminate();processes[0].wait(timeout=15)
        response=go.get(direct,headers={'Range':'bytes=0-262143'})
        assert response.status_code==206 and response.content==original[:262144]
        assert response.headers.get('x-music-core-media')=='go-postgresql'
        print(json.dumps({'http_contract_checks':checks,'original_sha256_match':True,
            'cross_language_tickets':True,'revocation_and_lease_checked':True,
            'cancelled_transfers':8,'python_stopped_original_passed':True,'http':timings,'resources':resources}))
finally:
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try:process.wait(timeout=15)
            except subprocess.TimeoutExpired:process.kill();process.wait(timeout=5)
    for log in logs:log.close()
    engine.dispose()
