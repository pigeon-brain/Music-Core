"""Saved rule/mix HTTP, atomic writes and matched workload; disposable clone only."""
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
from sqlalchemy import delete, func, select, text
from sqlalchemy.engine import make_url
from core.discovery import RecipeSave
from core.filter_presets import SavePreset
from core.models import (database, Library, Release, Recording, ReleaseTrack, FileAsset,
                         ApiToken, Playlist, FilterPreset, FilterPresetReceipt, MixRecipe)

assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
users = ['synthetic-documents-main', 'synthetic-documents-foreign',
         'synthetic-documents-python', 'synthetic-documents-go']
tokens = ['synthetic-documents-' + uuid4().hex for _ in users]
digests = [hashlib.sha256(value.encode()).hexdigest() for value in tokens]
libraries, assets, playlists = [[str(uuid4()) for _ in range(2)] for _ in range(3)]
preset_ids = [str(uuid4()) for _ in range(4)]
mix_ids = [str(uuid4()) for _ in range(4)]
rule = {'kind': 'not', 'children': [{'kind': 'any', 'children': [
    {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': value}
    for value in ('off vocal', 'instrument', 'カラオケ')]}]}
normalized_rule = SavePreset.model_validate(dict(operation_id=str(uuid4()), user_id=users[0],
    expected_version=0, name='Synthetic', rule=rule)).rule.model_dump(mode='json')
recipe = {'sources': [{'name': 'Library'}], 'rule': rule, 'exclude_recent': 0}
normalized_recipe = RecipeSave.model_validate(dict(name='Synthetic', expected_version=0,
    recipe=recipe)).recipe.model_dump(mode='json')
with factory() as db:
    for i in range(2):
        db.add(Library(id=libraries[i], name='Synthetic document library',
            root=str(stage / f'documents-no-media-{i}'), root_identity='synthetic', status='available'))
    db.flush()
    for i in range(2):
        release, recording, track = [str(uuid4()) for _ in range(3)]
        db.add(Release(id=release, library_id=libraries[i], grouping_key='synthetic-documents', title='Synthetic'))
        db.add(Recording(id=recording)); db.flush()
        db.add(ReleaseTrack(id=track, release_id=release, recording_id=recording)); db.flush()
        db.add(FileAsset(id=assets[i], library_id=libraries[i], release_track_id=track,
            relative_path=f'no-file-{i}.flac', size='0', mtime_ns='0', content_hash='synthetic',
            status='missing', tags={}, raw_tags={}, search_text=''))
        db.add(Playlist(id=playlists[i], owner_id=users[i], name='Synthetic', kind='static'))
    for user, digest in zip(users, digests):
        db.add(ApiToken(user_id=user, digest=digest, library_ids=[libraries[0]]))
    db.commit()


def reset(user=users[0], populated=False):
    with factory() as db:
        for model, column in ((FilterPreset, FilterPreset.owner_id), (FilterPresetReceipt, FilterPresetReceipt.user_id),
                              (MixRecipe, MixRecipe.owner_id)):
            db.execute(delete(model).where(column == user))
        if populated:
            for ident, name in zip(preset_ids, ('Synthetic A', 'Synthetic %_', 'Synthetic \\', 'Synthetic 音楽')):
                db.add(FilterPreset(id=ident, owner_id=user, name=name, rule=normalized_rule, version=7))
            db.add(MixRecipe(id=mix_ids[0], owner_id=user, name='Synthetic', config=normalized_recipe, version=7))
        db.commit()


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0)); return sock.getsockname()[1]


