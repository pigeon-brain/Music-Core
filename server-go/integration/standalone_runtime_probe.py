"""Full Python/standalone-Go workload and real TCP lifecycle; synthetic data only.

This is an HTTP transport soak, not audible device playback. Raw credentials,
ticket URLs and response payloads are never written to evidence.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import math
import os
from pathlib import Path
import secrets
import shutil
import socket
import statistics
import subprocess
import sys
import threading
import time
import urllib.parse
import uuid

import httpx
from mutagen.flac import FLAC
import psycopg
from psycopg import sql


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ('binary', 'corpus', 'ffmpeg', 'controller-dir', 'evidence-dir'):
        parser.add_argument('--' + name, type=Path, required=True)
    parser.add_argument('--database-url', required=True)
    parser.add_argument('--duration-seconds', type=int, default=180)
    parser.add_argument('--tracks', type=int, default=256)
    parser.add_argument('--trials', type=int, default=40)
    args = parser.parse_args()
    url = urllib.parse.urlsplit(args.database_url)
    if (url.scheme != 'postgresql' or not url.path.lstrip('/').startswith('musiccore_go_probe_')
            or url.password or 'options' in dict(urllib.parse.parse_qsl(url.query))):
        parser.error('Select an existing password-free disposable management DB.')
    if not 60 <= args.duration_seconds <= 600 or not 1 <= args.tracks <= 2000 or not 10 <= args.trials <= 200:
        parser.error('Duration 60..600, tracks 1..2000 and trials 10..200 are supported; long soaks are canceled.')
    run = args.evidence_dir.resolve()
    run.mkdir(mode=0o700, parents=True, exist_ok=False)
    music = run / 'music'
    music.mkdir()
    hashes = {}
    for index in range(args.tracks):
        path = music / f'track-{index:04}.flac'
        shutil.copyfile(args.corpus.resolve() / 'tagged.flac', path)
        tags = FLAC(path)
        tags['title'] = f'Synthetic track {index:04}'
        tags['album'] = f'Synthetic album {index // 8:03}'
        tags['artist'] = f'Synthetic artist {index // 32:03}'
        tags['albumartist'] = tags['artist']
        tags['tracknumber'] = str(index % 8 + 1)
        tags.save()
        hashes[path.name] = hashlib.sha256(path.read_bytes()).hexdigest()
    name = 'musiccore_go_probe_runtime_' + uuid.uuid4().hex
    dsn = urllib.parse.urlunsplit(url._replace(path='/' + name))
    owner = secrets.token_urlsafe(32)
    clean = {k: v for k, v in os.environ.items() if not k.startswith(('MUSIC_', 'NAVIDROME_'))
             and k not in ('PGPASSWORD', 'PGPASSFILE', 'PGSERVICE', 'PGSERVICEFILE')}
    env = dict(clean, MUSIC_DATABASE_URL=dsn, MUSIC_CORE_TOKEN=owner,
               MUSIC_ALLOWED_ROOTS=json.dumps([str(music)]), MUSIC_CONTROLLER_DIR=str(args.controller_dir.resolve()),
               MUSIC_STATE_DIR=str(run / 'state'), MUSIC_FFMPEG=str(args.ffmpeg.resolve()),
               MUSIC_TRANSCODE_CACHE_DIR=str(run / 'transcodes'), MUSIC_ARTWORK_CACHE_DIR=str(run / 'artwork'),
               MUSIC_SCAN_ON_STARTUP='false', MUSIC_SCAN_INTERVAL_SECONDS='0', MUSIC_ARTWORK_PRECACHE='true',
               MUSIC_SOURCE_PLAYLIST_SYNC_INTERVAL_SECONDS='86400')
    ports = []
    for _ in range(2):
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            ports.append(sock.getsockname()[1])
    logs, processes, clients = [], {}, {}
    created = False
    checks = []
    result = {'checks': checks, 'conditions': {'tracks': args.tracks, 'trials_per_ABBA_leg': args.trials,
        'python_version': sys.version.split()[0], 'artwork_precache': True,
        'scope': 'same synthetic PostgreSQL/catalog/files, full Core process and children; PostgreSQL/OS/player excluded'},
        'binary_sha256': hashlib.sha256(args.binary.read_bytes()).hexdigest()}

    def check(label):
        checks.append(label)
        print('PASS', label, flush=True)

    def call(label, method, path, body=None, token=owner, wanted=200, headers=None):
        auth = {'Authorization': 'Bearer ' + token} if token else {}
        response = clients[label].request(method, path, json=body, headers={**auth, **(headers or {})})
        assert response.status_code == wanted, (label, method, path.split('?')[0], response.status_code, wanted)
        return response

    def memory(process):
        pending, seen, rss, uss, cpu = [process.pid], set(), 0.0, 0.0, 0.0
        while pending:
            pid = pending.pop()
            if pid in seen:
                continue
            seen.add(pid)
            try:
                root = Path('/proc') / str(pid)
                pending.extend(map(int, (root / 'task' / str(pid) / 'children').read_text().split()))
                rows = {line.split(':', 1)[0]: float(line.split(':', 1)[1].split()[0]) / 1024
                        for line in (root / 'smaps_rollup').read_text().splitlines() if ':' in line}
                rss += rows['Rss']
                uss += rows['Private_Clean'] + rows['Private_Dirty']
                fields = (root / 'stat').read_text().rsplit(') ', 1)[1].split()
                cpu += (int(fields[11]) + int(fields[12])) / os.sysconf('SC_CLK_TCK')
            except FileNotFoundError:
                pass  # A short-lived converter may already have exited.
        return {'rss_mib': round(rss, 3), 'uss_mib': round(uss, 3), 'cpu_seconds': cpu, 'processes': len(seen)}

    def start(label):
        log = (run / (label + '-server.log')).open('wb')
        logs.append(log)
        if label == 'go':
            argv = [str(args.binary.resolve()), '-standalone', '-listen', f'127.0.0.1:{ports[0]}']
        else:
            launch = ('from dataclasses import replace;from core.settings import Settings;'
                'from core.api import create_app;import uvicorn,sys;'
                's=replace(Settings.from_env(),local_origins=[],tailscale_origins=[]);'
                "uvicorn.run(create_app(s),host='127.0.0.1',port=int(sys.argv[1]),proxy_headers=False,log_level='error')")
            argv = [sys.executable, '-c', launch, str(ports[1])]
        child_env = env if label == 'go' else dict(env, MUSIC_DATABASE_URL=dsn.replace('postgresql://', 'postgresql+psycopg://', 1))
        process = subprocess.Popen(argv, cwd=run, env=child_env, stdout=log, stderr=log)
        processes[label] = process
        clients[label] = httpx.Client(base_url=f'http://127.0.0.1:{ports[0 if label == "go" else 1]}', timeout=30)
        for _ in range(200):
            assert process.poll() is None, label + ' startup failed; see owned log'
            try:
                health = call(label, 'GET', '/health').json()
                if label == 'go':
                    assert health['python_fallback'] is False
                return
            except httpx.TransportError:
                time.sleep(.05)
        raise AssertionError(label + ' readiness timed out')

    def stop(label):
        process = processes.pop(label, None)
        if process is not None and process.poll() is None:
            process.terminate()
            try:
                process.wait(timeout=8)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=3)
                raise AssertionError(label + ' did not stop gracefully')
        client = clients.pop(label, None)
        if client is not None:
            client.close()

    try:
        with psycopg.connect(args.database_url, autocommit=True) as db:
            db.execute(sql.SQL('CREATE DATABASE {} TEMPLATE template0').format(sql.Identifier(name)))
            created = True
        initialized = subprocess.run([str(args.binary.resolve()), '-initialize-database'], env=env,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=30)
        assert initialized.returncode == 0, 'synthetic schema initialization failed'
        start('go')
        library = call('go', 'POST', '/api/libraries', {'name': 'Synthetic runtime workload', 'path': str(music)}, wanted=201).json()
        started = time.monotonic()
        scan = call('go', 'POST', '/api/libraries/' + library['id'] + '/scan', {}).json()
        result['scan_seconds'] = round(time.monotonic() - started, 3)
        assert scan['status'] == 'complete' and scan['added'] == args.tracks
        catalog = call('go', 'POST', '/api/catalog/query', {'limit': 100}).json()
        assert catalog['total'] == args.tracks
        asset = catalog['items'][0]
        aid = asset['id']
        expected = (music / asset['relative_path']).read_bytes() if 'relative_path' in asset else None
        if expected is None:
            with psycopg.connect(dsn) as db:
                relative = db.execute('SELECT relative_path FROM file_assets WHERE id=%s', (aid,)).fetchone()[0]
            expected = (music / relative).read_bytes()
        check('full standalone scan publishes synthetic catalog without Python')
        preset_path = '/api/filter-presets/' + str(uuid.uuid4())
        recipe_path = '/api/mix/recipes/' + str(uuid.uuid4())
        for path in (preset_path, recipe_path):
            call('go', 'PUT', path, {}, wanted=422)
            call('go', 'PUT', path, {}, token='synthetic-invalid', wanted=401)
        preset_body = {'operation_id': str(uuid.uuid4()), 'user_id': 'owner', 'expected_version': 0,
            'name': 'Synthetic saved rule', 'rule': {'kind': 'condition', 'field': 'title', 'op': 'contains', 'value': 'Synthetic'}}
        preset = call('go', 'PUT', preset_path, preset_body).json()
        assert call('go', 'PUT', preset_path, preset_body).json() == preset
        call('go', 'DELETE', preset_path, {'operation_id': str(uuid.uuid4()), 'user_id': 'owner', 'expected_version': preset['version']})
        recipe = call('go', 'PUT', recipe_path, {'name': 'Synthetic mix rule', 'expected_version': 0,
            'recipe': {'sources': [{'name': 'Synthetic library'}]}}).json()
        call('go', 'DELETE', recipe_path + '?expected_version=' + str(recipe['version']))
        check('native saved-rule and mix errors plus valid CRUD and receipt replay')
        start('python')
        workloads = [('catalog', 'POST', '/api/catalog/query', {'limit': 100}),
            ('albums', 'GET', '/api/browse/albums?limit=30', None),
            ('artists', 'GET', '/api/browse/artists?limit=30', None),
            ('properties', 'GET', '/api/assets/' + aid + '/properties', None)]
        timings = {}
        for label, method, path, body in workloads:
            a = call('python', method, path, body)
            b = call('go', method, path, body)
            assert a.json() == b.json(), label + ' response contract differs'
            for implementation in ('python', 'go'):
                for _ in range(10):
                    call(implementation, method, path, body)
            samples = {'python': [], 'go': []}
            cpu = {'python': 0.0, 'go': 0.0}
            for implementation in ('python', 'go', 'go', 'python'):
                before = memory(processes[implementation])['cpu_seconds']
                for _ in range(args.trials):
                    begin = time.perf_counter()
                    call(implementation, method, path, body)
                    samples[implementation].append((time.perf_counter() - begin) * 1000)
                cpu[implementation] += memory(processes[implementation])['cpu_seconds'] - before
            timings[label] = {implementation: {'median_ms': round(statistics.median(values), 3),
                'p95_ms': round(sorted(values)[math.ceil(.95 * len(values)) - 1], 3), 'requests': len(values),
                'core_cpu_ms_per_request': round(cpu[implementation] * 1000 / len(values), 3)}
                for implementation, values in samples.items()}
        result['http_ABBA'] = timings
        result['full_core_memory_after_workload'] = {label: memory(process) for label, process in processes.items()}
        check('same-DB full Python and standalone Go responses and ABBA workload')
        stop('python')  # Only Go owns playback mutation/recovery from here onward.
        reader = call('go', 'POST', '/api/tokens', {'user_id': 'synthetic-runtime-reader', 'library_ids': [library['id']]}, wanted=201).json()
        token = reader['token']
        session = call('go', 'POST', '/api/playback/sessions', {'id': str(uuid.uuid4()), 'name': 'Synthetic transport session'}, token=token, wanted=201).json()
        session_id = session['id']
        state = call('go', 'POST', '/api/playback/sessions/' + session_id + '/commands',
            {'command_id': str(uuid.uuid4()), 'expected_version': session['version'], 'action': 'replace',
             'source': {'asset_ids': [aid, aid]}, 'play_when_ready': False}, token=token).json()
        ticket = call('go', 'POST', '/api/assets/' + aid + '/playback-ticket', {}, token=token).json()['url']
        first_ticket = ticket
        assert call('go', 'GET', ticket, token='').content == expected
        media_hash = hashlib.sha256(expected).hexdigest()
        # The source ticket remains in memory; auth refresh really reads PG.
        ready, ended = threading.Event(), threading.Event()
        event_kinds = []
        event_errors = []

        def events():
            try:
                with httpx.Client(base_url=clients['go'].base_url, timeout=35) as client:
                    with client.stream('GET', '/api/playback/events', headers={'Authorization': 'Bearer ' + token}) as response:
                        assert response.status_code == 200
                        for line in response.iter_lines():
                            if line.startswith('event: '):
                                event_kinds.append(line[7:])
                                ready.set()
            except Exception as error:
                event_errors.append(type(error).__name__)
            finally:
                ended.set()

        thread = threading.Thread(target=events, daemon=True)
        thread.start()
        assert ready.wait(5), 'SSE readiness timed out'
        began = time.monotonic()
        last_issue = began
        renewals = 0
        count = 0
        snapshots = [memory(processes['go'])]
        with ThreadPoolExecutor(max_workers=4) as workers:
            while time.monotonic() - began < args.duration_seconds:
                if time.monotonic() - last_issue >= 30:
                    ticket = call('go', 'POST', '/api/assets/' + aid + '/playback-ticket', {}, token=token).json()['url']
                    last_issue = time.monotonic()
                    renewals += 1
                def workload(_):
                    raw = call('go', 'GET', ticket, token='').content
                    assert hashlib.sha256(raw).hexdigest() == media_hash
                    assert call('go', 'GET', ticket, token='', headers={'Range': 'bytes=0-31'}, wanted=206).content == expected[:32]
                    call('go', 'POST', '/api/catalog/query', {'limit': 100}, token=token)
                    return 3
                count += sum(workers.map(workload, range(4)))
                if count % 120 == 0:
                    snapshots.append(memory(processes['go']))
                time.sleep(.1)
        result['transport_soak'] = {'duration_seconds': round(time.monotonic() - began, 3), 'requests': count,
            'concurrent_clients': 4, 'ticket_renewals': renewals, 'memory_samples': snapshots, 'audible_playback_verified': False}
        assert renewals > 0, 'long transport did not renew its media ticket'
        assert not ended.is_set() and 'heartbeat' in event_kinds, 'healthy long SSE closed before revocation'
        call('go', 'DELETE', '/api/tokens/' + reader['id'])
        assert ended.wait(30), 'revoked SSE token did not close'
        thread.join(timeout=1)
        assert not event_errors, ('SSE transport failed', event_errors)
        call('go', 'GET', ticket, token='', wanted=403)
        call('go', 'GET', first_ticket, token='', wanted=403)
        call('go', 'GET', '/api/playback/events', token=token, wanted=401)
        result['transport_soak']['SSE_event_counts'] = {kind: event_kinds.count(kind) for kind in set(event_kinds)}
        check('concurrent original SHA/Range/catalog traffic plus long SSE and token revocation')
        stop('go')
        start('go')
        call('go', 'GET', '/api/playback/sessions/' + session_id, wanted=404)
        replacement = call('go', 'POST', '/api/tokens', {'user_id': 'synthetic-runtime-reader',
            'library_ids': [library['id']]}, wanted=201).json()
        current = call('go', 'GET', '/api/playback/sessions/' + session_id, token=replacement['token']).json()
        assert [entry['asset_id'] for entry in current['queue']] == [aid, aid]
        call('go', 'GET', ticket, token='', wanted=403)
        catalog = call('go', 'POST', '/api/catalog/query', {'limit': 100}).json()
        assert catalog['total'] == args.tracks
        for path in music.iterdir():
            assert hashlib.sha256(path.read_bytes()).hexdigest() == hashes[path.name]
        check('native restart preserves duplicate queue catalog revocation and original files')
        result['success'] = True
    finally:
        for label in list(processes):
            stop(label)
        for log in logs:
            log.close()
        if created:
            with psycopg.connect(args.database_url, autocommit=True) as db:
                db.execute(sql.SQL('DROP DATABASE {} WITH (FORCE)').format(sql.Identifier(name)))
            result['owned_database_removed'] = True
        (run / 'result.json').write_text(json.dumps(result, ensure_ascii=False, indent=2) + '\n')
        if result.get('success'):
            shutil.rmtree(music)
            for folder in ('state', 'transcodes', 'artwork'):
                if (run / folder).exists():
                    shutil.rmtree(run / folder)
        print('Evidence:', run / 'result.json', flush=True)


if __name__ == '__main__':
    main()
