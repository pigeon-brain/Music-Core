"""Differential HTTP probe. Run only against a disposable PostgreSQL database.

MUSIC_DATABASE_URL, MUSIC_CORE_TOKEN and GO_CATALOG_BINARY come from the test
runner, never flags or saved output. No original audio is read or modified.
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
from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

import httpx
import psycopg
from psycopg import sql
from sqlalchemy import select
from sqlalchemy.engine import make_url
from core.models import (database, Library, ApiToken, AlbumUserState, CoreUserState,
                         FileAsset, ReleaseTrack, ProviderUserState, ListenEvent)

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def canonical(page):
    # Artist refs have no specified order in the existing DISTINCT query.
    for item in page.get('items', []):
        item['artist_refs'] = sorted(item.get('artist_refs', []), key=lambda a:(a['id'],a['name']))
    return page


def equivalent(before, after):
    before, after = canonical(before), canonical(after)
    if len(before.get('items', [])) != len(after.get('items', [])):
        return False
    for a,b in zip(before.get('items', []),after.get('items', [])):
        # PostgreSQL float8 SUM has no specified input order. Permit only a
        # sub-nanosecond aggregate-duration delta; all other fields stay exact.
        if not math.isclose(a.get('duration',0), b.get('duration',0), rel_tol=0, abs_tol=1e-9):
            return False
        a=dict(a);b=dict(b);a.pop('duration',None);b.pop('duration',None)
        if a!=b:return False
    return {k:v for k,v in before.items() if k!='items'} == {k:v for k,v in after.items() if k!='items'}


def memory(pid):
    values = {line.split(':',1)[0]:float(line.split(':',1)[1].split()[0])/1024
              for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib':values['Rss'], 'uss_mib':values['Private_Clean']+values['Private_Dirty'], 'pss_mib':values['Pss']}


legacy_port, go_port, baseline_port = port(), port(), port()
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
python_log = Path('python-probe-private.log').open('w')
go_log = Path('go-probe-private.log').open('w')
legacy = subprocess.Popen([sys.executable, '-c', launch, str(legacy_port)], env=env, stdout=python_log, stderr=python_log)
candidate = None
baseline = None
baseline_client = None
owner_headers = {'Authorization':'Bearer '+os.environ['MUSIC_CORE_TOKEN']}
read_token = 'test-go-reader-'+uuid4().hex
restricted_token = 'test-go-restricted-'+uuid4().hex
reader = 'go-probe-reader'

try:
    with httpx.Client(base_url=f'http://127.0.0.1:{legacy_port}',headers=owner_headers,timeout=60) as py:
        for _ in range(100):
            try:
                if py.get('/health').status_code == 200: break
            except httpx.TransportError: pass
            if legacy.poll() is not None: raise RuntimeError('Python probe exited')
            time.sleep(.1)
        else: raise RuntimeError('Python probe did not start')
        with factory() as db:
            libraries = list(db.scalars(select(Library.id).order_by(Library.id)))
            db.add(ApiToken(user_id=reader,digest=hashlib.sha256(read_token.encode()).hexdigest(),library_ids=libraries))
            db.add(ApiToken(user_id='go-probe-restricted',digest=hashlib.sha256(restricted_token.encode()).hexdigest(),library_ids=[]))
            samples = db.execute(select(FileAsset.id,ReleaseTrack.recording_id,ReleaseTrack.release_id)
                .join(ReleaseTrack).where(FileAsset.status=='available',FileAsset.catalog_duplicate.is_(False)).limit(4)).all()
            assert samples
            for n,(asset,recording,release) in enumerate(samples):
                db.merge(CoreUserState(user_id=reader,recording_id=recording,values={'favorite':False,'rating':0}))
                db.merge(AlbumUserState(user_id=reader,release_id=release,values={'favorite':False,'rating':0}))
                for instance,count in [('musicbee:test-a',7),('musicbee:test-b',9),('navidrome:test-a',3),('navidrome:test-b',2)]:
                    db.merge(ProviderUserState(instance=instance,user_id=reader,asset_id=asset,
                        values={'imported_play_count':count,'rating':4.5,'favorite':True}))
                db.add(ListenEvent(event_id=str(uuid4()),user_id=reader,recording_id=recording,source='test',
                    session_id='test',played_at='2026-01-01T00:00:00+00:00',listened_seconds=60))
            db.commit()
        candidate = subprocess.Popen([os.environ['GO_CATALOG_BINARY'],'-listen',f'127.0.0.1:{go_port}',
            '-backend',f'http://127.0.0.1:{legacy_port}'],env=env,stdout=go_log,stderr=go_log)
        with httpx.Client(base_url=f'http://127.0.0.1:{go_port}',headers=owner_headers,timeout=60) as go:
            for _ in range(100):
                try:
                    if go.get('/go/health').status_code==200:break
                except httpx.TransportError: pass
                if candidate.poll() is not None:raise RuntimeError('Go probe exited')
                time.sleep(.1)
            else:raise RuntimeError('Go probe did not start')
            if os.environ.get('GO_CATALOG_BASELINE_BINARY'):
                baseline = subprocess.Popen([os.environ['GO_CATALOG_BASELINE_BINARY'],'-listen',f'127.0.0.1:{baseline_port}',
                    '-backend',f'http://127.0.0.1:{legacy_port}'],env=env,stdout=go_log,stderr=go_log)
                baseline_client = httpx.Client(base_url=f'http://127.0.0.1:{baseline_port}',headers=owner_headers,timeout=60)
                for _ in range(100):
                    try:
                        if baseline_client.get('/go/health').status_code==200:break
                    except httpx.TransportError:pass
                    if baseline.poll() is not None:raise RuntimeError('Baseline probe exited')
                    time.sleep(.1)
                else:raise RuntimeError('Baseline probe did not start')
            page = py.get('/api/browse/albums',params={'limit':100,'sort':'title'}).json()
            cases = [{}]
            for sort in ('added','title','artist','random','count','play_count','year','duration','size_bytes','rating','favorite'):
                for descending in ('true','false'):
                    cases.append({'sort':sort,'descending':descending,'limit':11,'offset':7,'seed':'fixed'})
            cases += [{'offset':100000},{'query':'no-match-test-go'},{'favorite':'true'},{'favorite':'false'},
                      {'min_rating':.5},{'min_rating':5},{'limit':1},{'query':'Ａ'},{'query':'%'},{'query':'_'}]
            for album in page['items'][:5]:
                cases.append({'query':album['title'],'limit':2})
                for field,key in [('artists','artist'),('genres','genre'),('formats','format')]:
                    if album.get(field):cases.append({key:album[field][0]})
                if album.get('artist_refs'): cases.append({'artist_id':album['artist_refs'][0]['id']})
                if album.get('year') is not None:cases.append({'year':album['year']})
            if libraries:cases.append({'library_id':libraries[0]})
            checks = 0
            for token in (os.environ['MUSIC_CORE_TOKEN'],read_token,restricted_token):
                headers = {'Authorization':'Bearer '+token}
                for case in cases:
                    a=py.get('/api/browse/albums',params=case,headers=headers)
                    b=go.get('/api/browse/albums',params=case,headers=headers)
                    assert a.status_code==b.status_code==200, f'HTTP mismatch ({a.status_code}/{b.status_code})'
                    assert b.headers.get('x-music-core-catalog')=='go-postgresql', 'unexpected legacy fallback'
                    if not equivalent(a.json(), b.json()):
                        before_items={item['id']:item for item in canonical(a.json()).get('items',[])}
                        after_items={item['id']:item for item in canonical(b.json()).get('items',[])}
                        differences=[]
                        for key in before_items.keys() & after_items.keys():
                            fields=[field for field in before_items[key].keys() | after_items[key].keys()
                                    if before_items[key].get(field)!=after_items[key].get(field)]
                            if fields:
                                differences.append({'fields':fields,'before':before_items[key],'after':after_items[key]})
                        Path('mismatch-summary-private.json').write_text(json.dumps({'case':case,
                            'totals':[a.json().get('total'),b.json().get('total')], 'differences':differences[:2]},ensure_ascii=False))
                        # Save private detail on the disposable test host only.
                        Path('mismatch-private.json').write_text(json.dumps({'case':case,'python':a.json(),'go':b.json()},ensure_ascii=False))
                        raise AssertionError('Album contract differs; private detail saved')
                    checks += 1
            for bad in ({'limit':0},{'min_rating':'NaN'},{'year':10000},{'sort':'bad'}):
                assert go.get('/api/browse/albums',params=bad).status_code==422
            for path in ('/api/browse/albums','/api/status'):
                for headers in ({'Authorization':''},{'Authorization':'Bearer invalid'},
                                {'Authorization':'','X-Forwarded-Host':'localhost','X-Forwarded-For':'100.64.0.1','Tailscale-User-Login':'owner'}):
                    assert go.get(path,headers=headers).status_code==401, 'trusted access bypass'
            with factory() as db:
                db.scalar(select(ApiToken).where(ApiToken.digest==hashlib.sha256(restricted_token.encode()).hexdigest())).revoked=True
                db.commit()
            assert go.get('/api/browse/albums',headers={'Authorization':'Bearer '+restricted_token}).status_code==401

            # A previously valid token must immediately lose withdrawn scope.
            with factory() as db:
                token_row=db.scalar(select(ApiToken).where(ApiToken.digest==hashlib.sha256(read_token.encode()).hexdigest()))
                token_row.library_ids=[];db.commit()
            headers={'Authorization':'Bearer '+read_token}
            a=py.get('/api/browse/albums',headers=headers)
            b=go.get('/api/browse/albums',headers=headers)
            assert equivalent(a.json(),b.json()) and b.json()['total']==0
            checks+=1
            with factory() as db:
                token_row=db.scalar(select(ApiToken).where(ApiToken.digest==hashlib.sha256(read_token.encode()).hexdigest()))
                token_row.library_ids=libraries;db.commit()

            # Preferences must change immediately without catalog regeneration.
            release = samples[0][2]
            with factory() as db:
                state=db.get(AlbumUserState,(reader,release)); state.values={'favorite':True,'rating':.5}; state.version+=1
                db.commit()
            headers={'Authorization':'Bearer '+read_token}
            a=py.get('/api/browse/albums',params={'favorite':'true','sort':'rating'},headers=headers)
            b=go.get('/api/browse/albums',params={'favorite':'true','sort':'rating'},headers=headers)
            assert equivalent(a.json(),b.json());checks+=1

            # Mutating only the disposable DB invalidates the published projection.
            with factory() as db:
                asset=db.get(FileAsset,samples[0][0]); before=asset.status; asset.status='missing'; db.commit()
            a=py.get('/api/browse/albums',params={'sort':'title'})
            b=go.get('/api/browse/albums',params={'sort':'title'})
            assert equivalent(a.json(),b.json());checks+=1
            with factory() as db:
                db.get(FileAsset,samples[0][0]).status=before; db.commit()
            go.get('/api/browse/albums').raise_for_status()
            conditions={'database':'disposable production clone','transport':'same host loopback HTTP keep-alive',
                        'albums':page['total'],'rows':50,'warmups':10,'rounds':'ABBA','trials_per_round':40,
                        'postgresql_memory_included':False,'original_media_read':False}
            plans={}
            parameters=[hashlib.sha256(('1\n'+'\n'.join(sorted(libraries))).encode()).hexdigest(),libraries,'owner','','','','',None,'','',None,None,'',50,0]
            dsn=make_url(os.environ['MUSIC_DATABASE_URL']).set(drivername='postgresql').render_as_string(hide_password=False)
            with psycopg.connect(dsn) as conn:
                conn.execute('SET TRANSACTION READ ONLY')
                alias_collisions = conn.execute('''SELECT count(*) FROM (
                    SELECT rt.release_id,ta.artist_id FROM track_artists ta
                    JOIN file_assets f ON f.id=ta.asset_id
                    JOIN release_tracks rt ON rt.id=f.release_track_id
                    WHERE f.library_id=ANY(%s) AND f.status='available' AND NOT f.catalog_duplicate
                    GROUP BY rt.release_id,ta.artist_id HAVING count(DISTINCT ta.credited_name)>1
                    ) collisions''', (libraries,)).fetchone()[0]
                for sort in ('title','rating','play_count'):
                    source=Path('plan-sql',sort+'.sql')
                    if not source.exists():continue
                    conn.execute('PREPARE go_plan AS '+source.read_text())
                    invocation=sql.SQL('EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) EXECUTE go_plan({})').format(sql.SQL(',').join(map(sql.Literal,parameters)))
                    plans[sort]={}
                    for mode in ('force_generic_plan','force_custom_plan'):
                        conn.execute('SET LOCAL plan_cache_mode='+mode)
                        plan=conn.execute(invocation).fetchone()[0][0]
                        nodes=[]
                        def visit(node):
                            nodes.append({k:node.get(k) for k in ('Node Type','Relation Name','Plan Rows','Actual Total Time','Actual Rows','Actual Loops','Shared Hit Blocks','Shared Read Blocks')})
                            for child in node.get('Plans',[]):visit(child)
                        visit(plan['Plan'])
                        plans[sort][mode]={'execution_ms':plan['Execution Time'],'planning_ms':plan['Planning Time'],
                            'jit':plan.get('JIT'),'estimated_cost':plan['Plan'].get('Total Cost'),
                            'slowest_nodes':sorted(nodes,key=lambda n:n['Actual Total Time']*n['Actual Loops'],reverse=True)[:10], 'nodes':nodes}
                    conn.execute('DEALLOCATE go_plan')
            fixture=Path('plan-sql/ranking-fixture.sql')
            fixture_checked=False
            if fixture.exists():
                with psycopg.connect(dsn,autocommit=True) as conn:
                    conn.execute(fixture.read_text(),prepare=False)
                fixture_checked=True
            result={}
            before_after={}
            for sort in ('title','rating','play_count'):
                params={'sort':sort,'limit':50};timings={'python':[],'go':[]}
                for client in (py,go):
                    for _ in range(10):client.get('/api/browse/albums',params=params).raise_for_status()
                for name,client in [('python',py),('go',go),('go',go),('python',py)]:
                    for _ in range(40):
                        start=time.perf_counter();r=client.get('/api/browse/albums',params=params);r.raise_for_status()
                        timings[name].append((time.perf_counter()-start)*1000)
                result[sort]={name:{'median_ms':round(statistics.median(v),3),'p95_ms':round(sorted(v)[math.ceil(.95*len(v))-1],3),
                                  'raw_ms':v} for name,v in timings.items()}
                if baseline_client:
                    old=canonical(baseline_client.get('/api/browse/albums',params=params).json())
                    new=canonical(go.get('/api/browse/albums',params=params).json())
                    assert equivalent(old,new),'Before/after album response differs'
                    timings={'before':[],'after':[]}
                    for client in (baseline_client,go):
                        for _ in range(10):client.get('/api/browse/albums',params=params).raise_for_status()
                    for name,client in [('before',baseline_client),('after',go),('after',go),('before',baseline_client)]:
                        for _ in range(40):
                            start=time.perf_counter();r=client.get('/api/browse/albums',params=params);r.raise_for_status()
                            timings[name].append((time.perf_counter()-start)*1000)
                    before_after[sort]={name:{'median_ms':round(statistics.median(v),3),'p95_ms':round(sorted(v)[math.ceil(.95*len(v))-1],3),
                                             'raw_ms':v} for name,v in timings.items()}
            resources={'python':memory(legacy.pid),'go':memory(candidate.pid)}
            if baseline:resources['go_before']=memory(baseline.pid)
            resources['combined']={k:resources['python'][k]+resources['go'][k] for k in resources['python']}
            # Warm Go reads remain independent of the indexing bridge process.
            py.post('/api/browse/album-projection').raise_for_status()
            owner_scope=hashlib.sha256(('1\n'+'\n'.join(sorted(libraries))).encode()).hexdigest()
            def projection_snapshot():
                with psycopg.connect(dsn) as conn:
                    rows=conn.execute('''SELECT release_id,payload,title_key,artist_key,search_text,
                        genres,artist_ids,artist_names FROM album_projection_items WHERE scope_id=%s''',(owner_scope,)).fetchall()
                return {row[0]:row[1:] for row in rows}
            expected_projection=projection_snapshot()
            independent_expected = {}
            for sort in ('title','rating','play_count'):
                independent_expected[sort] = canonical(py.get('/api/browse/albums',params={'sort':sort}).json())
            legacy.terminate();legacy.wait(timeout=10)
            for sort in ('title','rating','play_count'):
                response=go.get('/api/browse/albums',params={'sort':sort})
                assert response.status_code==200 and response.headers.get('x-music-core-catalog')=='go-postgresql'
            # Delete only rebuildable summaries in the disposable clone. With
            # Python stopped, neither cold scope publication nor revision refresh
            # can silently succeed via the compatibility proxy.
            with psycopg.connect(dsn,autocommit=True) as conn:
                conn.execute('DELETE FROM album_projection_scopes')
            start=time.perf_counter()
            for sort,expected in independent_expected.items():
                response=go.get('/api/browse/albums',params={'sort':sort})
                assert response.status_code==200 and response.headers.get('x-music-core-catalog')=='go-postgresql'
                assert equivalent(response.json(),expected), 'Cold Go projection differs'
            cold_ms=(time.perf_counter()-start)*1000
            actual_projection=projection_snapshot()
            assert expected_projection.keys()==actual_projection.keys()
            for key,expected in expected_projection.items():
                actual=actual_projection[key]
                if not equivalent({'items':[expected[0]]},{'items':[actual[0]]}) or expected[1:]!=actual[1:]:
                    Path('projection-mismatch-private.json').write_text(json.dumps({'before':expected,'after':actual},ensure_ascii=False))
                    raise AssertionError('Full Go projection differs; private detail saved')
            with psycopg.connect(dsn,autocommit=True) as conn:
                conn.execute('DELETE FROM album_projection_scopes')
            with ThreadPoolExecutor(max_workers=4) as threads:
                responses=list(threads.map(lambda _:go.get('/api/browse/albums',params={'sort':'title'}),range(4)))
            assert all(r.status_code==200 and r.headers.get('x-music-core-catalog')=='go-postgresql'
                       and equivalent(r.json(),independent_expected['title']) for r in responses)
            with psycopg.connect(dsn,autocommit=True) as conn:
                conn.execute('UPDATE libraries SET catalog_revision=catalog_revision+1')
            response=go.get('/api/browse/albums',params={'sort':'title'})
            assert response.status_code==200 and equivalent(response.json(),independent_expected['title'])
            assert response.headers.get('x-music-core-catalog')=='go-postgresql'
            print(json.dumps({'equivalent_responses':checks,'auth_checks_passed':True,'live_preferences':True,
                'revision_invalidation':True,'live_permission_withdrawal':True,
                'warm_reads_without_python':True,'cold_and_revision_without_python':True,
                'cold_rebuild_three_pages_ms':round(cold_ms,3),'artist_alias_collision_groups':alias_collisions,'conditions':conditions,
                'full_projection_equivalent_albums':len(actual_projection),'concurrent_cold_requests_without_python':4,
                'http':result,'before_after':before_after,'ranking_fixture_passed':fixture_checked,
                'resources_mib':resources,'query_plans':plans},ensure_ascii=False))
finally:
    if baseline_client:baseline_client.close()
    for process in (baseline,candidate,legacy):
        if process is not None and process.poll() is None:
            process.terminate()
            try:process.wait(timeout=10)
            except subprocess.TimeoutExpired:process.kill();process.wait()
    python_log.close();go_log.close();engine.dispose()
