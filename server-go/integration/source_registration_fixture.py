"""Actual registration/auth routes and durable ScanJobs, synthetic SQLite/HTTP.

Run with PYTHONPATH=. and the repository .venv Python. No scanner worker starts.
The job-insert failure deliberately records Python's source-before-job commit gap.
Only IDs, dates and provider authentication salt are fixed; credentials are real
Fernet ciphertext but exported solely as a validated binding/password boolean.
"""
import ast
import hashlib
import json
import secrets
from dataclasses import dataclass
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from urllib.parse import parse_qsl

import httpx
from fastapi import Depends, FastAPI, Header, HTTPException, Request
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, select, text
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import sessionmaker
from sqlalchemy.pool import StaticPool

from core.jobs import ScanJobs, job_data
from core.models import ApiToken, Base, Library, RemoteSource, ScanJob
from core.remote_sources import RemoteSources, install_routes

LIBRARY = '11111111-2222-4333-8444-555555555555'
JOB = '22222222-3333-4444-8555-666666666666'
STAMP = '2026-10-06T00:00:00+00:00'
SECRET = 'synthetic-registration-core-secret'
PASSWORD = 'synthetic-password-密碼🔒'
URL = 'https://source.invalid/music'
USERNAME = 'synthetic-account'
ADMIN = 'synthetic-registration-admin'
READER = 'synthetic-registration-reader'
SALT = '0123456789abcdef01234567'


def actual_dependencies(app, factory):
    source = Path(__file__).resolve().parents[2] / 'core' / 'api.py'
    tree = ast.parse(source.read_text(encoding='utf-8'))
    create = next(node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name == 'create_app')
    principal = next(node for node in tree.body if isinstance(node, ast.ClassDef) and node.name == 'Principal')
    names = ['bad_value', 'conflict', 'session', 'auth', 'admin']
    functions = [node for node in create.body if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) and node.name in names]
    assert [node.name for node in functions] == names
    from fastapi.responses import JSONResponse
    environment = {'app': app, 'factory': factory,
                   'settings': SimpleNamespace(admin_token=ADMIN),
                   'access': SimpleNamespace(mode=lambda _: None),
                   'dataclass': dataclass, 'Depends': Depends, 'Header': Header,
                   'HTTPException': HTTPException, 'Request': Request,
                   'hashlib': hashlib, 'secrets': secrets, 'ApiToken': ApiToken,
                   'select': select, 'JSONResponse': JSONResponse, 'IntegrityError': IntegrityError}
    exec(compile(ast.Module(body=[principal, *functions], type_ignores=[]), 'core/api.py', 'exec'), environment)
    return environment, {'source': 'core/api.py', 'functions': names,
                         'function_lines': {node.name: node.lineno for node in functions}}


def snapshot(factory, sources, scans, password):
    with factory() as db:
        libraries = [{'id': row.id, 'name': row.name, 'root': row.root,
                      'root_identity': row.root_identity, 'status': row.status,
                      'last_scan': row.last_scan, 'scan_report': row.scan_report,
                      'catalog_revision': row.catalog_revision}
                     for row in db.scalars(select(Library).order_by(Library.id))]
        registered = []
        for row in db.scalars(select(RemoteSource).order_by(RemoteSource.library_id)):
            decoded = json.loads(sources.cipher.decrypt(row.credential.encode()))
            registered.append({'library_id': row.library_id, 'kind': row.kind,
                               'url': row.url, 'username': row.username,
                               'enabled': row.enabled, 'generation': row.generation,
                               'credential_valid': decoded == [row.library_id, password]})
        jobs = [job_data(row) for row in db.scalars(select(ScanJob).order_by(ScanJob.id))]
    return {'libraries': libraries, 'sources': registered, 'jobs': jobs, 'pending': scans.pending.qsize()}


