import json
import threading
import time
from datetime import timedelta

from conftest import make_song
from core.jobs import ScanJobs
from core.models import Library, RemoteSource, ScanJob


def test_scan_runs_without_holding_request_and_reuses_pending_job(environment, monkeypatch):
    import core.scanner as scanner
    client, root, library, _ = environment
    make_song(root / 'one.wav')
    entered, release = threading.Event(), threading.Event()
    original = scanner.hash_file
    def delayed(path):
        entered.set()
        assert release.wait(3)
        return original(path)
    monkeypatch.setattr(scanner, 'hash_file', delayed)
    response = client.post(f'/api/libraries/{library}/scans')
    assert response.status_code == 202
    job_id = response.json()['id']
    try:
        assert entered.wait(3)
        assert client.get('/health').status_code == 200
        assert client.post(f'/api/libraries/{library}/scans').json()['id'] == job_id
        progress = client.get(f'/api/scans/{job_id}').json()
        assert progress['status'] == 'running'
        assert progress['progress']['stage'] == 'reading'
        scoped = client.post('/api/tokens', json={'user_id': 'reader', 'library_ids': [library]}).json()
        headers = {'Authorization': f"Bearer {scoped['token']}"}
        assert client.get('/api/scans', headers=headers).status_code == 403
        assert client.post(f'/api/libraries/{library}/scans', headers=headers).status_code == 403
    finally:
        release.set()
    deadline = time.monotonic() + 3
    while time.monotonic() < deadline:
        job = client.get(f'/api/scans/{job_id}').json()
        if job['status'] not in {'queued', 'running'}:
            break
        time.sleep(.01)
    assert job['status'] == 'complete', job
    assert job['progress']['added'] == 1
    assert client.get('/api/libraries').json()[0]['last_successful_scan'] == job['finished_at']
    assert client.post('/api/catalog/query', json={}).json()['total'] == 1


def test_startup_marks_unfinished_jobs_interrupted(environment):
    client, _, library, app = environment
    with app.state.factory() as db:
        job = ScanJob(library_id=library, status='running', progress={'files_read': 120})
        db.add(job)
        db.commit()
        job_id = job.id
    recovered = ScanJobs(app.state.factory)
    recovered.start()
    try:
        with app.state.factory() as db:
            job = db.get(ScanJob, job_id)
            assert job.status == 'interrupted'
            assert job.progress['files_read'] == 120
            assert job.finished_at
        assert client.get(f'/api/scans/{job_id}').json()['failure'] == {'code': 'interrupted'}
    finally:
        recovered.stop()


def test_disabled_remote_sources_are_skipped_at_startup_and_when_due(environment, monkeypatch):
    _, _, local, app = environment
    with app.state.factory() as db:
        remote = Library(name='Synthetic remote', root='navidrome:synthetic', root_identity='synthetic')
        db.add(remote)
        db.flush()
        remote_id = remote.id
        db.add(RemoteSource(library_id=remote_id, kind='navidrome', url='https://source.invalid',
                            username='synthetic', credential='synthetic', enabled=False))
        db.commit()

    startup = ScanJobs(app.state.factory, scan_on_startup=True)
    submitted = []
    monkeypatch.setattr(startup, 'submit', lambda library_id, **_: submitted.append(library_id))
    startup.start()
    try:
        assert submitted == [local]
    finally:
        startup.stop()

    scheduler = ScanJobs(app.state.factory, interval_seconds=300)
    due = scheduler.started_at + timedelta(minutes=10)
    assert [job['library_id'] for job in scheduler.enqueue_due(due)] == [local]
    with app.state.factory() as db:
        assert db.query(ScanJob).filter_by(library_id=remote_id).count() == 0
        db.get(RemoteSource, remote_id).enabled = True
        db.commit()
    assert [job['library_id'] for job in scheduler.enqueue_due(due)] == [remote_id]
    assert scheduler.enqueue_due(due) == []


def test_library_last_successful_scan_ignores_partial_scoped_and_unproven_history(environment):
    client, root, library, app = environment
    make_song(root/'one.wav')
    legacy_folder = root.parent/'legacy'
    legacy_folder.mkdir()
    actual = client.post(f'/api/libraries/{library}/scan').json()['finished_at']
    with app.state.factory() as db:
        legacy_time = '2080-01-01T00:00:00+00:00'
        legacy_library = Library(name='Legacy', root=str(legacy_folder), root_identity='legacy', last_scan=legacy_time)
        db.add(legacy_library)
        db.flush()
        legacy = legacy_library.id
        db.get(Library, library).last_scan = '2080-01-02T00:00:00+00:00'
        db.add(ScanJob(library_id=legacy, status='complete', finished_at=legacy_time, progress={}))
        db.add(ScanJob(library_id=library, status='complete', finished_at='not-a-time',
                       progress={'status': 'complete', 'finished_at': 'not-a-time'}))
        for day, status, extras in [
            (2, 'partial', {}), (3, 'failed', {}), (4, 'complete', {'folder_path': 'Synthetic'}),
            (5, 'complete', {'recovery': 'apply'}), (6, 'complete', {'recovery': 'verify'}),
        ]:
            stamp = f'2080-01-{day:02}T00:00:00+00:00'
            db.add(ScanJob(library_id=library, status=status, finished_at=stamp,
                           progress={'status': status, 'finished_at': stamp, **extras}))
        db.commit()

    libraries = {row['id']: row for row in client.get('/api/libraries').json()}
    assert libraries[library]['last_successful_scan'] == actual
    assert libraries[library]['last_scan'] != actual
    assert libraries[legacy]['last_successful_scan'] is None
    scoped = client.post('/api/tokens', json={'user_id': 'scoped-reader', 'library_ids': [library]}).json()
    rows = client.get('/api/libraries', headers={'Authorization': f'Bearer {scoped["token"]}'}).json()
    assert [(row['id'], row['last_successful_scan'], row['path'], row['scan_report']) for row in rows] == [
        (library, actual, None, None)
    ]


