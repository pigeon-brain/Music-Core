"""Folder HTTP differential/benchmark on a disposable indexed PostgreSQL clone."""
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
                         ApiToken, ArtistIndex, CoreUserState, RemoteSource)
from core import catalog_index
from core.folders import folder_id

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
libraries = [str(uuid4()) for _ in range(9)]
releases = [str(uuid4()) for _ in libraries]
names = ['Synthetic A', 'Synthetic A', 'Synthetic empty', 'Synthetic unavailable',
         'Synthetic not scanned', 'Synthetic navidrome', 'Synthetic remote', 'Synthetic shallow', 'Synthetic foreign']
users = ['synthetic-folders-main', 'synthetic-folders-other']
tokens = ['synthetic-folders-'+uuid4().hex for _ in users]
digests = [hashlib.sha256(value.encode()).hexdigest() for value in tokens]
grants = libraries[:8]
paths = [('root.flac', 'available', False), ('copy.flac', 'available', True),
    ('missing.flac', 'missing', False), ('Disc/direct.flac', 'available', False),
    ('Disc/sub/deep.flac', 'available', False), ('Disc/sub/copy.flac', 'available', True),
    ('Only missing/missing.flac', 'missing', False), ('Leaf/direct.flac', 'available', False),
    ('曲🎵/e\u0301/曲.flac', 'available', False), ('曲🎵/直下.flac', 'available', False),
    ('%_/literal.flac', 'available', False), ('XX/trap.flac', 'available', False),
    ('%_/sub/nested.flac', 'available', False), (' space /direct.flac', 'available', False)]
paths += [(f'bench/{index:03d}.flac', 'available', index == 7) for index in range(120)]
paths += [(f'bench/folder-{index:03d}/deep.flac', 'available', index == 11) for index in range(125)]
assets = []
with factory() as db:
    for index, library in enumerate(libraries):
        status = 'unavailable' if index == 3 else 'not_scanned' if index == 4 else 'available'
        root = 'navidrome:synthetic' if index == 5 else str(stage/f'folders-no-audio-{index}')
        db.add(Library(id=library, name=names[index], root=root, root_identity='synthetic', status=status))
    db.flush()
    for index, release in enumerate(releases):
        db.add(Release(id=release, library_id=libraries[index], grouping_key='synthetic-folders', title='Synthetic folders'))
    db.flush()
    db.add(RemoteSource(library_id=libraries[6], kind='synthetic', url='https://synthetic.invalid',
        username='synthetic', credential='synthetic', enabled=False, generation=1))
    for library_index, entries in ((0, paths), (1, [('Only root.flac', 'available', False)]),
                                    (7, [('only.flac', 'available', False)]),
                                    (8, [('Private/direct.flac', 'available', False)])):
        for number, (path, status, duplicate) in enumerate(entries):
            asset, recording, track = [str(uuid4()) for _ in range(3)]
            db.add(Recording(id=recording)); db.flush()
            db.add(ReleaseTrack(id=track, release_id=releases[library_index], recording_id=recording)); db.flush()
            db.add(FileAsset(id=asset, library_id=libraries[library_index], release_track_id=track,
                relative_path=path, status=status, catalog_duplicate=duplicate, size='0', mtime_ns='0',
                content_hash='synthetic', tags={'title': f'Synthetic {number:03d}', 'artist': ['Synthetic'],
                    'duration': 30.5, 'synthetic_integer': 9007199254740993}, raw_tags={}, search_text='synthetic',
                added_at='2020-01-01T00:00:00+00:00'))
            db.flush()
            db.add(ArtistIndex(asset_id=asset, source_hash='s'*64, values={'artist_credits': []},
                file_credits={}, override=[], version=1))
            for user, favorite, rating in ((users[0], True, 4), (users[1], False, 1)):
                db.add(CoreUserState(user_id=user, recording_id=recording,
                    values={'favorite': favorite, 'rating': rating}, version=1))
            if library_index == 0: assets.append(asset)
    for user, digest in zip(users, digests):
        db.add(ApiToken(user_id=user, digest=digest, library_ids=grants))
    db.commit()


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0)); return sock.getsockname()[1]