def memory(pid):
    rows = {line.split(':', 1)[0]: float(line.split(':', 1)[1].split()[0]) / 1024
        for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib': rows['Rss'], 'uss_mib': rows['Private_Clean'] + rows['Private_Dirty']}


def cpu(pid):
    fields = Path(f'/proc/{pid}/stat').read_text().rsplit(') ', 1)[1].split()
    return (int(fields[11]) + int(fields[12])) * 1000 / os.sysconf('SC_CLK_TCK')


def stats(values):
    return {'median_ms': round(statistics.median(values), 3),
        'p95_ms': round(sorted(values)[math.ceil(len(values) * .95) - 1], 3),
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
logs = [Path(label + '-documents-private.log').open('w') for label in ('python', 'go')]
processes, clients, measured = [], [], []
checks, races = 0, 0
try:
    processes.append(subprocess.Popen([sys.executable, '-c', launch, str(ports[0])],
        env=env, stdout=logs[0], stderr=logs[0]))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'], '-listen', f'127.0.0.1:{ports[1]}',
        '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=logs[1], stderr=logs[1]))
    clients = [httpx.Client(base_url=f'http://127.0.0.1:{p}', headers={'Authorization': 'Bearer ' + tokens[0]},
        timeout=30) for p in ports]
    py, go = clients
    for client, path, process in zip(clients, ('/health', '/go/health'), processes):
        for _ in range(100):
            try:
                if client.get(path).status_code == 200: break
            except httpx.TransportError: pass
            assert process.poll() is None, 'document probe startup failed'
            time.sleep(.1)
        else: raise RuntimeError('document probe startup timeout')
    preset_path = f'/api/filter-presets/{preset_ids[0]}'
    mix_path = f'/api/mix/recipes/{mix_ids[0]}'

    def same(path, method='GET', body=None, status=200, prepare=None, headers=None, native=True):
        global checks
        results = []
        for client in clients:
            if prepare: prepare()
            results.append(client.request(method, path, json=body, headers=headers))
        a, b = results
        assert a.status_code == b.status_code == status, f'{method} {path}: status {a.status_code}/{b.status_code}, expected {status}'
        assert a.json() == b.json(), f'{method} {path}: response differs'
        if native and status == 200:
            header = 'x-music-core-filter-presets' if path.startswith('/api/filter-presets') else 'x-music-core-mix-recipes'
            assert b.headers.get(header) == 'go-postgresql', 'document unexpectedly delegated'
            assert b.headers.get('cache-control') == 'no-store'
        checks += 1
        return a.json()

    def preset_body(version=0, **fields):
        return dict(operation_id=str(uuid4()), user_id=users[0], expected_version=version,
            name='  Synthetic 音楽  ', rule=rule, **fields)

    for path in ('/api/filter-presets', '/api/mix/recipes'):
        reset(); same(path)
        for auth in ('', 'Basic synthetic', 'Bearer invalid-synthetic'):
            same(path, status=401, headers={'Authorization': auth})
    reset(populated=True)
    for query in ('', '?offset=1&limit=2', '?q=%25_', '?q=%5C', '?q=音楽', '?q=absent',
                  '?offset=100000&limit=1', '?q=first&q=Synthetic', '?limit=1&limit=2'):
        same('/api/filter-presets' + query)
    same(preset_path); same(preset_path + '?limit=invalid')
    same('/api/mix/recipes?offset=invalid')
    for path in (preset_path, '/api/mix/recipes'):
        same(path, headers={'Authorization': 'Bearer ' + tokens[1]}, status=404 if path == preset_path else 200)
    for version in (0, 7):
        prepare = lambda: reset(populated=bool(version))
        for edited_rule in (rule, {'kind': 'condition', 'field': 'rating', 'op': 'gte', 'value': 4.5},
                {'kind': 'condition', 'field': 'title', 'op': 'exists', 'value': {'🎵': [True, 1e-7, -0.0]}}):
            body = preset_body(version); body['rule'] = edited_rule
            same(preset_path, 'PUT', body, prepare=prepare)
            same(preset_path)
        same(mix_path, 'PUT', dict(name='  Synthetic 音楽 ', recipe=recipe, expected_version=version), prepare=prepare)
        same('/api/mix/recipes')
    reset(populated=True)
    same(preset_path, 'PUT', preset_body(0), status=409)
    body = preset_body(7); body['user_id'] = users[1]
    same(preset_path, 'PUT', body, status=403)
    body = preset_body(7); body['user_id'] = users[1]
    same(preset_path, 'PUT', body, status=404, headers={'Authorization': 'Bearer ' + tokens[1]})
    same(mix_path, 'PUT', dict(name='Synthetic', recipe=recipe, expected_version=7), status=404,
        headers={'Authorization': 'Bearer ' + tokens[1]})
    for version in (0, 6):
        same(mix_path, 'PUT', dict(name='Different', recipe=recipe, expected_version=version), status=409)
    # Python accepts this integer but its SQL bind overflows. Go returns the
    # version conflict before SQL instead; record the deliberate error improvement.
    large = dict(name='Different', recipe=recipe, expected_version=9223372036854775808)
    assert py.put(mix_path, json=large, headers={'Connection': 'close'}).status_code == 500
    assert go.put(mix_path, json=large).status_code == 409
    with factory() as db: assert db.get(MixRecipe, mix_ids[0]).version == 7
    same(preset_path, 'DELETE', dict(operation_id=str(uuid4()), user_id=users[0], expected_version=6), status=409)
    same(mix_path + '?expected_version=6', 'DELETE', status=409)
    same(preset_path, 'DELETE', dict(operation_id=str(uuid4()), user_id=users[0], expected_version=7),
        prepare=lambda: reset(populated=True))
    same(mix_path + '?expected_version=7', 'DELETE', prepare=lambda: reset(populated=True))

    # Native definition saves preserve missing seeds and the original reference checks.
    for source, status in (({'name': 'Owned playlist', 'kind': 'playlist', 'playlist_id': playlists[0]}, 200),
            ({'name': 'Foreign playlist', 'kind': 'playlist', 'playlist_id': playlists[1]}, 404),
            ({'name': 'Missing playlist', 'kind': 'playlist', 'playlist_id': str(uuid4())}, 404),
            ({'name': 'Missing file', 'kind': 'sonic', 'seed_asset_id': assets[0]}, 200),
            ({'name': 'Foreign file', 'kind': 'sonic', 'seed_asset_id': assets[1]}, 404),
            ({'name': 'Absent file', 'kind': 'sonic', 'seed_asset_id': str(uuid4())}, 404)):
        same(mix_path, 'PUT', dict(name='Synthetic', expected_version=0,
            recipe={**recipe, 'sources': [source], 'exclude_asset_ids': [assets[1], str(uuid4())]}),
            status=status, prepare=reset)
    # Same-creation replay works in both directions and retains normalized defaults.
    for creator, replayer in ((py, go), (go, py)):
        reset()
        body = dict(name='  Synthetic 音楽 ', expected_version=False, recipe=recipe)
        first = creator.put(mix_path, json=body)
        assert first.status_code == 200
        assert replayer.put(mix_path, json=body).json() == first.json()
        changed = {**body, 'expected_version': 1, 'name': 'Changed'}
        assert replayer.put(mix_path, json=changed).json()['version'] == 2
        assert creator.put(mix_path, json=body).status_code == 409
        checks += 4
        # Historical receipt replay includes a deleted filter and exact Python hash.
        for value in (rule, {'kind': 'condition', 'field': 'title', 'op': 'missing', 'value': {'初音': [1e16, 1.0, -0.0]}}):
            reset(); body = preset_body(); body['rule'] = value
            first = creator.put(preset_path, json=body)
            assert first.status_code == 200
            normalized = SavePreset.model_validate(body).model_dump(mode='json')
            digest = hashlib.sha256(json.dumps(dict(preset_id=preset_ids[0], deleting=False, **normalized),
                sort_keys=True, separators=(',', ':')).encode()).hexdigest()
            with factory() as db:
                assert db.get(FilterPresetReceipt, (users[0], body['operation_id'])).request_hash == digest
            assert replayer.put(preset_path, json=body).json() == first.json()
            deletion = dict(operation_id=str(uuid4()), user_id=users[0], expected_version=1)
            removed = replayer.request('DELETE', preset_path, json=deletion)
            assert removed.status_code == 200
            assert creator.request('DELETE', preset_path, json=deletion).json() == removed.json()
            assert replayer.put(preset_path, json=body).json() == first.json()
            assert creator.put(preset_path, json={**body, 'name': 'Different'}).status_code == 409
            assert go.get(preset_path).status_code == 404
            checks += 8

    def race(pair, paths, bodies, method='PUT'):
        global races
        with ThreadPoolExecutor(max_workers=2) as executor:
            results = [job.result() for job in [executor.submit(client.request, method, path, json=body)
                for client, path, body in zip(pair, paths, bodies)]]
        races += 1
        return results

    for pair in ((go, go), (py, py), (py, go)):
        for _ in range(3):
            reset(populated=True)
            results = race(pair, (preset_path, preset_path), (preset_body(7), preset_body(7)))
            assert sorted(r.status_code for r in results) == [200, 409], 'preset CAS lost update'
            assert go.get(preset_path).json()['version'] == 8
            reset(); body = preset_body()
            results = race(pair, (preset_path, preset_path), (body, body))
            assert all(r.status_code == 200 for r in results) and results[0].json() == results[1].json(), 'receipt concurrent replay differs'
            reset()
            results = race(pair, (preset_path, f'/api/filter-presets/{preset_ids[1]}'), (body, body))
            assert sorted(r.status_code for r in results) == [200, 409]
            with factory() as db:
                assert db.scalar(select(func.count()).select_from(FilterPreset).where(FilterPreset.owner_id == users[0])) == 1, 'receipt conflict committed orphan mutation'
                assert db.scalar(select(func.count()).select_from(FilterPresetReceipt).where(FilterPresetReceipt.user_id == users[0])) == 1
            reset(populated=True)
            bodies = [dict(name=name, recipe=recipe, expected_version=7) for name in ('First', 'Second')]
            results = race(pair, (mix_path, mix_path), bodies)
            assert sorted(r.status_code for r in results) == [200, 409], 'mix CAS lost update'
            assert go.get('/api/mix/recipes').json()[0]['version'] == 8
        reset(populated=True)
        body = dict(operation_id=str(uuid4()), user_id=users[0], expected_version=7)
        results = race(pair, (preset_path, preset_path), (body, body), 'DELETE')
        assert all(r.status_code == 200 for r in results) and results[0].json() == results[1].json()

    # Deliberate receipt failure rolls back the preceding insert, update, delete.
    # SQLSTATE23505 exercises each implementation's transaction recovery path.
    with engine.begin() as connection:
        connection.execute(text("CREATE FUNCTION synthetic_document_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE unique_violation USING MESSAGE='synthetic receipt failure'; END $$"))
        connection.execute(text("CREATE TRIGGER synthetic_document_failure BEFORE INSERT ON filter_preset_receipts FOR EACH ROW EXECUTE FUNCTION synthetic_document_failure()"))
    try:
        for client in clients:
            for method, version in (('PUT', 0), ('PUT', 7), ('DELETE', 7)):
                reset(populated=bool(version))
                body = preset_body(version) if method == 'PUT' else dict(operation_id=str(uuid4()), user_id=users[0], expected_version=version)
                assert client.request(method, preset_path, json=body).status_code == 409
                with factory() as db:
                    row = db.get(FilterPreset, preset_ids[0])
                    assert (row is None) if version == 0 else row.version == 7 and row.name == 'Synthetic A'
                    assert db.scalar(select(func.count()).select_from(FilterPresetReceipt).where(FilterPresetReceipt.user_id == users[0])) == 0
                checks += 1
    finally:
        with engine.begin() as connection:
            connection.execute(text('DROP TRIGGER synthetic_document_failure ON filter_preset_receipts'))
            connection.execute(text('DROP FUNCTION synthetic_document_failure()'))

    # Invalid contracts retain the original body and detailed Python 422 schema.
    for path, body in ((preset_path, {}), (preset_path, {**preset_body(), 'unexpected': True}),
                       (mix_path, {}), (mix_path, dict(name='Synthetic', recipe={'sources': []}, expected_version=0))):
        same(path, 'PUT', body, status=422, native=False)
    same('/api/filter-presets?limit=0', status=422, native=False)
    same(mix_path, 'DELETE', status=422, native=False)
    token_update(revoked=True)
    same('/api/filter-presets', status=401); same('/api/mix/recipes', status=401)
    same(preset_path, 'PUT', preset_body(7), status=401)
    token_update(revoked=False, library_ids=[])
    # Stored definitions are user owned, independent of current library grants.
    same('/api/filter-presets'); same('/api/mix/recipes')
    same(mix_path, 'PUT', dict(name='Synthetic', expected_version=0,
        recipe={'sources': [{'name': 'Seed', 'kind': 'sonic', 'seed_asset_id': assets[0]}]}), status=404)
    token_update(library_ids=[libraries[0]])

    # Same clone, narrow identical documents, independently owned benchmark rows.
    measured = [httpx.Client(base_url=f'http://127.0.0.1:{p}', headers={'Authorization': 'Bearer ' + tokens[i+2]}, timeout=30)
        for i, p in enumerate(ports)]
    versions = [[0, 0] for _ in ports]
    benchmark_ids = [[str(uuid4()) for _ in range(50)] for _ in ports]
    with factory() as db:
        for i in range(2):
            for ident in benchmark_ids[i]:
                db.add(FilterPreset(id=ident, owner_id=users[i+2], name='Synthetic benchmark', rule=normalized_rule, version=1))
            db.add(MixRecipe(id=mix_ids[i+2], owner_id=users[i+2], name='Synthetic benchmark', config=normalized_recipe, version=1))
        db.commit()
    versions = [[1, 1] for _ in ports]

    def operation(index, kind):
        client = measured[index]
        if kind == 'list-filters-50': response = client.get('/api/filter-presets?limit=50')
        elif kind == 'list-mixes': response = client.get('/api/mix/recipes')
        elif kind == 'write-filter-receipt':
            body = preset_body(versions[index][0]); body['user_id'] = users[index+2]
            response = client.put(f'/api/filter-presets/{benchmark_ids[index][0]}', json=body)
            versions[index][0] += 1
        else:
            response = client.put(f'/api/mix/recipes/{mix_ids[index+2]}', json=dict(name='Synthetic benchmark',
                recipe=recipe, expected_version=versions[index][1]))
            versions[index][1] += 1
        assert response.status_code == 200, 'matched workload failed'
        if index == 1:
            header = 'x-music-core-filter-presets' if 'filter' in kind else 'x-music-core-mix-recipes'
            assert response.headers.get(header) == 'go-postgresql'

    measurements = {}
    for kind in ('list-filters-50', 'list-mixes', 'write-filter-receipt', 'write-mix'):
        for index in (0, 1):
            for _ in range(10): operation(index, kind)
        samples, cpu_used = [[], []], [0, 0]
        for index in (0, 1, 1, 0):
            before = cpu(processes[index].pid)
            for _ in range(40):
                begin = time.perf_counter(); operation(index, kind)
                samples[index].append((time.perf_counter() - begin) * 1000)
            cpu_used[index] += cpu(processes[index].pid) - before
        measurements[kind] = {label: {**stats(samples[index]),
            'application_cpu_ms_per_request': round(cpu_used[index] / 80, 3)}
            for index, label in enumerate(('python', 'go'))}
    memory_values = {label: memory(process.pid) for label, process in zip(('python', 'go'), processes)}
    reset()
    processes[0].terminate(); processes[0].wait(timeout=15)
    body = preset_body()
    response = go.put(preset_path, json=body)
    assert response.status_code == 200 and response.json()['version'] == 1
    assert go.put(preset_path, json=body).json() == response.json()
    assert go.get('/api/filter-presets').json()['total'] == 1
    deletion = dict(operation_id=str(uuid4()), user_id=users[0], expected_version=1)
    assert go.request('DELETE', preset_path, json=deletion).status_code == 200
    assert go.get(preset_path).status_code == 404
    body = dict(name='Synthetic', recipe=recipe, expected_version=0)
    assert go.put(mix_path, json=body).status_code == 200
    assert len(go.get('/api/mix/recipes').json()) == 1
    assert go.put(mix_path, json={**body, 'expected_version': 1}).json()['version'] == 2
    assert go.delete(mix_path + '?expected_version=2').status_code == 200
    assert go.get('/api/mix/recipes').json() == []
    print(json.dumps({'http_contracts_passed': checks, 'concurrent_pairs_passed': races,
        'receipt_failure_rollbacks_passed': 6, 'python_stopped_documents_passed': True,
        'huge_mix_version_error_improvement': {'python': 500, 'go': 409, 'stored_version_unchanged': True},
        'conditions': {'database': 'disposable PostgreSQL production clone; synthetic document targets only',
            'transport': 'loopback HTTP keep-alive', 'sequence': 'ABBA 40 per block; 80 per implementation/operation',
            'warmup_per_operation': 10, 'memory': 'single observation after document operations; PostgreSQL excluded'},
        'http': measurements, 'process_memory': memory_values}))
finally:
    for client in measured + clients: client.close()
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try: process.wait(timeout=15)
            except subprocess.TimeoutExpired: process.kill(); process.wait()
    for log in logs: log.close()
    engine.dispose()
