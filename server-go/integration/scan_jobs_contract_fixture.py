"""Actual ScanJobs and AST-extracted actual API routes, synthetic SQLite only.

Run from repository root with .venv Python and PYTHONPATH=.; no server starts.
Events control worker interleaving; fixed model defaults make output reproducible.
Scanner functions are deliberately injected synthetic reports, not scanner evidence.
"""
import ast
import hashlib
import json
import secrets
import tempfile
import threading
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from pathlib import Path
from types import SimpleNamespace
from uuid import UUID

from fastapi import Depends, FastAPI, Header, HTTPException, Request
from fastapi.testclient import TestClient
from sqlalchemy import select

import core.jobs as jobs_module
from core.jobs import ScanJobs, job_data
from core.models import ApiToken, Library, ScanJob, database
from core.settings import Settings

STAMP = '2026-01-02T12:00:00+00:00'
FINISH = '2026-01-02T12:01:00+00:00'
BASELINE = datetime.fromisoformat(STAMP)
LIBRARY = '10000000-0000-4000-8000-000000000001'
LIBRARY2 = '10000000-0000-4000-8000-000000000002'
PROGRESS = {'stage': 'reading', 'files_seen': 4, 'files_read': 2,
            'bytes_read': 8192, 'unchanged': 1, 'error_count': 1}


class Store:
    def __init__(self):
        self.directory = tempfile.TemporaryDirectory(prefix='music-core-scan-contract-')
        self.engine, self.factory = database('sqlite:///' + str(Path(self.directory.name) / 'core.db'))
        with self.factory() as db:
            for library_id in (LIBRARY, LIBRARY2):
                db.add(Library(id=library_id, name='Synthetic library', root='synthetic:' + library_id,
                               root_identity='synthetic-root', last_scan=None))
            db.commit()

    def close(self):
        self.engine.dispose()
        self.directory.cleanup()

    def read(self, job_id):
        with self.factory() as db:
            return job_data(db.get(ScanJob, job_id))

    def all(self):
        with self.factory() as db:
            return [job_data(item) for item in db.scalars(select(ScanJob).order_by(ScanJob.id))]


def wait(event):
    assert event.wait(10), 'controlled fixture event did not arrive'


def fixed_defaults():
    counter = iter(range(1, 10000))
    ScanJob.__table__.c.id.default.arg = lambda _: str(UUID(int=next(counter)))
    ScanJob.__table__.c.created_at.default.arg = lambda _: STAMP
    jobs_module.now = lambda: FINISH


def terminal_events(manager):
    saved = manager._save
    finished = threading.Event()

    def save(job_id, **values):
        saved(job_id, **values)
        if values.get('status') not in (None, 'queued', 'running'):
            finished.set()
    manager._save = save
    return finished


def report(status):
    value = {'started_at': STAMP, 'added': 2, 'updated': 1, 'moved': 0,
             'missing': 0, 'unchanged': 1, 'errors': [], 'status': status}
    if status == 'unavailable':
        value['message'] = 'Synthetic unavailable storage'
    else:
        value['finished_at'] = FINISH
        if status == 'partial':
            value['errors'] = [{'path': 'synthetic.flac', 'message': 'ValueError'}]
    return value


