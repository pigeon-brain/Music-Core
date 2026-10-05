"""Read-only playback session list contracts/workloads; disposable PostgreSQL only.

Credentials and raw session/queue/lease state stay in memory. The transport
runner owns clone/stage cleanup; every child started here is stopped in finally.
"""
from copy import deepcopy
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
from sqlalchemy import delete, or_, select
from sqlalchemy.engine import make_url
from core.models import (database, ApiToken, Library, Release, Recording,
                         ReleaseTrack, FileAsset, PlaybackSession)


probe_url = make_url(os.environ['MUSIC_DATABASE_URL'])
assert probe_url.get_backend_name() == 'postgresql' and probe_url.database.startswith('musiccore_go_probe_')
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
nonce = uuid4().hex[:12]
users = [f'synthetic-playback-sessions-{label}-{nonce}' for label in ('main', 'other', 'bench')]
users.append('owner')
tokens = ['synthetic-playback-sessions-'+uuid4().hex for _ in users]
digests = [hashlib.sha256(value.encode()).hexdigest() for value in tokens]
token_ids = [str(uuid4()) for _ in users]
libraries = [str(uuid4()) for _ in range(4)]
releases = [str(uuid4()) for _ in libraries]
assets = [str(uuid4()) for _ in range(6)]
unknown_asset = str(uuid4())
fixture_ids = []
owned_fixture_ids = set()
checks, state_checks, compression_checks = 0, 0, 0

with factory() as db:
    for index, library in enumerate(libraries):
        db.add(Library(id=library, name='Synthetic playback session library',
            root=str(stage/f'playback-sessions-no-audio-{index}'), root_identity='synthetic',
            status='unavailable' if index == 2 else 'not_scanned' if index == 3 else 'available'))
    db.flush()
    for index, release in enumerate(releases):
        db.add(Release(id=release, library_id=libraries[index], grouping_key='synthetic-playback-sessions',
            title='Synthetic playback session album'))
    db.flush()
    # asset 5 is inserted/deleted after startup so it never acquires artist or
    # catalog dependents. A queue referencing it must subsequently be hidden.
    for index in range(5):
        library = 0 if index < 2 else index-1
        recording, track = str(uuid4()), str(uuid4())
        db.add(Recording(id=recording)); db.flush()
        db.add(ReleaseTrack(id=track, release_id=releases[library], recording_id=recording)); db.flush()
        db.add(FileAsset(id=assets[index], library_id=libraries[library], release_track_id=track,
            relative_path=f'playback-session-no-audio-{index}.flac', content_hash='synthetic',
            size='0', mtime_ns='0', status='missing' if index == 1 else 'available',
            catalog_duplicate=index == 0, raw_tags={}, search_text='synthetic',
            tags={'title': 'Synthetic session track', 'artist': 'Synthetic', 'duration': 1, 'codec': 'flac'}))
    for user, token_id, digest in zip(users, token_ids, digests):
        db.add(ApiToken(id=token_id, user_id=user, digest=digest, library_ids=[libraries[0]]))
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


def token_update(index=0, **fields):
    with factory() as db:
        row = db.get(ApiToken, token_ids[index])
        for key, value in fields.items(): setattr(row, key, value)
        db.commit()


def snapshot():
    """Every model column, including leases, revisions and arbitrary queue JSON."""
    with factory() as db:
        return {row.id: {column.name: deepcopy(getattr(row, column.name))
            for column in PlaybackSession.__table__.columns}
            for row in db.scalars(select(PlaybackSession).where(or_(PlaybackSession.id.in_(fixture_ids),
                PlaybackSession.owner_id.in_(users[:3]))))}


def assert_unchanged(before):
    global state_checks
    assert snapshot() == before, 'session listing changed persisted playback state'
    state_checks += 1


def expected(user, grants, admin=False):
    # Database order matches the established locale-dependent ORDER BY name.
    # Select only synthetic rows: unrelated cloned owner sessions stay untouched.
    with factory() as db:
        rows = list(db.scalars(select(PlaybackSession).where(PlaybackSession.owner_id == user,
            PlaybackSession.id.in_(fixture_ids)).order_by(PlaybackSession.name)))
        candidate_ids = {entry['asset_id'] for row in rows for entry in row.queue}
        actual = {asset: library for asset, library in db.execute(select(FileAsset.id, FileAsset.library_id)
            .where(FileAsset.id.in_(candidate_ids)))}
        result = []
        for row in rows:
            ids = {entry['asset_id'] for entry in row.queue}
            if any(asset not in actual or not admin and actual[asset] not in grants for asset in ids):
                continue
            result.append({'id': row.id, 'name': row.name, 'version': row.version})
        return result


