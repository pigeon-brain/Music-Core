"""Python NavidromeAdapter and registry routes; synthetic transport/SQLite only."""
import base64
import gzip
import hashlib
import json
import time
import zlib
from pathlib import Path
from urllib.parse import parse_qs

import httpx
from fastapi import FastAPI
from fastapi.responses import JSONResponse
from fastapi.testclient import TestClient
from sqlalchemy import create_engine
from sqlalchemy.orm import sessionmaker
from sqlalchemy.pool import StaticPool

from core.models import Base, Library, RemoteSource
from core.providers import NavidromeAdapter
from core.remote_sources import RemoteSources, install_routes

USER, PASSWORD = 'synthetic-user-계정', 'synthetic-password-🔒'
OK = b'{"subsonic-response":{"status":"ok","version":"1.16.1","serverVersion":"synthetic"}}'
cases = []


def collect(name, raw=OK, status=200, encoding='', method='ping', go_detail=None):
    calls = []

    def respond(request):
        form = parse_qs(request.content.decode(), keep_blank_values=True)
        salt = form.get('s', [''])[0]
        calls.append({'path': request.url.path, 'method': request.method,
                      'query': str(request.url.query.decode()),
                      'form_keys': sorted(form),
                      'auth_valid': form.get('u') == [USER] and len(salt) == 24 and
                      form.get('t') == [hashlib.md5((PASSWORD + salt).encode()).hexdigest()],
                      'protocol_valid': all(form.get(k) == [v] for k, v in
                                            [('v', '1.16.1'), ('c', 'MusicCore'), ('f', 'json')])})
        headers = {'Content-Encoding': encoding} if encoding else {}
        if status == 302:
            headers['Location'] = 'https://synthetic-redirect.invalid/credential-sink'
        return httpx.Response(status, content=raw, headers=headers)

    result = {'name': name, 'raw_b64': base64.b64encode(raw).decode(), 'status': status,
              'encoding': encoding, 'method': method}
    adapter = NavidromeAdapter('https://synthetic.invalid/music', USER, PASSWORD, httpx.MockTransport(respond))
    parameters = {'query': '', 'songCount': 1, 'albumCount': 0, 'artistCount': 0} if method == 'search3' else None
    try:
        result['expected'] = adapter.call(method, parameters, deadline=time.monotonic() + 15)
    except Exception as error:
        result.update(error_type=type(error).__name__, detail=str(error))
    if go_detail:
        result['go_detail'] = go_detail
        if 'expected' in result:
            result['python_success'] = True
            del result['expected']
    result['calls'] = calls
    cases.append(result)


collect('ping ok')
collect('search read access', method='search3')
collect('permission code 40', b'{"subsonic-response":{"status":"failed","error":{"code":40}}}')
collect('failed no error', b'{"subsonic-response":{"status":"failed"}}')
collect('missing status', b'{"subsonic-response":{}}')
collect('untrusted string code', b'{"subsonic-response":{"status":"failed","error":{"code":"https://synthetic-secret.invalid/password","message":"synthetic-secret"}}}', go_detail='Navidrome API 오류 (unknown)')
collect('untrusted huge number code', b'{"subsonic-response":{"status":"failed","error":{"code":123456789012345678901234567890}}}', go_detail='Navidrome API 오류 (unknown)')
for value in ['null', '[]', '42', '"bad"', 'true']:
    collect('bad root ' + value, ('{"subsonic-response":' + value + '}').encode())
for value in ['null', '[]', '42', '"bad"', 'true']:
    collect('bad envelope ' + value, value.encode())
