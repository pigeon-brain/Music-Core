"""Track HTTP differential/benchmark; disposable PostgreSQL only, no audio IO."""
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
from core.models import database, Library, ApiToken, CoreUserState

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])

def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]

def memory(pid):
    values = {line.split(':', 1)[0]:float(line.split(':', 1)[1].split()[0])/1024
              for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib':values['Rss'], 'uss_mib':values['Private_Clean']+values['Private_Dirty']}

def cpu(pid):
    fields = Path(f'/proc/{pid}/stat').read_text().rsplit(') ', 1)[1].split()
    return (int(fields[11])+int(fields[12]))*1000/os.sysconf('SC_CLK_TCK')

def stats(values):
    return {'median_ms':round(statistics.median(values), 3),
            'p95_ms':round(sorted(values)[math.ceil(.95*len(values))-1], 3), 'trials':len(values)}

ports = [port(), port(), port()]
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
logs = [Path(name+'-probe-private.log').open('w') for name in ('python', 'go', 'before')]
processes = []
headers = {'Authorization':'Bearer '+os.environ['MUSIC_CORE_TOKEN']}
reader = 'go-track-reader'
token = 'track-reader-'+uuid4().hex
checks = 0
try:
    processes.append(subprocess.Popen([sys.executable, '-c', launch, str(ports[0])], env=env, stdout=logs[0], stderr=logs[0]))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'], '-listen', f'127.0.0.1:{ports[1]}',
                                      '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=logs[1], stderr=logs[1]))
    baseline_binary = os.environ.get('GO_TRACKS_BASELINE_BINARY')
    if baseline_binary:
        processes.append(subprocess.Popen([baseline_binary, '-listen', f'127.0.0.1:{ports[2]}',
                      '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=logs[2], stderr=logs[2]))
    with httpx.Client(base_url=f'http://127.0.0.1:{ports[0]}', headers=headers, timeout=60) as py, \
         httpx.Client(base_url=f'http://127.0.0.1:{ports[1]}', headers=headers, timeout=60) as go, \
         httpx.Client(base_url=f'http://127.0.0.1:{ports[2]}', headers=headers, timeout=60) as before:
        clients = (py, go, before) if baseline_binary else (py, go)
        for client, path, process in zip(clients, ('/health', '/go/health', '/go/health'), processes):
            for _ in range(100):
                try:
                    if client.get(path).status_code == 200:break
                except httpx.TransportError:pass
                if process.poll() is not None:raise RuntimeError('probe exited during startup')
                time.sleep(.1)
            else:raise RuntimeError('probe did not start')
        with factory() as db:
            libraries = list(db.scalars(select(Library.id).order_by(Library.id)))
            db.add(ApiToken(user_id=reader, digest=hashlib.sha256(token.encode()).hexdigest(), library_ids=libraries))
            db.commit()
        def compare(body, authorization=None, status=200):
            global checks
            kwargs = {'json':body}
            if authorization is not None:kwargs['headers']={'Authorization':authorization}
            a, b = py.post('/api/catalog/query', **kwargs), go.post('/api/catalog/query', **kwargs)
            assert a.status_code == b.status_code == status, f'track HTTP {a.status_code}/{b.status_code}, expected {status}'
            if baseline_binary:
                baseline_response = before.post('/api/catalog/query', **kwargs)
                assert baseline_response.status_code == status, 'baseline status differs'
                if status == 200:
                    assert baseline_response.headers.get('x-music-core-catalog') == 'go-postgresql'
                    assert baseline_response.json() == a.json(), 'baseline contract differs'
            if status == 200:
                assert b.headers.get('x-music-core-catalog') == 'go-postgresql', 'track route fell back to Python'
                if a.json() != b.json():
                    Path('tracks-mismatch-private.json').write_text(json.dumps({'request':body, 'python':a.json(), 'go':b.json()}, ensure_ascii=False))
                    raise AssertionError('Track contract differs; private detail saved')
            elif status == 403:assert a.json() == b.json()
            checks += 1
            return a.json()
        sample = compare({'limit':10})
        cases = [{}, {'offset':100000}, {'query':'%_'}, {'query':'Ａ'}, {'include_unavailable':False}, {'limit':1}]
        for sort in ('title', 'artist', 'album', 'year', 'added_at', 'play_count', 'total_play_count'):
            for direction in (False, True):cases.append({'sort_by':sort, 'descending':direction, 'limit':19, 'offset':3})
        for item in sample['items'][:3]:
            cases += [{'asset_ids':[item['id'],item['id']]}, {'release_id':item['release_id']}, {'query':item['metadata']['title']}]
            names = item['metadata'].get('artist', [])
            if isinstance(names, str):names = [names]
            for name in names[:2]:
                cases.append({'artist_name':name})
            for ident in item['metadata'].get('artist_ids', [])[:2]:
                cases.append({'artist_id':ident})
        def condition(field, op, value=None):
            return {'kind':'condition', 'field':field, 'op':op, 'value':value}
        for field, value in [('genre','game'), ('artist','miku'), ('codec','flac'), ('user.mood','calm')]:
            for op in ('eq','ne','contains','not_contains','exists','missing'):
                cases.append({'rule':condition(field,op,value)})
        for field in ('year','duration','rating','play_count','total_play_count','imported_play_count','musicbee_play_count','navidrome_play_count'):
            for op in ('gte','lt','exists','missing'):
                cases.append({'rule':condition(field,op,1)})
        for flag in (True, False):cases.append({'rule':condition('favorite','eq',flag)})
        cases += [{'rule':{'kind':'not','children':[condition('genre','eq','unknown')]}},
                  {'rule':{'kind':'all','children':[condition('duration','gt',0),
                     {'kind':'any','children':[condition('favorite','eq',False),condition('rating','missing')]}]}}]
        for actor in (headers['Authorization'], 'Bearer '+token):
            for case in cases:compare(case, actor)
        for bad in ({'limit':0}, {'unknown':1}, {'sort_by':'bad'}, {'rule':condition('unknown','eq',1)}):
            compare(bad,status=422)
        for auth in ('', 'Bearer invalid'):compare({},auth,401)
        compare({'library_ids':['not-authorized']},'Bearer '+token,403)
        # Full dataset and all metadata, not only the representative page.
        full = 0
        for offset in range(0,sample['total'],5000):
            full += len(compare({'limit':5000,'offset':offset})['items'])
        selected = sample['items'][0]
        with factory() as db:
            db.add(CoreUserState(user_id=reader, recording_id=selected['recording_id'], values={'favorite':False,'rating':0}, version=1))
            db.commit()
        compare({'asset_ids':[selected['id']]},'Bearer '+token)
        with factory() as db:
            row = db.scalar(select(ApiToken).where(ApiToken.digest==hashlib.sha256(token.encode()).hexdigest()))
            row.library_ids=[];db.commit()
        assert compare({},'Bearer '+token)['total']==0
        with factory() as db:
            row = db.scalar(select(ApiToken).where(ApiToken.digest==hashlib.sha256(token.encode()).hexdigest()))
            row.revoked=True;db.commit()
        compare({},'Bearer '+token,401)
        def benchmark(actors):
            timings = {}
            for sort in ('title','year','total_play_count'):
                body={'sort_by':sort,'limit':100}
                compare(body)
                expected = go.post('/api/catalog/query', json=body).json()
                samples={name:[] for name, _, _ in actors}
                used_cpu={name:0 for name, _, _ in actors}
                for name, client, process in actors:
                    response = client.post('/api/catalog/query',json=body)
                    response.raise_for_status()
                    assert response.json()==expected, 'benchmark implementations differ'
                    for _ in range(10):client.post('/api/catalog/query',json=body).raise_for_status()
                for name,client,process in [actors[0],actors[1],actors[1],actors[0]]:
                    start_cpu=cpu(process.pid)
                    for _ in range(40):
                        start=time.perf_counter();response=client.post('/api/catalog/query',json=body);response.raise_for_status()
                        samples[name].append((time.perf_counter()-start)*1000)
                    used_cpu[name]+=cpu(process.pid)-start_cpu
                timings[sort]={name:{**stats(values),'application_cpu_ms_per_request':round(used_cpu[name]/len(values),3)}
                               for name,values in samples.items()}
            return timings
        timings=benchmark([('python',py,processes[0]),('go',go,processes[1])])
        baseline_timings=benchmark([('before',before,processes[2]),('go',go,processes[1])]) if baseline_binary else {}
        resources={name:memory(p.pid) for name,p in zip(('python','go','before'),processes)}
        expected=py.post('/api/catalog/query',json={'limit':100}).json()
        processes[0].terminate();processes[0].wait(timeout=10)
        response=go.post('/api/catalog/query',json={'limit':100})
        assert response.status_code==200 and response.json()==expected
        assert response.headers.get('x-music-core-catalog')=='go-postgresql'
        print(json.dumps({'track_equivalent_responses':checks, 'full_track_items_compared':full,
            'baseline_contract_responses':checks if baseline_binary else 0,
            'track_reads_without_python':True,'permission_withdrawal_and_revocation':True,'live_preferences':True,
            'http':timings,'go_optimization_http':baseline_timings,'resources_mib':resources,'conditions':{'database':'disposable production clone',
            'audio_io':False,'transport':'same host loopback keep-alive','page_rows':100,'warmups':10,
            'order':'ABBA','trials_per_implementation':80,'postgresql_memory_included':False,
            'cpu_scope':'application user+system ticks; PostgreSQL excluded','cpu_resolution_ms':1000/os.sysconf('SC_CLK_TCK')}}))
finally:
    for process in processes:
        if process.poll() is None:
            process.terminate()
            try:process.wait(timeout=10)
            except subprocess.TimeoutExpired:process.kill();process.wait()
    for log in logs:log.close()
    engine.dispose()
