"""Token issuance/revocation contracts and workloads on a disposable clone.

Credentials, response tokens and database URLs stay in memory. The transport
runner owns clone/stage cleanup; this probe stops every child it starts.
"""
import base64
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import math
import os
from pathlib import Path
import re
import secrets
import socket
import statistics
import subprocess
import sys
import time
from uuid import UUID, uuid4

import httpx
from sqlalchemy import select
from sqlalchemy.engine import make_url
from core.models import database, ApiToken, Library, Release, Recording, ReleaseTrack, FileAsset


assert make_url(os.environ['MUSIC_DATABASE_URL']).database.startswith('musiccore_go_probe_')
stage = Path.cwd().resolve()
assert stage.parent == Path('/var/tmp') and stage.name.startswith('musiccore-go-probe-')
engine, factory = database(os.environ['MUSIC_DATABASE_URL'])
libraries = [str(uuid4()), str(uuid4())]
releases = [str(uuid4()), str(uuid4())]
fake_owner_secret = secrets.token_urlsafe(32)
fake_owner_id = str(uuid4())
with factory() as db:
    for index in range(2):
        db.add(Library(id=libraries[index], name='Synthetic token library',
            root=str(stage/f'tokens-no-audio-{index}'), root_identity='synthetic', status='available'))
    db.flush()
    for index in range(2):
        recording, track = str(uuid4()), str(uuid4())
        db.add(Release(id=releases[index], library_id=libraries[index], grouping_key='synthetic', title=f'Synthetic token album {index}'))
        db.add(Recording(id=recording))
        db.flush()
        db.add(ReleaseTrack(id=track, release_id=releases[index], recording_id=recording))
        db.flush()
        db.add(FileAsset(library_id=libraries[index], release_track_id=track,
            relative_path=f'token-no-audio-{index}.flac', content_hash='synthetic', size='0', mtime_ns='0',
            status='available', catalog_duplicate=False, raw_tags={}, search_text='synthetic',
            tags={'title': 'Synthetic token track', 'album': f'Synthetic token album {index}',
                  'artist': 'Synthetic token artist', 'duration': 1, 'codec': 'flac'}))
    db.add(ApiToken(id=fake_owner_id, user_id='owner', library_ids=[libraries[0]],
        digest=hashlib.sha256(fake_owner_secret.encode()).hexdigest()))
    db.commit()


def port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def cpu(pid):
    fields = Path(f'/proc/{pid}/stat').read_text().rsplit(') ', 1)[1].split()
    return (int(fields[11])+int(fields[12]))*1000/os.sysconf('SC_CLK_TCK')


def memory(pid):
    values = {line.split(':', 1)[0]: float(line.split(':', 1)[1].split()[0])/1024
              for line in Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines() if ':' in line}
    return {'rss_mib': values['Rss'], 'uss_mib': values['Private_Clean']+values['Private_Dirty']}


def native(response):
    assert response.headers.get('x-music-core-tokens') == 'go-postgresql', 'token operation delegated'
    assert response.headers.get('cache-control') == 'no-store', 'token response cache contract'


checks = 0
observed_ids, observed_secrets = set(), set()


def inspect_issued(response, body, *, is_go):
    global checks
    assert response.status_code == 201, 'token issuance status differs'
    if is_go:
        native(response)
    result = response.json()
    assert set(result) == {'id', 'token', 'user_id'}, 'token issuance shape differs'
    assert result['user_id'] == body['user_id'], 'issued token user differs'
    assert str(UUID(result['id'])) == result['id'] and UUID(result['id']).version == 4, 'token id contract'
    assert re.fullmatch(r'[A-Za-z0-9_-]{43}', result['token']), 'token encoding contract'
    assert len(base64.urlsafe_b64decode(result['token']+'=')) == 32, 'token entropy length contract'
    assert result['id'] not in observed_ids and result['token'] not in observed_secrets, 'token issuance collision'
    observed_ids.add(result['id'])
    observed_secrets.add(result['token'])
    with factory() as db:
        row = db.get(ApiToken, result['id'])
        assert row is not None and not row.revoked, 'issued token was not committed'
        assert row.user_id == body['user_id'] and row.library_ids == body['library_ids'], 'ordered token scope differs'
        assert row.digest == hashlib.sha256(result['token'].encode()).hexdigest(), 'token digest differs'
        assert result['token'] not in (row.id, row.user_id, row.digest, *row.library_ids), 'raw credential stored'
    checks += 1
    return result