def test_local_scan_unavailable_does_not_publish_exception_paths(environment, monkeypatch):
    import core.scanner as scanner
    client, root, library, _ = environment
    make_song(root / 'one.wav')
    original_identity = scanner.root_identity
    private = 'synthetic-local-path-that-must-not-leak'

    for error_type, expected in ((PermissionError, 'permission'), (FileNotFoundError, 'storage_unavailable')):
        def fail_inside_scan(path):
            if path == root:
                raise error_type(private)
            return original_identity(path)
        monkeypatch.setattr(scanner, 'root_identity', fail_inside_scan)
        start = client.post(f'/api/libraries/{library}/scans')
        assert start.status_code == 202
        route = '/api/scans/' + start.json()['id']
        for _ in range(150):
            response = client.get(route)
            job = response.json()
            if job['status'] not in {'queued', 'running'}:
                break
            time.sleep(.02)
        assert job['status'] == 'failed', job
        assert job['failure'] == {'code': expected}
        assert job['progress']['status'] == 'unavailable' and job['error'] is None
        assert private not in response.text and '__musiccore_scan_failure_v1' not in response.text


def test_terminal_failure_survives_late_progress(environment, monkeypatch):
    from core.scan_failures import ScanFailure, ScanFailureCode

    client, _, library, app = environment
    callbacks = []
    private = 'synthetic-raw-scan-failure'

    def failing_scan(factory, library_id, progress):
        callbacks.append(progress)
        progress({'stage': 'reading', 'files_seen': 1})
        progress({'stage': 'indexing', 'files_seen': 2})
        raise ScanFailure(ScanFailureCode.INVALID_FORMAT, private)

    monkeypatch.setattr(app.state.scans, 'scan_library', failing_scan)
    job_id = client.post(f'/api/libraries/{library}/scans').json()['id']
    route = '/api/scans/' + job_id
    for _ in range(150):
        response = client.get(route)
        final = response.json()
        if final['status'] not in {'queued', 'running'}:
            break
        time.sleep(.02)
    assert final['failure'] == {'code': 'invalid_format'}
    assert final['progress'] == {'stage': 'indexing', 'files_seen': 2}
    assert private not in response.text and '__musiccore_scan_failure_v1' not in response.text
    callbacks[0]({'stage': 'late'})
    assert client.get(route).json() == final


def test_manual_scan_retry_keeps_failure_scope_and_concurrent_child(environment, monkeypatch):
    from concurrent.futures import ThreadPoolExecutor
    from sqlalchemy import func, select
    from core.models import ScanJobRequest
    from core.scan_failures import ScanFailure, ScanFailureCode

    client, root, library, app = environment
    make_song(root / 'retry.wav')
    actual_scan = app.state.scans.scan_library
    failure_private = 'synthetic private provider reply'

    def fail(factory, library_id, progress):
        progress({'stage': 'indexing', 'files_seen': 1})
        raise ScanFailure(ScanFailureCode.INVALID_FORMAT, failure_private)

    def terminal(path):
        for _ in range(150):
            job = client.get(path).json()
            if job['status'] not in {'queued', 'running'}:
                return job
            time.sleep(.02)
        raise AssertionError('scan did not reach a terminal status')

    monkeypatch.setattr(app.state.scans, 'scan_library', fail)
    parent = client.post(f'/api/libraries/{library}/scans').json()['id']
    path = f'/api/scans/{parent}'
    failed = terminal(path)
    assert failed['status'] == 'failed'
    assert failed['operation'] == {'kind': 'full'}
    assert failed['retry'] == {'eligible': True}
    assert failed['progress'] == {'stage': 'indexing', 'files_seen': 1}
    assert failure_private not in str(failed)

    reader = client.post('/api/tokens', json={'user_id': 'retry-reader', 'library_ids': [library]}).json()['token']
    assert client.post(path + '/retry', headers={'Authorization': f'Bearer {reader}'}).status_code == 403
    for invalid in ({'folder_path': 'other'}, None, []):
        assert client.post(path + '/retry', content=json.dumps(invalid)).status_code == 422
    assert client.post('/api/scans/missing/retry').status_code == 404

    monkeypatch.setattr(app.state.scans, 'scan_library', actual_scan)
    barrier = threading.Barrier(4)

    def submit(_):
        barrier.wait(timeout=3)
        return client.post(path + '/retry', json={})

    with ThreadPoolExecutor(max_workers=4) as executor:
        responses = list(executor.map(submit, range(4)))
    assert all(response.status_code == 202 for response in responses)
    child_ids = {response.json()['id'] for response in responses}
    assert len(child_ids) == 1
    child = child_ids.pop()
    assert all(response.json()['retry_of'] == parent for response in responses)
    complete = terminal(f'/api/scans/{child}')
    assert complete['status'] == 'complete' and complete['progress']['added'] == 1
    assert complete['retry_of'] == parent and complete['operation'] == {'kind': 'full'}
    linked = client.get(path).json()
    assert linked.pop('retry') == {'eligible': False, 'reason': 'already_retried'}
    assert linked.pop('retry_job_id') == child
    failed.pop('retry')
    assert linked == failed
    restarted = ScanJobs(app.state.factory)
    restarted.start()
    try:
        assert restarted.retry(parent)['id'] == child
        with app.state.factory() as db:
            assert db.scalar(select(func.count()).select_from(ScanJobRequest).where(ScanJobRequest.retry_of == parent)) == 1
    finally:
        restarted.stop()


