"""Playlist HTTP contracts, atomic writes and matched workloads; disposable PG only."""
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
from uuid import UUID, uuid4

import httpx
from sqlalchemy import delete, select
from sqlalchemy.engine import make_url
from core.api import PlaylistInput
from core.models import (database, Library, Release, Recording, ReleaseTrack,
                         FileAsset, ApiToken, Playlist, ArtistIndex, CoreUserState)
from core import catalog_index

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
users = ['synthetic-playlists-main', 'synthetic-playlists-foreign',
         'synthetic-playlists-python', 'synthetic-playlists-go']
tokens = ['synthetic-playlists-' + uuid4().hex for _ in users]
digests = [hashlib.sha256(value.encode()).hexdigest() for value in tokens]
libraries, releases = [[str(uuid4()) for _ in range(2)] for _ in range(2)]
assets = [str(uuid4()) for _ in range(132)]
ident, foreign = str(uuid4()), str(uuid4())
static_entries = [assets[2], assets[0], assets[2], assets[127], assets[128]]
rule = {'kind': 'condition', 'field': 'title', 'op': 'exists'}
smart_body = dict(name=' Synthetic SMART 音楽 ', rule=rule, limit=100)
static_body = dict(name=' Synthetic STATIC 音楽 ', kind='STATIC', entries=static_entries, limit=1)

with factory() as db:
    for index in range(2):
        db.add(Library(id=libraries[index], name='Synthetic playlist library',
            root=str(stage / f'playlist-no-audio-{index}'), root_identity='synthetic', status='available'))
    db.flush()
    for index in range(2):
        db.add(Release(id=releases[index], library_id=libraries[index],
            grouping_key='synthetic-playlists', title='Synthetic playlist album'))
    db.flush()
    for index, asset in enumerate(assets):
        recording, track = str(uuid4()), str(uuid4())
        library = 1 if index == 131 else 0
        db.add(Recording(id=recording)); db.flush()
        db.add(ReleaseTrack(id=track, release_id=releases[library], recording_id=recording)); db.flush()
        tags = dict(title=f'Synthetic {index:03d}', artist=['Synthetic artist '+str(index % 3)],
            album='Synthetic album '+str(index % 4), year=2000 + index % 20,
            genre='included' if index % 2 else 'excluded', duration=30.5 + index, codec='flac')
        if index == 129:
            tags.update(title=None, artist=None, album=None, year=None, genre=None)
        if index == 130:
            tags.update(year=None, genre=None)
        # Large integers in unrestricted metadata must survive static hydration.
        tags['synthetic_integer'] = 9007199254740993
        db.add(FileAsset(id=asset, library_id=libraries[library], release_track_id=track,
            relative_path=f'no-audio-{index}.flac', size='0', mtime_ns='0', content_hash='synthetic',
            status='missing' if index == 127 else 'available', catalog_duplicate=index == 128,
            tags=tags, raw_tags={}, search_text=f'synthetic {index:03d}', added_at='2020-01-01T00:00:00+00:00'))
        db.flush()
        db.add(ArtistIndex(asset_id=asset, source_hash='s'*64, values={'artist_credits': []},
            file_credits={}, override=[], version=1))
        for user in users:
            db.add(CoreUserState(user_id=user, recording_id=recording,
                values={'favorite': index % 2 == 0, 'rating': (index % 11) / 2}, version=1))
    for user, digest in zip(users, digests):
        db.add(ApiToken(user_id=user, digest=digest, library_ids=[libraries[0]]))
    db.add(Playlist(id=foreign, owner_id=users[1], name='Synthetic foreign', kind='STATIC',
        rule=None, entries=[], sort_by='title', limit=100, version=1))
    db.commit()


def reset(body=static_body, version=7):
    parsed = PlaylistInput.model_validate(body)
    with factory() as db:
        db.execute(delete(Playlist).where(Playlist.owner_id == users[0]))
        db.add(Playlist(id=ident, owner_id=users[0], name=parsed.name.strip(), kind=parsed.kind,
            rule=parsed.rule.model_dump() if parsed.rule else None, entries=parsed.entries,
            sort_by=parsed.sort_by, limit=parsed.limit, version=version))
        db.commit()