def cpu(pid):
    fields = Path(f'/proc/{pid}/stat').read_text().rsplit(') ', 1)[1].split()
    return (int(fields[11])+int(fields[12]))*1000/os.sysconf('SC_CLK_TCK')


def memory(pid):
    rows = {line.split(':', 1)[0]: float(line.split(':', 1)[1].split()[0])/1024
        for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib': rows['Rss'], 'uss_mib': rows['Private_Clean']+rows['Private_Dirty']}


def stats(values):
    return {'median_ms': round(statistics.median(values), 3),
        'p95_ms': round(sorted(values)[math.ceil(len(values)*.95)-1], 3),
        'trials': len(values), 'raw_ms': values}


def token_update(**fields):
    with factory() as db:
        row = db.scalar(select(ApiToken).where(ApiToken.digest == digests[0]))
        for key, value in fields.items(): setattr(row, key, value)
        db.commit()


launch = """
from dataclasses import replace
from core.settings import Settings
from core.api import create_app
import uvicorn,sys
uvicorn.run(create_app(replace(Settings.from_env(),local_origins=[],tailscale_origins=[])),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')
"""
ports = [port(), port()]
env = dict(os.environ, MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0',
    MUSIC_ARTWORK_PRECACHE='false', MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
logs = [Path(label+'-folders-private.log').open('w') for label in ('python', 'go')]
processes, clients = [], []
checks = 0
try:
    processes.append(subprocess.Popen([sys.executable, '-c', launch, str(ports[0])],
        env=env, stdout=logs[0], stderr=logs[0]))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'], '-listen', f'127.0.0.1:{ports[1]}',
        '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=logs[1], stderr=logs[1]))
    clients = [httpx.Client(base_url=f'http://127.0.0.1:{p}',
        headers={'Authorization': 'Bearer '+tokens[0]}, timeout=60) for p in ports]
    py, go = clients
    for client, path, process in zip(clients, ('/health', '/go/health'), processes):
        for _ in range(100):
            try:
                if client.get(path).status_code == 200: break
            except httpx.TransportError: pass
            assert process.poll() is None, 'folder probe startup failed'
            time.sleep(.1)
        else: raise RuntimeError('folder probe startup timeout')
    route = '/api/browse/folders'

    def native(response):
        assert response.headers.get('x-music-core-folders') == 'go-postgresql', 'folder unexpectedly delegated'
        assert response.headers.get('cache-control') == 'no-store'

    def same(params=None, status=200, authorization=None, raw=None):
        global checks
        kwargs = {'params': params} if raw is None else {}
        if authorization is not None: kwargs['headers'] = {'Authorization': authorization}
        target = route if raw is None else route+'?'+raw
        a, b = [client.get(target, **kwargs) for client in clients]
        assert a.status_code == b.status_code == status, f'folder status {a.status_code}/{b.status_code}, expected {status}'
        assert a.json() == b.json(), 'folder response differs'
        if status == 200: native(b)
        checks += 1
        return a.json()

    roots = same()
    assert roots['library_id'] is None and roots['name'] == '폴더' and roots['parent_path'] is None
    assert roots['total'] == 0 and roots['items'] == [] and roots['folder_total'] == 4
    assert {row['library_id'] for row in roots['folders']} == {libraries[index] for index in (0, 1, 2, 7)}
    assert [row['library_id'] for row in roots['folders'][:2]] == sorted(libraries[:2])
    assert next(row for row in roots['folders'] if row['library_id'] == libraries[0])['has_children']
    assert not next(row for row in roots['folders'] if row['library_id'] == libraries[1])['has_children']
    for row in roots['folders']: assert row['id'] == folder_id(row['library_id'], '')
    for params in ({'folder_limit': 0}, {'folder_offset': 1, 'folder_limit': 2},
                   {'offset': 123, 'limit': 0}, {'folder_offset': 1000000}, {'ignored': 'yes'}):
        same(params)
    for auth in ('', 'Basic synthetic', 'Bearer invalid-synthetic'):
        same(status=401, authorization=auth)

    selected = {'library_id': libraries[0]}
    root = same(selected)
    assert root['name'] == names[0] and root['parent_path'] is None
    assert root['total'] == 2 and {row['id'] for row in root['items']} == set(assets[:2])
    assert root['items'][0]['metadata']['synthetic_integer'] == 9007199254740993
    assert assets[1] in [row['id'] for row in root['items']], 'physical catalog duplicate was hidden'
    assert assets[2] not in [row['id'] for row in root['items']], 'missing file was included'
    children = {row['name']: row for row in root['folders']}
    assert children['Disc']['has_children'] and not children['Leaf']['has_children']
    assert 'Only missing' not in children
    for value in ('Disc', 'Disc/sub', 'Leaf', '曲🎵', '曲🎵/e\u0301', '%_', '%_/sub', ' space ', 'bench'):
        page = same({**selected, 'path': value})
        assert page['name'] == value.rsplit('/', 1)[-1]
        assert page['parent_path'] == value.rpartition('/')[0]
        for row in page['folders']: assert row['id'] == folder_id(libraries[0], row['path'])
    literal = same({**selected, 'path': '%_'})
    assert literal['total'] == 1 and literal['folder_total'] == 1
    assert literal['items'][0]['path'] == '%_/literal.flac'
    bench = same({**selected, 'path': 'bench'})
    assert bench['total'] == 120 and bench['folder_total'] == 125
    assert len(bench['items']) == len(bench['folders']) == 100
    assert [row['path'] for row in bench['items']] == [f'bench/{index:03d}.flac' for index in range(100)]
    for params in ({'offset': 100, 'limit': 100}, {'folder_offset': 100, 'folder_limit': 100},
                   {'offset': 1, 'limit': 2, 'folder_offset': 3, 'folder_limit': 4},
                   {'offset': 1000000, 'folder_offset': 1000000}, {'limit': 0}, {'folder_limit': 0},
                   {'limit': 0, 'folder_limit': 0}):
        same({**selected, 'path': 'bench', **params})
    # Query UUID forms and coercions use the existing FastAPI contract.
    for ident in (libraries[0].upper(), libraries[0].replace('-', ''), '{'+libraries[0]+'}', 'urn:uuid:'+libraries[0]):
        same({**selected, 'library_id': ident})
    same({**selected, 'offset': ' 1_0 ', 'limit': '2.0', 'folder_offset': '+2', 'folder_limit': '0'})
    same(raw=f'library_id={libraries[0]}&limit=bad&limit=2&path=bad&path=bench&ignored=true')
    for index, status in ((2, 200), (3, 409), (4, 409), (5, 501), (6, 501), (7, 200), (8, 404)):
        page = same({'library_id': libraries[index]}, status=status)
        if index == 2: assert page['total'] == page['folder_total'] == 0 and page['items'] == page['folders'] == []
    same({'library_id': str(uuid4())}, status=404)
    for value in ('absent', 'Only missing', 'disc', '曲🎵/absent', 'root.flac'):
        same({**selected, 'path': value}, status=404)
    for value in ('/absolute', '.', '..', '../parent', 'Disc/', 'Disc//sub', 'Disc/./sub',
                  'Disc/../sub', 'C:relative', 'x:/drive', 'Disc\\sub', 'Disc\x00sub', 'Disc\x1fsub'):
        same({**selected, 'path': value}, status=400)
    same({'path': 'Disc'}, status=400)
    same({'path': '/invalid', 'library_id': libraries[8]}, status=400)
    same({**selected, 'path': 'a'*2000}, status=404)
    for params in ({'library_id': ''}, {'library_id': 'bad'}, {'limit': -1}, {'limit': 101},
                   {'folder_limit': 101}, {'offset': -1}, {'folder_offset': -1}, {'limit': '2.'},
                   {'offset': '1e2'}, {'limit': 'true'}, {'path': '🎵'*2001}):
        same(params, status=422)

    other = same(selected, authorization='Bearer '+tokens[1])
    assert other['items'][0]['metadata']['favorite'] is False and other['items'][0]['metadata']['rating'] == 1
    assert root['items'][0]['metadata']['favorite'] is True and root['items'][0]['metadata']['rating'] == 4
    token_update(library_ids=[])
    assert same()['folder_total'] == 0
    same(selected, status=404)
    token_update(library_ids=grants, revoked=True)
    same(status=401); same(selected, status=401)
    token_update(revoked=False)
    # Live library changes affect count, selection and availability immediately.
    try:
        with factory() as db:
            library = db.get(Library, libraries[0]); library.status = 'unavailable'
            library.catalog_revision += 1; db.commit()
        assert same()['folder_total'] == 3
        same(selected, status=409)
    finally:
        with factory() as db:
            library = db.get(Library, libraries[0]); library.status = 'available'
            library.catalog_revision += 1; db.commit()

    workloads = {'root-libraries': {}, 'library-mixed': selected,
        'folder-mixed-100': {**selected, 'path': 'bench'},
        'tree-only-100': {**selected, 'path': 'bench', 'limit': 0}}
    measurements, expected_pages = {}, {}
    for name, params in workloads.items():
        expected_pages[name] = same(params)
        for client in clients:
            for _ in range(10): client.get(route, params=params).raise_for_status()
        samples, cpu_used = [[], []], [0, 0]
        for index in (0, 1, 1, 0):
            before_cpu = cpu(processes[index].pid)
            for _ in range(40):
                begin = time.perf_counter(); response = clients[index].get(route, params=params)
                response.raise_for_status(); samples[index].append((time.perf_counter()-begin)*1000)
                assert response.json() == expected_pages[name], 'matched folder workload differs'
                if index == 1: native(response)
            cpu_used[index] += cpu(processes[index].pid)-before_cpu
        measurements[name] = {label: {**stats(samples[index]),
            'application_cpu_ms_per_request': round(cpu_used[index]/80, 3)}
            for index, label in enumerate(('python', 'go'))}
    resources = {label: memory(process.pid) for label, process in zip(('python', 'go'), processes)}
    processes[0].terminate(); processes[0].wait(timeout=15)
    for name, params in workloads.items():
        response = go.get(route, params=params)
        assert response.status_code == 200 and response.json() == expected_pages[name]; native(response)
    token_update(library_ids=[])
    response = go.get(route)
    assert response.status_code == 200 and response.json()['folder_total'] == 0; native(response)
    assert go.get(route, params=selected).status_code == 404
    token_update(library_ids=grants, revoked=True)
    assert go.get(route).status_code == 401
    print(json.dumps({'folder_http_contracts_passed': checks, 'python_stopped_native_folders': True,
        'independent_counts_pages_literal_paths_and_duplicates': True,
        'local_remote_status_authorization_and_live_preferences': True,
        'http': measurements, 'process_memory': resources,
        'conditions': {'database': 'disposable PostgreSQL production clone; synthetic indexed library targets',
            'transport': 'same host loopback HTTP keep-alive', 'audio_io': False,
            'sequence': 'ABBA 40 per block; 80 per implementation/operation', 'warmup_per_operation': 10,
            'cpu_scope': 'application user+system ticks; PostgreSQL excluded',
            'cpu_resolution_ms': 1000/os.sysconf('SC_CLK_TCK'),
            'memory': 'single observation after folder operations; PostgreSQL excluded'}}))
finally:
    for client in clients: client.close()
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try: process.wait(timeout=15)
            except subprocess.TimeoutExpired: process.kill(); process.wait()
    for log in logs: log.close()
    engine.dispose()