def run_case(spec):
    engine = create_engine('sqlite://', connect_args={'check_same_thread': False}, poolclass=StaticPool)
    Base.metadata.create_all(engine)
    factory = sessionmaker(engine)
    sources = RemoteSources(factory, SECRET)
    scans = ScanJobs(factory)
    body = {'name': '  Synthetic library\u3000', 'url': ' HTTPS://SOURCE.invalid:443/music/// ',
            'username': '  ' + USERNAME + '\t', 'password': PASSWORD, **spec.get('body', {})}
    for key in spec.get('omit', []):
        del body[key]
    password = body.get('password', PASSWORD)
    calls = []
    submit_observed = []
    with factory() as db:
        db.add(ApiToken(id='synthetic-reader', user_id='reader',
                        digest=hashlib.sha256(READER.encode()).hexdigest(), library_ids=[], revoked=False))
        if spec.get('duplicate'):
            db.add(Library(id=LIBRARY, name='Existing synthetic library', root='navidrome:' + LIBRARY, root_identity=LIBRARY))
            db.flush()
            db.add(RemoteSource(library_id=LIBRARY, url=URL, username=USERNAME,
                                credential=sources.seal(LIBRARY, PASSWORD)))
        db.commit()
    if spec.get('submit_failure'):
        with engine.begin() as connection:
            connection.execute(text("CREATE TRIGGER reject_registration_job BEFORE INSERT ON scan_jobs BEGIN SELECT RAISE(ABORT, 'synthetic job insert failure'); END"))

    def provider(request):
        form = dict(parse_qsl(request.content.decode(), keep_blank_values=True))
        calls.append({'method': request.method, 'url': str(request.url),
                      'content_type': request.headers.get('content-type'), 'form': form,
                      'token_valid': form.get('t') == hashlib.md5((password + form.get('s', '')).encode()).hexdigest(),
                      'db': snapshot(factory, sources, scans, password)})
        mode = spec.get('provider', 'ok')
        target = 2 if mode.startswith('search-') else 1
        if len(calls) != target:
            mode = 'ok'
        mode = mode.removeprefix('search-')
        if mode == 'denied':
            return httpx.Response(200, json={'subsonic-response': {'status': 'failed', 'error': {'code': 40, 'message': 'synthetic-private-provider-detail'}}})
        if mode == 'http-error':
            return httpx.Response(503)
        if mode == 'redirect':
            return httpx.Response(302, headers={'location': 'https://other.invalid/'})
        if mode == 'timeout':
            raise httpx.ReadTimeout('synthetic-private-transport-detail', request=request)
        if mode == 'invalid-json':
            return httpx.Response(200, content=b'{')
        if mode == 'missing-root':
            return httpx.Response(200, json={})
        if mode == 'root-null':
            return httpx.Response(200, json={'subsonic-response': None})
        if mode == 'root-list':
            return httpx.Response(200, json={'subsonic-response': []})
        if mode == 'missing-status':
            return httpx.Response(200, json={'subsonic-response': {}})
        if mode == 'error-list':
            return httpx.Response(200, json={'subsonic-response': {'status': 'failed', 'error': []}})
        if mode == 'malformed-search-result':
            return httpx.Response(200, json={'subsonic-response': {'status': 'ok', 'searchResult3': 'malformed'}})
        return httpx.Response(200, json={'subsonic-response': {'status': 'ok', 'version': '1.16.1', 'searchResult3': {'song': []}}})

    sources.transport = httpx.MockTransport(provider)
    original_submit = scans.submit

    def submit(library_id):
        submit_observed.append(snapshot(factory, sources, scans, password))
        return original_submit(library_id)

    scans.submit = submit
    app = FastAPI(docs_url=None, redoc_url=None, openapi_url=None)
    environment, evidence = actual_dependencies(app, factory)
    install_routes(app, sources, environment['admin'], environment['session'], scans)
    actor = spec.get('actor', 'admin')
    authorization = {'admin': 'Bearer ' + ADMIN, 'reader': 'Bearer ' + READER,
                     'missing': None, 'bad-format': 'Basic synthetic', 'invalid': 'Bearer synthetic-invalid'}[actor]
    headers = {'Authorization': authorization} if authorization else {}
    error_class = None
    response_json = None
    try:
        with TestClient(app) as client:
            response = client.post('/api/sources/navidrome', json=body, headers=headers)
            status, response_json = response.status_code, response.json()
    except Exception as error:
        # Record class only: unexpected Python shape errors are not a safe HTTP detail.
        status, error_class = 500, type(error).__name__
    after = snapshot(factory, sources, scans, password)
    assert scans.worker is None and scans.scheduler is None
    result = {'name': spec['name'], 'body': body, 'actor': actor,
              'provider': spec.get('provider', 'ok'), 'duplicate': spec.get('duplicate', False),
              'submit_failure': spec.get('submit_failure', False), 'status': status,
              'json': response_json, 'error_class': error_class, 'provider_calls': calls,
              'after': after, 'submit_observed': submit_observed[0] if submit_observed else None}
    engine.dispose()
    return result, evidence