def test_manual_scan_retry_blocks_legacy_cross_runtime_scope_and_changed_source(environment):
    from core.models import ScanJobRequest
    from core.scan_retry import source_scope

    client, _, library, app = environment
    jobs = {}
    operations = {'legacy': None, 'folder': {'folder_path': 'Target'},
                  'apply': {'recovery': 'apply', 'verification_id': 'synthetic-proof'},
                  'changed': {}}
    with app.state.factory() as db:
        fingerprint, _, _ = source_scope(db, library)
        for name, operation in operations.items():
            job = ScanJob(library_id=library, status='failed', progress={'folder_path': 'Unproven'})
            db.add(job)
            db.flush()
            jobs[name] = job.id
            if operation is not None:
                db.add(ScanJobRequest(job_id=job.id, operation=operation, source_fingerprint=fingerprint))
        db.get(Library, library).root_identity = 'different-synthetic-identity'
        db.commit()
    expected = {'legacy': 'legacy_scope_unknown', 'folder': 'source_changed',
                'apply': 'root_verification_required', 'changed': 'source_changed'}
    for name, reason in expected.items():
        path = f'/api/scans/{jobs[name]}'
        assert client.get(path).json()['retry'] == {'eligible': False, 'reason': reason}
        assert client.post(path + '/retry').status_code == 409

    with app.state.factory() as db:
        fingerprint, _, _ = source_scope(db, library)
        db.get(ScanJobRequest, jobs['folder']).source_fingerprint = fingerprint
        db.commit()
    folder = f'/api/scans/{jobs["folder"]}'
    data = client.get(folder).json()
    assert data['operation'] == {'kind': 'folder', 'folder_path': 'Target'}
    assert data['retry'] == {'eligible': False, 'reason': 'operation_unsupported'}
    assert client.post(folder + '/retry').status_code == 409


def test_manual_scan_retry_worker_rechecks_changed_source(environment):
    from core.models import ScanJobRequest

    client, root, library, app = environment
    make_song(root / 'must-not-index.wav')
    other_worker = ScanJobs(app.state.factory)
    failed = other_worker.submit(library)
    with app.state.factory() as db:
        db.get(ScanJob, failed['id']).status = 'failed'
        db.commit()
    active = other_worker.submit(library)
    path = f"/api/scans/{failed['id']}/retry"
    assert client.post(path).status_code == 409
    with app.state.factory() as db:
        db.get(ScanJob, active['id']).status = 'complete'
        db.commit()

    # Build and persist a child while its source is unchanged, but leave it
    # unclaimed so this test can change the source before the worker runs.
    child = other_worker.retry(failed['id'])
    with app.state.factory() as db:
        db.get(Library, library).root_identity = 'changed-synthetic-source'
        db.commit()

    # Start just the worker, without the restart recovery that would mark a
    # genuinely pre-restart queued job interrupted before it can be claimed.
    other_worker.worker = threading.Thread(target=other_worker._work, daemon=True)
    other_worker.worker.start()
    try:
        child_path = f"/api/scans/{child['id']}"
        for _ in range(150):
            result = client.get(child_path).json()
            if result['status'] not in {'queued', 'running'}:
                break
            time.sleep(.02)
        assert result['status'] == 'failed'
        assert result['failure'] == {'code': 'source_changed'}
        assert result['retry'] == {'eligible': False, 'reason': 'source_changed'}
        assert client.post('/api/catalog/query', json={}).json()['total'] == 0
        with app.state.factory() as db:
            assert db.get(ScanJobRequest, child['id']).retry_of == failed['id']
    finally:
        other_worker.stop()