def worker_cases():
    cases = []
    for outcome in ('complete', 'partial', 'unavailable', 'ValueError', 'OSError',
                    'missing report status', 'stop at progress', 'stop after progress'):
        store = Store()
        manager = ScanJobs(store.factory)
        entered, release = threading.Event(), threading.Event()
        finished = terminal_events(manager)
        result = report(outcome if outcome in ('complete', 'partial', 'unavailable') else 'complete')

        def scanner(factory, library_id, progress=None):
            assert factory is store.factory and library_id == LIBRARY
            progress(PROGRESS)
            entered.set()
            wait(release)
            if outcome == 'stop at progress':
                progress({'stage': 'indexing'})
            if outcome == 'ValueError':
                raise ValueError('private synthetic connection details must never be exported')
            if outcome == 'OSError':
                raise OSError('private synthetic path must never be exported')
            if outcome == 'missing report status':
                return {'added': 0}
            return result

        manager.scan_library = scanner
        manager.start()
        queued = manager.submit(LIBRARY)
        wait(entered)
        running = store.read(queued['id'])
        repeated = manager.submit(LIBRARY)
        assert repeated == running
        stopper = None
        if outcome.startswith('stop '):
            stopper = threading.Thread(target=manager.stop)
            stopper.start()
            wait(manager.stopping)
        release.set()
        wait(finished)
        final = store.read(queued['id'])
        if stopper:
            stopper.join(timeout=10)
            assert not stopper.is_alive()
        else:
            manager.stop()
        assert not manager.worker.is_alive()
        next_owner = ScanJobs(store.factory)
        resubmitted = next_owner.submit(LIBRARY)
        next_owner.stop()
        assert resubmitted['id'] != final['id']
        cases.append({'name': outcome, 'queued': queued, 'running': running,
                      'duplicate_running': repeated, 'scanner_report': result,
                      'final': final, 'resubmission_after_finish': resubmitted,
                      'worker_stopped': True})
        store.close()

    store = Store()
    manager = ScanJobs(store.factory)
    first = manager.submit(LIBRARY)
    duplicate = manager.submit(LIBRARY)
    other = manager.submit(LIBRARY2)
    assert first == duplicate and manager.pending.qsize() == 2
    manager.stop()
    cases.append({'name': 'queued dedup and stop before worker starts', 'queued': first,
                  'duplicate_queued': duplicate, 'other_library': other,
                  'pending_before_stop': 2, 'after_stop': store.all()})
    # submit has no stopping guard: the next startup will recover this queued row.
    third_library = '10000000-0000-4000-8000-000000000003'
    with store.factory() as db:
        db.add(Library(id=third_library, name='Synthetic third library', root='synthetic:third',
                       root_identity='synthetic-root'))
        db.commit()
    post_stop = manager.submit(third_library)
    cases.append({'name': 'submit after stop has no guard', 'queued': post_stop})
    store.close()
    return cases


def restart_cases():
    store = Store()
    with store.factory() as db:
        for index, status in enumerate(('queued', 'running', 'complete', 'partial', 'failed', 'interrupted'), 1):
            db.add(ScanJob(id=str(UUID(int=100 + index)), library_id=LIBRARY, status=status,
                           created_at=STAMP, finished_at=None if index < 3 else STAMP,
                           progress={'stage': 'saved-' + status}, error=None if index < 3 else 'saved error'))
        db.commit()
    before = store.all()
    manager = ScanJobs(store.factory)
    manager.start()
    after = store.all()
    manager.stop()
    result = {'before': before, 'after': after, 'worker_stopped': not manager.worker.is_alive()}
    store.close()

    store = Store()
    manager = ScanJobs(store.factory, scan_on_startup=True)
    # Replace only thread creation, leaving actual start/recovery/submission code.
    class ControlledThread:
        def __init__(self, **kwargs):
            self.name = kwargs['name']
        def start(self):
            pass
        def join(self, timeout=None):
            pass
    original = jobs_module.threading.Thread
    try:
        jobs_module.threading.Thread = ControlledThread
        manager.start()
        result['startup_jobs'] = store.all()
        result['startup_pending'] = manager.pending.qsize()
        manager.stop()
    finally:
        jobs_module.threading.Thread = original
        store.close()
    return result