collect('missing envelope key', b'{}')
collect('malformed JSON', b'{')
collect('multiple JSON', OK + b'{}')
collect('invalid UTF8', b'{"subsonic-response":{"status":"ok","other":"\xff"}}')
collect('HTTP denied', status=403)
collect('HTTP server error', status=503)
collect('redirect rejected', status=302)
collect('gzip ok', gzip.compress(OK), encoding='gzip')
collect('deflate ok', zlib.compress(OK), encoding='deflate')
compressor = zlib.compressobj(wbits=-zlib.MAX_WBITS)
collect('raw deflate ok', compressor.compress(OK) + compressor.flush(), encoding='deflate')
collect('gzip malformed', b'not gzip', encoding='gzip')
collect('gzip decompressed limit', gzip.compress(OK + b' ' * (8 * 1024 * 1024)), encoding='gzip')
for encoding in ['utf-8-sig', 'utf-16', 'utf-16-le', 'utf-16-be', 'utf-32', 'utf-32-le', 'utf-32-be']:
    collect('encoding ' + encoding, OK.decode().encode(encoding))
collect('valid astral Unicode', '{"subsonic-response":{"status":"ok","other":"曲🎵"}}'.encode())
collect('escaped astral Unicode', br'{"subsonic-response":{"status":"ok","other":"\ud83c\udfb5"}}')
collect('duplicate last key wins', b'{"subsonic-response":{"status":"failed"},"subsonic-response":{"status":"ok"}}')
collect('unpaired escaped surrogate unsupported', br'{"subsonic-response":{"status":"ok","other":"\ud800"}}', go_detail='Navidrome 응답의 Unicode 형식을 지원하지 않습니다.')
collect('NaN extension unsupported', b'{"subsonic-response":{"status":"ok","other":NaN}}', go_detail='Navidrome 연결 실패 (JSONDecodeError)')
collect('failed error malformed', b'{"subsonic-response":{"status":"failed","error":[]}}', go_detail='Internal Server Error')


def routes():
    engine = create_engine('sqlite://', connect_args={'check_same_thread': False}, poolclass=StaticPool)
    Base.metadata.create_all(engine)
    factory = sessionmaker(engine)
    sources = RemoteSources(factory, 'synthetic-only-secret')
    calls, scanned, current = [], [], {'mode': 'ok'}

    def respond(request):
        method = request.url.path.split('/')[-1]
        form = parse_qs(request.content.decode(), keep_blank_values=True)
        calls.append({'method': method, 'read_parameters': {key: form[key] for key in
                       ['query', 'songCount', 'albumCount', 'artistCount'] if key in form}})
        denied = current['mode'] == 'deny-ping' or current['mode'] == 'deny-search' and method == 'search3.view'
        return httpx.Response(200, content=(b'{"subsonic-response":{"status":"failed","error":{"code":40}}}' if denied else OK))

    sources.transport = httpx.MockTransport(respond)
    app = FastAPI()

    @app.exception_handler(ValueError)
    async def bad_value(_, error):
        return JSONResponse(status_code=400, content={'detail': str(error)})

    def session():
        with factory() as db:
            yield db

    class Scans:
        def submit(self, library):
            scanned.append(library)
            return 'synthetic-job'

    install_routes(app, sources, lambda: None, session, Scans())
    records = []
    with TestClient(app) as client:
        for mode in ['deny-ping', 'deny-search', 'ok']:
            current['mode'] = mode
            calls.clear()
            scanned.clear()
            response = client.post('/api/sources/navidrome', json={'name': 'Synthetic', 'url': 'https://synthetic.invalid/music',
                                   'username': USER, 'password': PASSWORD})
            with factory() as db:
                records.append({'operation': 'add-' + mode, 'status': response.status_code,
                                'calls': list(calls), 'libraries': db.query(Library).count(),
                                'sources': db.query(RemoteSource).count(), 'scans': len(scanned)})
            if response.status_code == 201:
                library = response.json()['id']
        for enabled in [True, False]:
            calls.clear()
            response = client.put('/api/sources/' + library, json={'name': 'Synthetic update', 'enabled': enabled})
            records.append({'operation': 'update-enabled-' + str(enabled), 'status': response.status_code, 'calls': list(calls)})
    engine.dispose()
    return records


path = Path(__file__).resolve().parents[1] / 'source_registry_provider_fixture.json'
path.write_text(json.dumps({'cases': cases, 'routes': routes()}, ensure_ascii=True, separators=(',', ':')) + '\n', encoding='utf-8')
print(json.dumps({'cases': len(cases), 'routes': 5}))