def token_update(**fields):
    with factory() as db:
        row = db.scalar(select(ApiToken).where(ApiToken.digest == digests[0]))
        for key, value in fields.items(): setattr(row, key, value)
        db.commit()


def stored(playlist_id):
    with factory() as db:
        row = db.get(Playlist, playlist_id)
        return None if row is None else dict(id=row.id, name=row.name, kind=row.kind, rule=row.rule,
            entries=row.entries, sort_by=row.sort_by, limit=row.limit, version=row.version, owner='core')


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0)); return sock.getsockname()[1]


def cpu(pid):
    fields = Path(f'/proc/{pid}/stat').read_text().rsplit(') ', 1)[1].split()
    return (int(fields[11]) + int(fields[12])) * 1000 / os.sysconf('SC_CLK_TCK')


def memory(pid):
    rows = {line.split(':', 1)[0]: float(line.split(':', 1)[1].split()[0]) / 1024
        for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib': rows['Rss'], 'uss_mib': rows['Private_Clean'] + rows['Private_Dirty']}


def stats(values):
    return {'median_ms': round(statistics.median(values), 3),
        'p95_ms': round(sorted(values)[math.ceil(len(values) * .95) - 1], 3),
        'trials': len(values), 'raw_ms': values}


launch = """
from dataclasses import replace
from core.settings import Settings
from core.api import create_app
import uvicorn,sys
uvicorn.run(create_app(replace(Settings.from_env(),local_origins=[],tailscale_origins=[])),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')
"""
ports = [port(), port()]
baseline_binary = os.environ.get('GO_PLAYLISTS_BASELINE_BINARY')
if baseline_binary: ports.append(port())
env = dict(os.environ, MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0',
    MUSIC_ARTWORK_PRECACHE='false', MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
logs = [Path(label + '-playlists-private.log').open('w') for label in ('python', 'go', 'before')[:len(ports)]]
processes, clients, measured = [], [], []
checks, races = 0, 0
try:
    processes.append(subprocess.Popen([sys.executable, '-c', launch, str(ports[0])],
        env=env, stdout=logs[0], stderr=logs[0]))
    for index, binary in enumerate([os.environ['GO_CATALOG_BINARY']] + ([baseline_binary] if baseline_binary else []), 1):
        processes.append(subprocess.Popen([binary, '-listen', f'127.0.0.1:{ports[index]}',
            '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=logs[index], stderr=logs[index]))
    clients = [httpx.Client(base_url=f'http://127.0.0.1:{p}',
        headers={'Authorization': 'Bearer ' + tokens[0]}, timeout=60) for p in ports]
    py, go = clients[:2]
    for client, path, process in zip(clients, ('/health', '/go/health', '/go/health'), processes):
        for _ in range(100):
            try:
                if client.get(path).status_code == 200: break
            except httpx.TransportError: pass
            assert process.poll() is None, 'playlist probe startup failed'
            time.sleep(.1)
        else: raise RuntimeError('playlist probe startup timeout')
    path = f'/api/playlists/{ident}'

    def native(response):
        assert response.headers.get('x-music-core-playlists') == 'go-postgresql', 'playlist unexpectedly delegated'
        assert response.headers.get('cache-control') == 'no-store'

    def same(target, method='GET', body=None, status=200, prepare=None, headers=None):
        global checks
        results = []
        for client in (py, go):
            if prepare: prepare()
            results.append(client.request(method, target, json=body, headers=headers))
        a, b = results
        assert a.status_code == b.status_code == status, f'{method} {target}: status {a.status_code}/{b.status_code}, expected {status}'
        assert a.json() == b.json(), f'{method} {target}: response differs'
        if status in (200, 201): native(b)
        checks += 1
        return a.json()

    reset()
    for target in ('/api/playlists', path, path+'/items'):
        same(target)
        for auth in ('', 'Basic synthetic', 'Bearer invalid-synthetic'):
            same(target, status=401, headers={'Authorization': auth})
    same('/api/playlists?limit=invalid&offset=invalid')
    same(path+'?unknown=ignored')
    same('/api/playlists/not-a-uuid', status=404)
    for target in (path, path+'/items'):
        same(target, status=404, headers={'Authorization': 'Bearer '+tokens[1]})
    same('/api/playlists/'+foreign, status=404)
    same('/api/playlists/'+foreign, 'PUT', {**static_body, 'expected_version': 1}, status=404)
    same('/api/playlists/'+foreign+'?expected_version=1', 'DELETE', status=404)

    # Create IDs are generated independently; compare every other field and
    # inspect the actual stored row rather than rewriting stored identifiers.
    for body in (static_body, smart_body, {'name': ' ', 'kind': 'STATIC'},
                 {**static_body, 'entries': [], 'limit': '2.0', 'expected_version': True}):
        created = []
        for client in (py, go):
            response = client.post('/api/playlists', json=body)
            assert response.status_code == 201
            if client is go: native(response)
            document = response.json()
            assert str(UUID(document['id'])) == document['id']
            assert stored(document['id']) == document
            created.append({**document, 'id': '<generated>'})
        assert created[0] == created[1]
        checks += 1

    reset()
    items = same(path+'/items')
    assert [row['id'] for row in items['items']] == static_entries and items['total'] == len(static_entries)
    assert items['items'][0]['metadata']['synthetic_integer'] == 9007199254740993
    # Reference permission checks ignore file availability and duplicate flags.
    for entries, status in (([assets[127], assets[128]], 200), ([assets[131]], 404),
                            ([str(uuid4())], 404), ([assets[0].upper()], 404), ([''], 404)):
        same(path, 'PUT', {**static_body, 'entries': entries, 'expected_version': 7}, status=status, prepare=reset)
    # Library availability affects playback/catalog filtering, not reference
    # authorization. Static definitions and hydration retain unavailable rows.
    try:
        for status in ('unavailable', 'not_scanned'):
            with factory() as db:
                library = db.get(Library, libraries[0])
                library.status = status; library.catalog_revision += 1; db.commit()
            same(path, 'PUT', {**static_body, 'expected_version': 7}, prepare=reset)
            selected = same(path+'/items')
            assert [row['id'] for row in selected['items']] == static_entries
            assert not any(row['available'] for row in selected['items'])
            reset(smart_body)
            assert same(path+'/items')['matched_total'] == 0
    finally:
        with factory() as db:
            library = db.get(Library, libraries[0])
            library.status = 'available'; library.catalog_revision += 1; db.commit()
    same(path, 'PUT', static_body, status=409, prepare=reset)
    same(path, 'PUT', {**static_body, 'expected_version': 6}, status=409)
    same(path+'?expected_version=6', 'DELETE', status=409)
    same(path+'?expected_version=7', 'DELETE', prepare=reset)
    same(path, status=404)
    same(path, 'PUT', {**static_body, 'expected_version': 7}, status=404)

    # Each smart result also agrees with the underlying Python catalog contract:
    # total is the selected page; matched_total is count before limit.
    rules = [rule, {'kind': 'condition', 'field': 'year', 'op': 'missing'},
        {'kind': 'condition', 'field': 'genre', 'op': 'contains', 'value': 'included'},
        {'kind': 'not', 'children': [{'kind': 'condition', 'field': 'genre', 'op': 'eq', 'value': 'excluded'}]},
        {'kind': 'condition', 'field': 'favorite', 'op': 'eq', 'value': True},
        {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'no-match'},
        {'kind': 'condition', 'field': 'user.기분', 'op': 'missing'}]
    for sort in ('title', 'artist', 'album', 'year', 'added_at', 'play_count', 'total_play_count'):
        for rule_value in rules:
            body = {**smart_body, 'rule': rule_value, 'sort_by': sort, 'limit': 19}
            reset(body)
            selected = same(path+'/items')
            catalog = py.post('/api/catalog/query', json=dict(rule=rule_value, sort_by=sort,
                limit=19, include_unavailable=False, descending=sort == 'total_play_count'))
            assert catalog.status_code == 200
            assert selected == dict(items=catalog.json()['items'], total=len(catalog.json()['items']),
                matched_total=catalog.json()['total'], version=7)
    reset(smart_body)
    selected = same(path+'/items')
    assert selected['total'] == 100 and selected['matched_total'] > 100
    assert assets[127] not in [row['id'] for row in selected['items']]
    assert assets[128] not in [row['id'] for row in selected['items']]
    for before, after in ((static_body, smart_body), (smart_body, static_body)):
        same(path, 'PUT', {**after, 'expected_version': 7}, prepare=lambda: reset(before))
        same(path); same(path+'/items')

    reset()
    token_update(library_ids=[])
    same('/api/playlists'); same(path); same(path+'/items', status=404)
    same(path, 'PUT', {**static_body, 'expected_version': 7}, status=404)
    reset(smart_body)
    assert same(path+'/items')['matched_total'] == 0
    same(path, 'PUT', {**smart_body, 'expected_version': 7}, prepare=lambda: reset(smart_body))
    token_update(library_ids=[libraries[0]], revoked=True)
    same('/api/playlists', status=401)
    same(path, 'PUT', {**smart_body, 'expected_version': 8}, status=401)
    same(path+'?expected_version=8', 'DELETE', status=401)
    token_update(revoked=False)

    for body in ({}, {**static_body, 'asset_ids': []}, {**static_body, 'rule': rule},
                 {**smart_body, 'entries': [assets[0]]}, {**smart_body, 'limit': 0},
                 {**smart_body, 'rule': {**rule, 'unexpected': 1}}):
        same('/api/playlists', 'POST', body, status=422)
        same(path, 'PUT', body, status=422)
    same(path, 'DELETE', status=422)
    same(path+'?expected_version=bad', 'DELETE', status=422)

    for pair in ((go, go), (py, py), (py, go)):
        for _ in range(3):
            reset()
            bodies = [{**static_body, 'name': name, 'expected_version': 7} for name in ('First', 'Second')]
            with ThreadPoolExecutor(max_workers=2) as executor:
                jobs = [executor.submit(client.put, path, json=body) for client, body in zip(pair, bodies)]
                results = [job.result() for job in jobs]
            assert sorted(row.status_code for row in results) == [200, 409], 'playlist CAS lost update'
            winner = next(row.json() for row in results if row.status_code == 200)
            assert stored(ident) == winner and winner['version'] == 8
            races += 1

    # Independently owned rows keep sequential writes comparable. Reader pairs
    # use the same synthetic tracks and preferences; only generated IDs differ.
    benchmark_ids = [[str(uuid4()) for _ in range(50)] for _ in range(2)]
    with factory() as db:
        for index in range(2):
            for number, playlist_id in enumerate(benchmark_ids[index]):
                body = smart_body if number == 1 else {**static_body, 'entries': assets[:100]}
                parsed = PlaylistInput.model_validate(body)
                db.add(Playlist(id=playlist_id, owner_id=users[index+2], name=f'Synthetic {number:03d}',
                    kind=parsed.kind, rule=parsed.rule.model_dump() if parsed.rule else None,
                    entries=parsed.entries, sort_by=parsed.sort_by, limit=100, version=1))
        db.commit()
    measured = [httpx.Client(base_url=f'http://127.0.0.1:{p}',
        headers={'Authorization': 'Bearer '+tokens[index+2]}, timeout=60) for index, p in enumerate(ports[:2])]
    versions = [1, 1]

    def operation(index, kind):
        client = measured[index]
        if kind == 'list-50': response = client.get('/api/playlists')
        elif kind == 'static-items-100': response = client.get(f'/api/playlists/{benchmark_ids[index][0]}/items')
        elif kind == 'smart-items-100': response = client.get(f'/api/playlists/{benchmark_ids[index][1]}/items')
        else:
            response = client.put(f'/api/playlists/{benchmark_ids[index][2]}',
                json={**static_body, 'entries': assets[:100], 'expected_version': versions[index]})
            versions[index] += 1
        assert response.status_code == 200, 'matched playlist workload failed'
        if index == 1: native(response)
        return response.json()

    measurements = {}
    for kind in ('list-50', 'static-items-100', 'smart-items-100', 'write-static-100'):
        for index in (0, 1):
            for _ in range(10): operation(index, kind)
        left, right = [operation(index, kind) for index in (0, 1)]
        if kind == 'list-50':
            left = [{**row, 'id': '<generated>'} for row in left]
            right = [{**row, 'id': '<generated>'} for row in right]
        elif kind == 'write-static-100':
            left, right = {**left, 'id': '<generated>'}, {**right, 'id': '<generated>'}
        assert left == right, 'matched workload response differs'
        samples, cpu_used = [[], []], [0, 0]
        for index in (0, 1, 1, 0):
            before_cpu = cpu(processes[index].pid)
            for _ in range(40):
                begin = time.perf_counter(); operation(index, kind)
                samples[index].append((time.perf_counter()-begin)*1000)
            cpu_used[index] += cpu(processes[index].pid)-before_cpu
        measurements[kind] = {label: {**stats(samples[index]),
            'application_cpu_ms_per_request': round(cpu_used[index]/80, 3)}
            for index, label in enumerate(('python', 'go'))}

    optimization = {}
    if baseline_binary:
        before, after = clients[2], go
        reset({**static_body, 'entries': assets[:100]})
        reference = py.get(path+'/items').json()
        for client in (before, after):
            response = client.get(path+'/items'); assert response.json() == reference; native(response)
            for _ in range(10): client.get(path+'/items').raise_for_status()
        samples, cpu_used = [[], []], [0, 0]
        for index in (0, 1, 1, 0):
            client, process = (before, processes[2]) if index == 0 else (after, processes[1])
            before_cpu = cpu(process.pid)
            for _ in range(40):
                begin = time.perf_counter(); response = client.get(path+'/items'); response.raise_for_status()
                samples[index].append((time.perf_counter()-begin)*1000)
            cpu_used[index] += cpu(process.pid)-before_cpu
        optimization = {label: {**stats(samples[index]),
            'application_cpu_ms_per_request': round(cpu_used[index]/80, 3)}
            for index, label in enumerate(('before', 'go'))}
    resources = {label: memory(process.pid) for label, process in zip(('python', 'go', 'before'), processes)}

    reset(smart_body)
    expected_smart = py.get(path+'/items').json()
    processes[0].terminate(); processes[0].wait(timeout=15)
    response = go.post('/api/playlists', json=static_body)
    assert response.status_code == 201; native(response)
    created = response.json(); created_path = '/api/playlists/'+created['id']
    assert stored(created['id']) == created
    assert go.get(created_path).json() == created
    response = go.get(created_path+'/items'); native(response)
    assert [row['id'] for row in response.json()['items']] == static_entries
    response = go.put(created_path, json={**smart_body, 'expected_version': 1})
    assert response.status_code == 200 and response.json()['version'] == 2; native(response)
    response = go.get(created_path+'/items'); native(response)
    assert response.json() == {**expected_smart, 'version': 2}
    response = go.get('/api/playlists'); native(response)
    assert created['id'] in [row['id'] for row in response.json()]
    response = go.delete(created_path+'?expected_version=2')
    assert response.status_code == 200 and response.json() == {'deleted': True}; native(response)
    assert go.get(created_path).status_code == 404 and stored(created['id']) is None
    print(json.dumps({'playlist_http_contracts_passed': checks, 'concurrent_pairs_passed': races,
        'static_duplicate_order_missing_and_catalog_duplicate': True, 'smart_count_limit_nulls_sorts': True,
        'permission_withdrawal_revocation_and_foreign_owner': True, 'python_stopped_native_crud_items': True,
        'http': measurements, 'go_static_items_optimization_http': optimization, 'process_memory': resources,
        'conditions': {'database': 'disposable PostgreSQL production clone; synthetic playlist/library targets',
            'transport': 'same host loopback HTTP keep-alive', 'audio_io': False,
            'sequence': 'ABBA 40 per block; 80 per implementation/operation', 'warmup_per_operation': 10,
            'cpu_scope': 'application user+system ticks; PostgreSQL excluded',
            'cpu_resolution_ms': 1000/os.sysconf('SC_CLK_TCK'),
            'memory': 'single observation after operations; PostgreSQL excluded'}}))
finally:
    for client in measured + clients: client.close()
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try: process.wait(timeout=15)
            except subprocess.TimeoutExpired: process.kill(); process.wait()
    for log in logs: log.close()
    engine.dispose()