def generate():
    specs = [
        {'name': 'trim and canonicalize HTTPS'},
        {'name': 'HTTP explicitly allowed', 'body': {'url': 'http://SOURCE.invalid:80/music/', 'allow_http': True}},
        {'name': 'HTTP without allowance', 'body': {'url': 'http://source.invalid/music'}},
        {'name': 'canonical duplicate skips provider', 'duplicate': True},
        {'name': 'blank name', 'body': {'name': ' \t\u3000 '}},
        {'name': 'blank username', 'body': {'username': ' \t\u3000 '}},
        {'name': 'empty name validation', 'body': {'name': ''}},
        {'name': 'empty username validation', 'body': {'username': ''}},
        {'name': 'empty password', 'body': {'password': ''}},
        {'name': 'oversized password', 'body': {'password': 'a' * 4097}},
        {'name': 'maximum Unicode password', 'body': {'password': '密' * 4096}},
        {'name': 'missing name secret safe 422', 'omit': ['name']},
        {'name': 'missing password secret safe 422', 'omit': ['password']},
        {'name': 'unknown field secret safe 422', 'body': {'private_detail': 'synthetic-private-input-detail'}},
        {'name': 'wrong password type secret safe 422', 'body': {'password': ['synthetic-private-input-detail']}},
        {'name': 'invalid URL credentials', 'body': {'url': 'https://synthetic:password@source.invalid/music'}},
        {'name': 'invalid URL query', 'body': {'url': URL + '?synthetic=private'}},
        {'name': 'missing auth', 'actor': 'missing'},
        {'name': 'missing auth precedes body validation', 'actor': 'missing', 'omit': ['name']},
        {'name': 'bad authorization format', 'actor': 'bad-format'},
        {'name': 'invalid token', 'actor': 'invalid'},
        {'name': 'reader forbidden', 'actor': 'reader'},
        {'name': 'reader forbidden precedes body validation', 'actor': 'reader', 'omit': ['name']},
        {'name': 'ping denied', 'provider': 'denied'},
        {'name': 'search denied', 'provider': 'search-denied'},
        {'name': 'ping HTTP failure', 'provider': 'http-error'},
        {'name': 'search HTTP failure', 'provider': 'search-http-error'},
        {'name': 'provider redirect rejected', 'provider': 'redirect'},
        {'name': 'provider read timeout', 'provider': 'timeout'},
        {'name': 'ping invalid JSON', 'provider': 'invalid-json'},
        {'name': 'search invalid JSON', 'provider': 'search-invalid-json'},
        {'name': 'missing provider root', 'provider': 'missing-root'},
        {'name': 'null provider root', 'provider': 'root-null'},
        {'name': 'list provider root', 'provider': 'root-list'},
        {'name': 'missing provider status', 'provider': 'missing-status'},
        {'name': 'malformed provider error exposes Python class', 'provider': 'error-list'},
        {'name': 'search body shape is not inspected', 'provider': 'search-malformed-search-result'},
        {'name': 'job insert failure leaves committed source', 'submit_failure': True},
    ]
    defaults = [(ScanJob.__table__.c.id.default, ScanJob.__table__.c.id.default.arg),
                (ScanJob.__table__.c.created_at.default, ScanJob.__table__.c.created_at.default.arg)]
    ScanJob.__table__.c.id.default.arg = lambda _: JOB
    ScanJob.__table__.c.created_at.default.arg = lambda _: STAMP
    try:
        with patch('core.remote_sources.uid', return_value=LIBRARY), patch('core.providers.secrets.token_hex', return_value=SALT):
            cases, evidence = [], None
            for spec in specs:
                case, evidence = run_case(spec)
                cases.append(case)
    finally:
        for default, function in defaults:
            default.arg = function
    return {'source': ['core/remote_sources.py', 'core/providers.py', 'core/jobs.py', 'core/models.py'],
            'evidence': evidence, 'library_id': LIBRARY, 'secret': SECRET,
            'password': PASSWORD, 'username': USERNAME, 'url': URL, 'stamp': STAMP,
            'cases': cases,
            'observed_differences': [
                'Python commits library and source before ScanJobs.submit; failed job insert leaves both rows and no job.',
                'Registration checks search3 envelope status only, not searchResult3 contents.',
                'Malformed failed-envelope error list raises AttributeError; no handled HTTP detail.',
                'Registration gives each probe its own 15-second deadline and supplies no cancellation callback.'
            ]}


if __name__ == '__main__':
    fixture = generate()
    destination = Path(__file__).resolve().parents[1] / 'source_registration_fixture.json'
    destination.write_text(json.dumps(fixture, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
    print('Actual Python registration fixture:', len(fixture['cases']), 'cases;',
          sum(case['status'] == 201 for case in fixture['cases']), 'successes')