def due_cases():
    specs = [
        ('disabled', 0, False, STAMP, None, []),
        ('stopping', 300, True, FINISH, None, []),
        ('startup baseline before boundary', 300, False, '2026-01-02T12:04:59+00:00', None, []),
        ('startup baseline exact boundary', 300, False, '2026-01-02T12:05:00+00:00', None, []),
        ('future last scan', 300, False, '2026-01-02T12:05:00+00:00', '2026-01-02T13:00:00+00:00', []),
        ('offset last scan due', 300, False, '2026-01-02T12:05:00+00:00', '2026-01-02T20:59:59+09:00', []),
        ('queued suppresses', 300, False, '2026-01-02T13:00:00+00:00', None, [('queued', STAMP, None)]),
        ('running suppresses', 300, False, '2026-01-02T13:00:00+00:00', None, [('running', STAMP, None)]),
        ('failed attempt before boundary', 300, False, '2026-01-02T12:05:59+00:00', None, [('failed', STAMP, FINISH)]),
        ('failed attempt exact boundary', 300, False, '2026-01-02T12:06:00+00:00', None, [('failed', STAMP, FINISH)]),
        ('interrupted attempt exact boundary', 300, False, '2026-01-02T12:06:00+00:00', None, [('interrupted', STAMP, FINISH)]),
        ('finished time preferred to created time', 300, False, '2026-01-02T12:06:00+00:00', None,
         [('complete', '2026-01-02T14:00:00+00:00', FINISH)]),
        ('latest library last scan wins', 300, False, '2026-01-02T12:06:00+00:00', '2026-01-02T12:05:00+00:00', [('complete', STAMP, FINISH)]),
        ('future latest attempt', 300, False, '2026-01-02T12:06:00+00:00', None, [('failed', '2026-01-02T13:00:00+00:00', None)]),
        ('SQL max is lexical across offsets', 300, False, '2026-01-02T12:06:00+00:00', None,
         [('failed', '2026-01-02T12:04:00+00:00', None), ('complete', '2026-01-02T20:00:00+09:00', None)]),
        ('invalid last scan', 300, False, '2026-01-02T12:06:00+00:00', 'invalid', []),
        ('naive last scan', 300, False, '2026-01-02T12:06:00+00:00', '2026-01-02T12:00:00', []),
        ('naive supplied timestamp', 300, False, '2026-01-02T12:06:00', None, []),
    ]
    cases = []
    for name, interval, stopping, timestamp, last_scan, attempts in specs:
        store = Store()
        with store.factory() as db:
            db.delete(db.get(Library, LIBRARY2))
            db.get(Library, LIBRARY).last_scan = last_scan
            for index, (status, created, finished) in enumerate(attempts):
                db.add(ScanJob(id=str(UUID(int=200 + index)), library_id=LIBRARY, status=status,
                               created_at=created, finished_at=finished, progress={}, error=None))
            db.commit()
        initial = store.all()
        manager = ScanJobs(store.factory, interval_seconds=interval)
        manager.started_at = BASELINE
        if stopping:
            manager.stopping.set()
        try:
            value, error = manager.enqueue_due(datetime.fromisoformat(timestamp)), None
        except Exception as exception:
            value, error = None, type(exception).__name__
        cases.append({'name': name, 'interval_seconds': interval, 'stopping': stopping,
                      'started_at': STAMP, 'timestamp': timestamp, 'last_scan': last_scan,
                      'initial_jobs': initial, 'result': value, 'error_class': error,
                      'after_jobs': store.all()})
        manager.stop()
        store.close()
    return cases


def settings_cases():
    cases = []
    for interval, startup in [(0, False), (300, True), (604800, False), (-1, False),
                              (299, False), (604801, False), (True, False), (300.0, False),
                              (300, 1), (300, 'false')]:
        try:
            Settings(database_url='sqlite://', admin_token='synthetic',
                     scan_interval_seconds=interval, scan_on_startup=startup)
            error = None
        except Exception as exception:
            error = {'class': type(exception).__name__, 'message': str(exception)}
        cases.append({'interval_seconds': interval, 'scan_on_startup': startup, 'error': error})
    return cases