def entries(asset_ids):
    return [{'id': str(uuid4()), 'asset_id': asset,
        'source': {'kind': 'selection', 'evaluated_at': '2020-01-01T00:00:00+00:00'}} for asset in asset_ids]


def add_session(db, user, name=None, queue=None, **fields):
    ident = str(uuid4())
    fields.update(id=ident, owner_id=user)
    if name is not None: fields['name'] = name
    if queue is not None: fields['queue'] = deepcopy(queue)
    # Omitted fields use the actual SQLAlchemy PlaybackSession defaults.
    db.add(PlaybackSession(**fields))
    fixture_ids.append(ident)
    if user == 'owner': owned_fixture_ids.add(ident)
    return ident


def native(response):
    assert response.headers.get('x-music-core-playback-sessions') == 'go-postgresql', 'session list delegated'
    assert response.headers.get('cache-control') == 'no-store', 'session list cache contract differs'


ports = [port(), port()]
env = dict(os.environ, MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0',
    MUSIC_ARTWORK_PRECACHE='false', MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
launch = """
from dataclasses import replace
from core.settings import Settings
from core.api import create_app
import uvicorn,sys
settings=replace(Settings.from_env(),local_origins=[],tailscale_origins=[])
uvicorn.run(create_app(settings),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')
"""
processes, clients = [], []
baseline_binary = os.environ.get('GO_PLAYBACK_SESSIONS_BASELINE_BINARY')
baseline_process, baseline_client = None, None
try:
    processes.append(subprocess.Popen([sys.executable, '-c', launch, str(ports[0])],
        env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'], '-listen', f'127.0.0.1:{ports[1]}',
        '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
    clients = [httpx.Client(base_url=f'http://127.0.0.1:{number}',
        headers={'Authorization': 'Bearer '+tokens[0], 'Accept-Encoding': 'gzip'}, timeout=60) for number in ports]
    py, go = clients
    if baseline_binary:
        baseline_port = port()
        baseline_process = subprocess.Popen([baseline_binary, '-listen', f'127.0.0.1:{baseline_port}',
            '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        baseline_client = httpx.Client(base_url=f'http://127.0.0.1:{baseline_port}',
            headers={'Authorization': 'Bearer '+tokens[0], 'Accept-Encoding': 'gzip'}, timeout=60)
    compared = clients+([baseline_client] if baseline_client is not None else [])
    health_processes = processes+([baseline_process] if baseline_process is not None else [])
    for client, route, process in zip(compared, ('/health', '/go/health', '/go/health'), health_processes):
        for _ in range(150):
            try:
                if client.get(route).status_code == 200: break
            except httpx.TransportError: pass
            assert process.poll() is None, 'playback session probe startup failed'
            time.sleep(.1)
        else: raise RuntimeError('playback session probe startup timeout')
    route = '/api/playback/sessions'

    def same(authorization=None, status=200, query='', check_owner=None, grants=None, admin=False):
        global checks
        before = snapshot()
        headers = None if authorization is None else {'Authorization': authorization}
        replies = [client.get(route+query, headers=headers) for client in compared]
        assert all(response.status_code == status for response in replies), 'session list status differs'
        assert all(response.json() == replies[0].json() for response in replies[1:]), 'session list response differs'
        result = replies[0].json()
        if status == 200:
            for response in replies[1:]: native(response)
            assert isinstance(result, list) and all(set(row) == {'id', 'name', 'version'} for row in result), 'session summary shape differs'
            if check_owner is not None:
                synthetic = [row for row in result if row['id'] in fixture_ids]
                assert synthetic == expected(check_owner, grants or [], admin), 'session owner/scope/order contract differs'
        assert_unchanged(before)
        checks += 1
        return result

    def compression(index, expected_rows):
        global checks, compression_checks
        before = snapshot()
        for encoding in ('identity', 'gzip'):
            headers = {'Authorization': 'Bearer '+tokens[index], 'Accept-Encoding': encoding}
            responses = [client.get(route, headers=headers) for client in compared]
            assert all(response.status_code == 200 for response in responses), 'session encoding status differs'
            # httpx.content/json are decoded after gzip transport decompression.
            assert all(response.json() == expected_rows for response in responses), 'decoded session encoding response differs'
            for response in responses[1:]: native(response)
            assert all(response.headers.get('content-encoding') == responses[0].headers.get('content-encoding')
                for response in responses[1:]), 'session Content-Encoding differs'
            vary = [{part.strip().lower() for part in response.headers.get('vary', '').split(',') if part.strip()}
                for response in responses]
            assert all(value == vary[0] for value in vary[1:]), 'session Vary differs'
            large = len(responses[0].content) >= 2048
            assert (responses[0].headers.get('content-encoding') == 'gzip') == (encoding == 'gzip' and large), 'session gzip threshold differs'
            assert ('accept-encoding' in vary[0]) == large, 'session gzip negotiation Vary contract differs'
            checks += 1
            compression_checks += 1
        assert_unchanged(before)

    # GET never initializes a current/default session for a new user.
    assert same(check_owner=users[0], grants=[libraries[0]]) == []
    compression(0, [])
    with factory() as db:
        assert db.scalar(select(PlaybackSession.id).where(PlaybackSession.owner_id == users[0])) is None
    for auth in ('', 'Basic synthetic', 'Bearer invalid-synthetic'):
        same(authorization=auth, status=401)

    # Seed AFTER health-ready: startup recovery intentionally changes output
    # sessions, and must not be confused with mutations caused by this GET.
    with factory() as db:
        recording, track = str(uuid4()), str(uuid4())
        db.add(Recording(id=recording)); db.flush()
        db.add(ReleaseTrack(id=track, release_id=releases[0], recording_id=recording)); db.flush()
        db.add(FileAsset(id=assets[5], library_id=libraries[0], release_track_id=track,
            relative_path='deleted-session-no-audio.flac', content_hash='synthetic', size='0', mtime_ns='0',
            status='available', tags={}, raw_tags={}, search_text='synthetic'))
        db.flush()
        db.execute(delete(FileAsset).where(FileAsset.id == assets[5]))
        default_id = add_session(db, users[0])
        available_id = add_session(db, users[0], 'A available', entries([assets[0]]))
        missing_id = add_session(db, users[0], 'B missing', entries([assets[1]]))
        duplicate = entries([assets[0]])[0]
        duplicate_id = add_session(db, users[0], 'C duplicate entry', [duplicate, duplicate])
        live_queue = entries([assets[0], assets[1], assets[0]])
        state_id = add_session(db, users[0], 'D output state', live_queue, version=9,
            queue_version=4, repeat_mode='all', shuffled=True, ordered_ids=[row['id'] for row in live_queue],
            auto_dj={'enabled': False, 'message': 'synthetic disabled', 'distribution': {'counts': [1, 2]}},
            transport_revision=7, seek_revision=6, current_entry_id=live_queue[1]['id'],
            desired_state='playing', desired_position=12.25, playback_started_at='2020-01-01T00:00:00+00:00',
            listened_seconds=17.75, output_id=str(uuid4()), output_label='Synthetic output 🎵',
            output_generation=11, lease_digest=hashlib.sha256(b'synthetic-lease').hexdigest(), lease_until=time.time()+3600,
            report_sequence=13, reported_entry_id=live_queue[1]['id'], reported_revision=7,
            reported_state='playing', reported_position=15.5, reported_at=time.time()-10, reported_error='synthetic',
            updated_at='2020-01-02T00:00:00+00:00')
        foreign_id = add_session(db, users[0], 'E foreign library', entries([assets[2]]))
        mixed_id = add_session(db, users[0], 'F mixed scope', entries([assets[0], assets[2]]))
        deleted_id = add_session(db, users[0], 'G deleted asset', entries([assets[5]]))
        absent_id = add_session(db, users[0], 'H absent asset', entries([unknown_asset]))
        unavailable_id = add_session(db, users[0], 'I unavailable library', entries([assets[3]]))
        not_scanned_id = add_session(db, users[0], 'J not scanned library', entries([assets[4]]))
        # PostgreSQL INTEGER's largest valid version; the probe never changes
        # schema to manufacture an unsupported persistent version representation.
        large_version_id = add_session(db, users[0], 'K large version', entries([assets[0]]), version=2147483647)
        unicode_ids = [add_session(db, users[0], name, []) for name in ('é', 'e\u0301', 'Ａ', 'Straße', '한글', '音楽🎵')]
        other_id = add_session(db, users[1], 'A available', entries([assets[0]]))
        add_session(db, users[1], 'B empty', [])
        prefix = 'Synthetic '+nonce+' '
        owner_empty = add_session(db, 'owner', prefix+'A empty', [])
        owner_local = add_session(db, 'owner', prefix+'B local', entries([assets[0]]))
        owner_foreign = add_session(db, 'owner', prefix+'C foreign', entries([assets[2]]))
        owner_unavailable = add_session(db, 'owner', prefix+'D unavailable', entries([assets[3], assets[4]]))
        owner_absent = add_session(db, 'owner', prefix+'E nonexistent', entries([unknown_asset]))
        owner_deleted = add_session(db, 'owner', prefix+'F deleted', entries([assets[5]]))
        benchmark_ids = [add_session(db, users[2], f'Synthetic benchmark {index:03d}',
            entries([assets[0], assets[1]]*50)) for index in range(50)]
        db.commit()

    initial = snapshot()
    assert initial[default_id]['queue'] == [] and initial[default_id]['version'] == 1
    assert initial[state_id]['lease_until'] is not None and initial[state_id]['reported_state'] == 'playing'
    rows = same(check_owner=users[0], grants=[libraries[0]])
    visible = {row['id'] for row in rows}
    assert {default_id, available_id, missing_id, duplicate_id, state_id, large_version_id, *unicode_ids} == visible
    assert next(row for row in rows if row['id'] == large_version_id)['version'] == 2147483647
    assert other_id not in visible
    same(query='?offset=bad&limit=0&ignored=synthetic', check_owner=users[0], grants=[libraries[0]])
    other = same(authorization='Bearer '+tokens[1], check_owner=users[1], grants=[libraries[0]])
    assert len(other) == 2 and other_id in {row['id'] for row in other}

    # Configured administrator is owner with an empty Principal.library_ids;
    # it still rejects nonexistent physical assets. A DB token named owner is
    # restricted by its explicit scope and shares no administrator authority.
    administrator = 'Bearer '+os.environ['MUSIC_CORE_TOKEN']
    admin_rows = same(authorization=administrator, check_owner='owner', admin=True)
    admin_ids = {row['id'] for row in admin_rows} & owned_fixture_ids
    assert admin_ids == {owner_empty, owner_local, owner_foreign, owner_unavailable}
    fake_rows = same(authorization='Bearer '+tokens[3], check_owner='owner', grants=[libraries[0]])
    assert {row['id'] for row in fake_rows} & owned_fixture_ids == {owner_empty, owner_local}

    token_update(library_ids=[])
    assert {row['id'] for row in same(check_owner=users[0])} == {default_id, *unicode_ids}
    token_update(library_ids=libraries)
    all_scoped = same(check_owner=users[0], grants=libraries)
    assert {row['id'] for row in all_scoped} == visible | {foreign_id, mixed_id, unavailable_id, not_scanned_id}
    assert deleted_id not in {row['id'] for row in all_scoped} and absent_id not in {row['id'] for row in all_scoped}
    token_update(revoked=True)
    same(status=401)
    token_update(revoked=False, library_ids=[libraries[0]])
    assert_unchanged(initial)
    compression(0, rows)
    compression(2, expected(users[2], [libraries[0]]))

    # Same synthetic owner/rows, same queues and library grants on both servers.
    # Responses contain summaries only; 50 queues each have 100 entries but
    # only two distinct asset IDs, including a present missing original.
    measurements, stopped_expected = {}, {}
    for label, index in (('small-session-list', 0), ('sessions-50-queue-100', 2)):
        authorization = 'Bearer '+tokens[index]
        expected_rows = same(authorization=authorization, check_owner=users[index], grants=[libraries[0]])
        if index == 2:
            assert len(expected_rows) == 50 and {row['id'] for row in expected_rows} == set(benchmark_ids)
        stopped_expected[index] = expected_rows
        headers = {'Authorization': authorization}
        before = snapshot()
        for client in clients:
            for _ in range(10):
                response = client.get(route, headers=headers)
                assert response.status_code == 200 and response.json() == expected_rows
        samples, cpu_used = [[], []], [0, 0]
        for target in (0, 1, 1, 0):
            before_cpu = cpu(processes[target].pid)
            for _ in range(40):
                begin = time.perf_counter(); response = clients[target].get(route, headers=headers)
                assert response.status_code == 200
                samples[target].append((time.perf_counter()-begin)*1000)
                assert response.json() == expected_rows, 'matched playback session workload differs'
                if target == 1: native(response)
            cpu_used[target] += cpu(processes[target].pid)-before_cpu
        assert_unchanged(before)
        measurements[label] = {name: {**stats(samples[target]),
            'application_cpu_ms_per_request': round(cpu_used[target]/80, 3)}
            for target, name in enumerate(('python', 'go'))}
    resources = {label: memory(process.pid) for label, process in zip(('python', 'go'), processes)}
    assert_unchanged(initial)

    go_before_after = {}
    if baseline_client is not None:
        actors = [(baseline_client, baseline_process), (go, processes[1])]
        for label, index in (('small-session-list', 0), ('sessions-50-queue-100', 2)):
            expected_rows = stopped_expected[index]
            headers = {'Authorization': 'Bearer '+tokens[index], 'Accept-Encoding': 'gzip'}
            before = snapshot()
            for client, process in actors:
                for _ in range(10):
                    response = client.get(route, headers=headers)
                    assert response.status_code == 200 and response.json() == expected_rows, 'baseline session warmup differs'
                    native(response)
            samples, cpu_used = [[], []], [0, 0]
            for target in (0, 1, 1, 0):
                client, process = actors[target]
                before_cpu = cpu(process.pid)
                for _ in range(40):
                    begin = time.perf_counter(); response = client.get(route, headers=headers)
                    assert response.status_code == 200
                    samples[target].append((time.perf_counter()-begin)*1000)
                    assert response.json() == expected_rows, 'baseline session workload differs'
                    native(response)
                cpu_used[target] += cpu(process.pid)-before_cpu
            assert_unchanged(before)
            go_before_after[label] = {name: {'raw_ms': samples[target],
                'application_cpu_ms_per_request': round(cpu_used[target]/80, 3)}
                for target, name in enumerate(('before', 'go'))}

    processes[0].terminate(); processes[0].wait(timeout=15)
    before = snapshot()
    for index, expected_rows in stopped_expected.items():
        response = go.get(route, headers={'Authorization': 'Bearer '+tokens[index]})
        assert response.status_code == 200 and response.json() == expected_rows; native(response)
    response = go.get(route, headers={'Authorization': administrator})
    assert response.status_code == 200 and response.json() == admin_rows; native(response)
    token_update(library_ids=[])
    response = go.get(route)
    assert response.status_code == 200 and response.json() == expected(users[0], []); native(response)
    token_update(library_ids=libraries)
    response = go.get(route)
    assert response.status_code == 200 and response.json() == all_scoped; native(response)
    token_update(revoked=True)
    assert go.get(route).status_code == 401
    assert_unchanged(before)
    print(json.dumps({**({'go_before_after': go_before_after} if baseline_client is not None else {}),
        'playback_session_http_contracts_passed': checks,
        'unchanged_full_session_state_checks': state_checks,
        'synthetic_session_rows_checked': len(fixture_ids),
        'state_columns_per_session_checked': len(PlaybackSession.__table__.columns),
        'gzip_identity_contract_pairs_passed': compression_checks,
        'initial_empty_list_does_not_initialize_session': True,
        'invisible_and_unauthorized_list_state_unchanged': True,
        'empty_duplicates_missing_foreign_deleted_absent_and_unicode': True,
        'administrator_vs_database_owner_scope_and_revocation': True,
        'large_version': 2147483647, 'python_stopped_native_sessions_and_live_authorization': True,
        'benchmark_sessions': 50, 'queue_entries_per_benchmark_session': 100,
        'http': measurements, 'process_memory': resources,
        'conditions': {'database': 'disposable PostgreSQL production clone; synthetic session/asset targets',
            'transport': 'same host loopback HTTP keep-alive', 'audio_io': False,
            'accept_encoding': 'gzip explicitly requested for both benchmark implementations',
            'sequence': 'ABBA 40 per block; 80 per implementation/workload', 'warmup_per_workload': 10,
            'cpu_scope': 'application user+system ticks; PostgreSQL excluded',
            'cpu_resolution_ms': 1000/os.sysconf('SC_CLK_TCK'),
            'memory': 'single observation after session list workloads; PostgreSQL excluded',
            'fixture_seeding': 'after Python startup recovery; SQLAlchemy defaults, schema unchanged'}}))
finally:
    for client in clients+([baseline_client] if baseline_client is not None else []): client.close()
    for process in reversed(processes+([baseline_process] if baseline_process is not None else [])):
        if process.poll() is None:
            process.terminate()
            try: process.wait(timeout=15)
            except subprocess.TimeoutExpired: process.kill(); process.wait()
    engine.dispose()