def scope_change(ident, libraries):
    with factory() as db:
        db.get(ApiToken, ident).library_ids = libraries
        db.commit()


def canonical(page):
    for item in page.get('items', []):
        item['artist_refs'] = sorted(item.get('artist_refs', []), key=lambda row: (row['id'], row['name']))
    return page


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
try:
    processes.append(subprocess.Popen([sys.executable, '-c', launch, str(ports[0])],
        env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
    processes.append(subprocess.Popen([os.environ['GO_CATALOG_BINARY'], '-listen', f'127.0.0.1:{ports[1]}',
        '-backend', f'http://127.0.0.1:{ports[0]}'], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL))
    clients = [httpx.Client(base_url=f'http://127.0.0.1:{number}',
        headers={'Authorization': 'Bearer '+os.environ['MUSIC_CORE_TOKEN']}, timeout=30) for number in ports]
    for client, route, process in zip(clients, ('/health', '/go/health'), processes):
        for _ in range(150):
            try:
                if client.get(route).status_code == 200:
                    break
            except httpx.TransportError:
                pass
            if process.poll() is not None:
                raise RuntimeError('token probe startup failed')
            time.sleep(.1)
        else:
            raise RuntimeError('token probe startup timeout')

    def issue(index, body):
        return inspect_issued(clients[index].post('/api/tokens', json=body), body, is_go=index == 1)

    def same_error(method, route, status, **kwargs):
        global checks
        replies = [client.request(method, route, **kwargs) for client in clients]
        assert all(response.status_code == status for response in replies), 'token error status differs'
        assert replies[0].json() == replies[1].json(), 'token error detail differs'
        checks += 1
        return replies[0].json()

    def read_scope(secret, expected, status=200, *, python=True):
        global checks
        replies = [client.get('/api/browse/albums', params={'sort': 'title', 'limit': 100},
            headers={'Authorization': 'Bearer '+secret}) for client in (clients if python else [clients[1]])]
        assert all(response.status_code == status for response in replies), 'issued token read status differs'
        if status == 200:
            assert replies[-1].headers.get('x-music-core-catalog') == 'go-postgresql', 'issued token read delegated'
            pages = [canonical(response.json()) for response in replies]
            assert all(page == pages[0] for page in pages), 'issued token catalog differs'
            assert pages[0]['total'] == len(expected), 'issued token scope total differs'
            assert {item['id'] for item in pages[0]['items']} == set(expected), 'issued token scope leaked'
        elif len(replies) == 2:
            assert replies[0].json() == replies[1].json(), 'revoked token error differs'
        checks += 1

    # Both issuers store the literal array, including repetitions and its order.
    ordered = [libraries[1], libraries[0], libraries[1]]
    body = {'user_id': 'synthetic-token-reader', 'library_ids': ordered}
    issued = [issue(index, body) for index in range(2)]
    for result in issued:
        read_scope(result['token'], releases)
        scope_change(result['id'], [libraries[0]])
        read_scope(result['token'], [releases[0]])
        scope_change(result['id'], [])
        read_scope(result['token'], [])
        scope_change(result['id'], ordered)
        read_scope(result['token'], releases)
    for index in range(2):
        restricted = issue(index, {'user_id': 'synthetic-empty-token', 'library_ids': []})
        read_scope(restricted['token'], [])

    # user_id == owner in a database row never confers administrator rights.
    auth_cases = [('', 401), ('Basic synthetic', 401), ('Bearer invalid-synthetic', 401),
                  ('Bearer '+issued[0]['token'], 403), ('Bearer '+fake_owner_secret, 403)]
    for authorization, status in auth_cases:
        for forged in (False, True):
            headers = {'Authorization': authorization}
            if forged:
                headers.update({'Forwarded': 'for=127.0.0.1;host=localhost', 'X-Forwarded-Host': 'localhost',
                    'X-Forwarded-For': '100.64.0.1', 'Tailscale-User-Login': 'owner'})
            same_error('POST', '/api/tokens', status, json=body, headers=headers)
            same_error('DELETE', '/api/tokens/'+issued[0]['id'], status, headers=headers)

    for invalid in ({'user_id': 'owner', 'library_ids': []},
                    {**body, 'library_ids': [str(uuid4())]},
                    {**body, 'library_ids': [libraries[0].upper()]},
                    {**body, 'library_ids': ['\x00']}, {**body, 'library_ids': ['曲🎵']},
                    {**body, 'library_ids': ['']}):
        same_error('POST', '/api/tokens', 400, json=invalid)
    invalid_models = [None, [], {}, {'user_id': 'reader'}, {'library_ids': []},
        {**body, 'user_id': 'reader\n'}, {**body, 'user_id': ' reader'}, {**body, 'user_id': 'a'*101},
        {**body, 'user_id': 'é'}, {**body, 'user_id': None}, {**body, 'user_id': 1},
        {**body, 'library_ids': None}, {**body, 'library_ids': [1]},
        {**body, 'library_ids': [libraries[0]]*101}, {**body, 'extra': True}]
    for invalid in invalid_models:
        same_error('POST', '/api/tokens', 422, content=json.dumps(invalid).encode(),
                   headers={'Content-Type': 'application/json'})
    for raw in (b'{', b'{} {}'):
        same_error('POST', '/api/tokens', 422, content=raw, headers={'Content-Type': 'application/json'})
    # JSON encodings that the bounded Go parser delegates retain Python behavior.
    for encoding in ('utf-8-sig', 'utf-16'):
        raw = json.dumps({**body, 'user_id': 'owner'}).encode(encoding)
        same_error('POST', '/api/tokens', 400, content=raw, headers={'Content-Type': 'application/json'})

    for ident in (str(uuid4()), 'not-a-token-id', issued[0]['id'].upper()):
        assert same_error('DELETE', '/api/tokens/'+ident, 404) == {'detail': 'Not Found'}
    # Revoke the Python token in Go and the Go token in Python, twice each.
    for issuer, result in enumerate(issued):
        revoker = 1-issuer
        for _ in range(2):
            response = clients[revoker].delete('/api/tokens/'+result['id'])
            assert response.status_code == 200 and response.json() == {'revoked': True}, 'token repeat revoke differs'
            if revoker == 1:
                native(response)
            checks += 1
        with factory() as db:
            assert db.get(ApiToken, result['id']).revoked, 'token revocation not committed'
        read_scope(result['token'], [], status=401)

    # Identical create bodies and initially active revoke targets for both runs.
    # Preparation and contract inspection are outside the measured HTTP interval.
    benchmark_body = {'user_id': 'synthetic-token-benchmark', 'library_ids': ordered}
    revoke_ids = [[str(uuid4()) for _ in range(90)] for _ in range(2)]
    with factory() as db:
        for group in revoke_ids:
            for ident in group:
                db.add(ApiToken(id=ident, user_id=benchmark_body['user_id'], library_ids=ordered,
                    digest=hashlib.sha256(secrets.token_bytes(32)).hexdigest()))
        db.commit()
    measurements = {}
    for workload in ('create', 'revoke'):
        offsets = [0, 0]

        def request(index):
            if workload == 'create':
                return clients[index].post('/api/tokens', json=benchmark_body)
            ident = revoke_ids[index][offsets[index]]
            offsets[index] += 1
            return clients[index].delete('/api/tokens/'+ident)

        expected_status = 201 if workload == 'create' else 200
        for index in (0, 1):
            for _ in range(10):
                response = request(index)
                assert response.status_code == expected_status, 'token warmup failed'
                if index == 1:
                    native(response)
        samples, cpu_used = [[], []], [0, 0]
        for index in (0, 1, 1, 0):
            before = cpu(processes[index].pid)
            for _ in range(40):
                started = time.perf_counter()
                response = request(index)
                elapsed = (time.perf_counter()-started)*1000
                assert response.status_code == expected_status, 'token benchmark failed'
                if index == 1:
                    native(response)
                samples[index].append(elapsed)
            cpu_used[index] += cpu(processes[index].pid)-before
        measurements[workload] = {label: {'median_ms': round(statistics.median(samples[index]), 3),
            'p95_ms': round(sorted(samples[index])[math.ceil(.95*len(samples[index]))-1], 3),
            'trials': 80, 'raw_ms': samples[index],
            'application_cpu_ms_per_request': round(cpu_used[index]/80, 3)}
            for index, label in enumerate(('python', 'go'))}
    process_memory = {label: memory(process.pid) for label, process in zip(('python', 'go'), processes)}

    processes[0].terminate()
    processes[0].wait(timeout=15)
    offline_body = {'user_id': 'synthetic-offline-token', 'library_ids': [libraries[0]]}
    offline = issue(1, offline_body)
    read_scope(offline['token'], [releases[0]], python=False)
    response = clients[1].delete('/api/tokens/'+offline['id'])
    assert response.status_code == 200 and response.json() == {'revoked': True}
    native(response)
    read_scope(offline['token'], [], status=401, python=False)
    response = clients[1].delete('/api/tokens/'+offline['id'])
    assert response.status_code == 200 and response.json() == {'revoked': True}
    native(response)
    response = clients[1].delete('/api/tokens/'+str(uuid4()))
    assert response.status_code == 404 and response.json() == {'detail': 'Not Found'}
    for authorization in ('', 'Bearer '+fake_owner_secret):
        response = clients[1].post('/api/tokens', json=offline_body, headers={'Authorization': authorization,
            'X-Forwarded-Host': 'localhost', 'Tailscale-User-Login': 'owner'})
        assert response.status_code == (401 if authorization == '' else 403), 'native stopped-backend auth differs'
    with ThreadPoolExecutor(max_workers=20) as pool:
        replies = list(pool.map(lambda _: clients[1].post('/api/tokens', json=offline_body), range(20)))
    concurrent = [inspect_issued(response, offline_body, is_go=True) for response in replies]
    assert len({result['id'] for result in concurrent}) == len({result['token'] for result in concurrent}) == 20
    read_scope(concurrent[0]['token'], [releases[0]], python=False)

    print(json.dumps({'http_contracts_passed': checks, 'input_fallback_passed': True,
        'cross_implementation_tokens_passed': True, 'scope_changes_and_revocation_passed': True,
        'database_owner_is_not_admin_passed': True, 'forged_identity_headers_passed': True,
        'plaintext_not_stored_passed': True, 'ordered_duplicate_libraries_passed': True,
        'python_stopped_create_revoke_read_passed': True, 'concurrent_unique_issuance_passed': 20,
        'conditions': {'database': 'disposable PostgreSQL clone; synthetic mutations only',
            'transport': 'same-host loopback HTTP keep-alive', 'sequence': 'ABBA 40 per block; 80 per implementation/workload',
            'warmup_per_workload': 10, 'revoke_targets': 'distinct initially active synthetic tokens',
            'memory': 'one observation after create/revoke workloads; PostgreSQL excluded',
            'cpu': 'application process only; PostgreSQL and probe excluded', 'original_media_read': False},
        'http': measurements, 'process_memory': process_memory}))
finally:
    for client in clients:
        client.close()
    for process in reversed(processes):
        if process.poll() is None:
            process.terminate()
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
    engine.dispose()