def api_cases():
    store = Store()
    manager = ScanJobs(store.factory)
    admin_token, reader_token = 'synthetic-admin-token', 'synthetic-reader-token'
    with store.factory() as db:
        db.add(ApiToken(id='synthetic-token', user_id='reader',
                        digest=hashlib.sha256(reader_token.encode()).hexdigest(),
                        library_ids=[LIBRARY], revoked=False))
        db.commit()
    app = FastAPI(docs_url=None, redoc_url=None, openapi_url=None)
    source = Path(__file__).resolve().parents[2] / 'core' / 'api.py'
    tree = ast.parse(source.read_text(encoding='utf-8'))
    create = next(node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name == 'create_app')
    principal = next(node for node in tree.body if isinstance(node, ast.ClassDef) and node.name == 'Principal')
    names = ['session', 'auth', 'admin', 'start_scan', 'scan_jobs', 'scan_job']
    functions = [node for node in create.body if isinstance(node, ast.FunctionDef) and node.name in names]
    assert [node.name for node in functions] == names
    environment = {'app': app, 'factory': store.factory, 'scans': manager,
                   'settings': SimpleNamespace(admin_token=admin_token),
                   'access': SimpleNamespace(mode=lambda _: None), 'dataclass': dataclass,
                   'Depends': Depends, 'Header': Header, 'HTTPException': HTTPException,
                   'Request': Request, 'hashlib': hashlib, 'secrets': secrets,
                   'ApiToken': ApiToken, 'Library': Library, 'ScanJob': ScanJob,
                   'select': select, 'job_data': job_data}
    # These are the real route/auth ASTs, retaining their actual decorators.
    exec(compile(ast.Module(body=[principal, *functions], type_ignores=[]), 'core/api.py', 'exec'), environment)
    evidence = {'source': 'core/api.py', 'functions': names,
                'function_lines': {node.name: node.lineno for node in functions}}
    cases = []
    targets = [('POST', '/api/libraries/' + LIBRARY + '/scans'),
               ('GET', '/api/scans'), ('GET', '/api/scans/missing')]
    with TestClient(app) as client:
        for label, headers in [('missing auth', {}), ('bad format', {'Authorization': 'Basic synthetic'}),
                               ('invalid token', {'Authorization': 'Bearer synthetic-invalid'}),
                               ('reader forbidden', {'Authorization': 'Bearer ' + reader_token})]:
            for method, url in targets:
                response = client.request(method, url, headers=headers)
                cases.append({'name': label + ' ' + method + ' ' + url, 'method': method,
                              'url': url, 'actor': label, 'status': response.status_code, 'json': response.json()})
        headers = {'Authorization': 'Bearer ' + admin_token}
        for label, method, url in [('library missing', 'POST', '/api/libraries/missing/scans'),
                                   ('job missing', 'GET', '/api/scans/missing'),
                                   ('async accepted', 'POST', '/api/libraries/' + LIBRARY + '/scans'),
                                   ('async queued duplicate accepted', 'POST', '/api/libraries/' + LIBRARY + '/scans')]:
            response = client.request(method, url, headers=headers)
            cases.append({'name': label, 'method': method, 'url': url, 'actor': 'admin',
                          'status': response.status_code, 'json': response.json()})
        submitted = cases[-1]['json']
        response = client.get('/api/scans/' + submitted['id'], headers=headers)
        cases.append({'name': 'job get', 'method': 'GET', 'url': '/api/scans/' + submitted['id'],
                      'actor': 'admin', 'status': response.status_code, 'json': response.json()})
        with store.factory() as db:
            db.query(ScanJob).delete()
            for index in range(55):
                db.add(ScanJob(id=str(UUID(int=1000 + index)), library_id=LIBRARY,
                               status='complete', created_at=(BASELINE + timedelta(seconds=index)).isoformat(),
                               finished_at=FINISH, progress={'added': index}, error=None))
            db.commit()
        response = client.get('/api/scans', headers=headers)
        cases.append({'name': 'list newest 50 of 55', 'method': 'GET', 'url': '/api/scans',
                      'actor': 'admin', 'status': response.status_code, 'json': response.json()})
    manager.stop()
    store.close()
    return {'evidence': evidence, 'cases': cases, 'list_seed_count': 55}


def generate():
    fixed_defaults()
    return {'source': ['core/jobs.py', 'core/models.py', 'core/api.py', 'core/settings.py'],
            'library_id': LIBRARY, 'second_library_id': LIBRARY2,
            'stamp': STAMP, 'finish': FINISH, 'progress': PROGRESS,
            'worker_cases': worker_cases(), 'restart': restart_cases(),
            'due_cases': due_cases(), 'settings_cases': settings_cases(), 'api': api_cases()}


if __name__ == '__main__':
    fixture = generate()
    target = Path(__file__).resolve().parents[1] / 'scan_jobs_contract_fixture.json'
    target.write_text(json.dumps(fixture, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
    print('Actual Python ScanJobs fixture:', len(fixture['worker_cases']), 'worker,',
          len(fixture['due_cases']), 'due,', len(fixture['api']['cases']), 'API cases')
