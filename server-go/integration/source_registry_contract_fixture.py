"""Actual source settings routes, synthetic in-memory DB and HTTP only."""
import json
from pathlib import Path

import httpx
from fastapi import FastAPI, HTTPException
from fastapi.responses import JSONResponse
from fastapi.testclient import TestClient
from sqlalchemy import create_engine
from sqlalchemy.orm import sessionmaker
from sqlalchemy.pool import StaticPool

from core.models import Base, Library, RemoteSource, ScanJob
from core.remote_sources import RemoteSources, install_routes


SECRET = 'synthetic-source-registry-secret'
LIBRARY = '11111111-2222-4333-8444-555555555555'
URL = 'https://source.invalid/music'
USERNAME = 'synthetic-account'
OLD_PASSWORD = 'synthetic-old-密碼'
NEW_PASSWORD = 'synthetic-new-🔒'


def generate():
    engine = create_engine('sqlite://', connect_args={'check_same_thread': False}, poolclass=StaticPool)
    Base.metadata.create_all(engine)
    factory = sessionmaker(engine)
    sources = RemoteSources(factory, SECRET)
    provider_mode = {'value': 'ok', 'count': 0}

    def provider(request):
        provider_mode['count'] += 1
        mode = provider_mode['value']
        if mode == 'denied':
            return httpx.Response(200, json={'subsonic-response': {'status': 'failed', 'error': {'code': 40}}})
        if mode == 'http-error':
            return httpx.Response(503)
        if mode == 'invalid-json':
            return httpx.Response(200, content=b'{')
        return httpx.Response(200, json={'subsonic-response': {'status': 'ok', 'version': '1.16.1'}})

    sources.transport = httpx.MockTransport(provider)
    app = FastAPI()

    def admin():
        return None

    def session():
        with factory() as db:
            yield db

    @app.exception_handler(ValueError)
    async def bad_value(_, error):
        return JSONResponse(status_code=400, content={'detail': str(error)})

    class NoScans:
        def submit(self, _):
            raise AssertionError('fixture never calls add route')

    install_routes(app, sources, admin, session, NoScans())
    initial = {'name': 'Synthetic source', 'enabled': True, 'generation': 3, 'credential': 'valid', 'scan': None}
    cases = []
    for name, body, changes, mode in [
        ('rename enabled source', {'name': '  renamed  ', 'enabled': True}, {}, 'ok'),
        ('disable source', {'name': 'disabled', 'enabled': False}, {}, 'ok'),
        ('null password preserves old credential', {'name': 'name', 'enabled': True, 'password': None}, {}, 'ok'),
        ('new password verified and stored', {'name': 'new', 'enabled': True, 'password': NEW_PASSWORD}, {}, 'ok'),
        ('new disabled password stored without connection', {'name': 'new', 'enabled': False, 'password': NEW_PASSWORD}, {}, 'denied'),
        ('re-enable disabled source', {'name': 'enabled', 'enabled': True}, {'enabled': False}, 'ok'),
        ('blank name', {'name': ' \t\u3000 ', 'enabled': True}, {}, 'ok'),
        ('queued scan rejects settings', {'name': 'name', 'enabled': True}, {'scan': 'queued'}, 'ok'),
        ('running scan rejects password change', {'name': 'name', 'enabled': False, 'password': NEW_PASSWORD}, {'scan': 'running'}, 'ok'),
        ('finished scan allows settings', {'name': 'name', 'enabled': True}, {'scan': 'complete'}, 'ok'),
        ('missing source', {'name': 'name', 'enabled': True}, {'missing': True}, 'ok'),
        ('connection denied rolls back', {'name': 'bad', 'enabled': True, 'password': NEW_PASSWORD}, {}, 'denied'),
        ('HTTP failure rolls back', {'name': 'bad', 'enabled': True}, {}, 'http-error'),
        ('invalid JSON rolls back', {'name': 'bad', 'enabled': True}, {}, 'invalid-json'),
        ('bad cipher re-enable fails', {'name': 'bad', 'enabled': True}, {'credential': 'bad'}, 'ok'),
        ('bad cipher disabled without decrypt', {'name': 'off', 'enabled': False}, {'credential': 'bad'}, 'ok'),
        ('new password repairs bad cipher', {'name': 'repair', 'enabled': True, 'password': NEW_PASSWORD}, {'credential': 'bad'}, 'ok'),
        ('empty password rejected', {'name': 'bad', 'enabled': False, 'password': ''}, {}, 'ok'),
        ('oversized password rejected', {'name': 'bad', 'enabled': False, 'password': 'a' * 4097}, {}, 'ok'),
        ('unknown field generic response', {'name': 'name', 'enabled': False, 'secret_echo': 'synthetic-secret'}, {}, 'ok'),
        ('missing name generic response', {'enabled': True, 'password': NEW_PASSWORD}, {}, 'ok'),
        ('missing enabled generic response', {'name': 'name', 'password': NEW_PASSWORD}, {}, 'ok'),
        ('invalid enabled generic response', {'name': 'name', 'enabled': 'invalid', 'password': NEW_PASSWORD}, {}, 'ok'),
    ]:
        value = {**initial, **changes}
        with factory() as db:
            db.query(ScanJob).delete()
            db.query(RemoteSource).delete()
            db.query(Library).delete()
            if not value.get('missing'):
                db.add(Library(id=LIBRARY, name=value['name'], root='navidrome:' + LIBRARY, root_identity=LIBRARY))
                db.flush()
                credential = sources.seal(LIBRARY, OLD_PASSWORD) if value['credential'] == 'valid' else 'synthetic-invalid-cipher'
                db.add(RemoteSource(library_id=LIBRARY, url=URL, username=USERNAME, credential=credential,
                                    enabled=value['enabled'], generation=value['generation']))
                if value['scan']:
                    db.add(ScanJob(id='synthetic-job', library_id=LIBRARY, status=value['scan']))
            db.commit()
        provider_mode.update(value=mode, count=0)
        with TestClient(app) as client:
            response = client.put('/api/sources/' + LIBRARY, json=body)
        with factory() as db:
            source = db.get(RemoteSource, LIBRARY)
            state = None
            if source:
                try:
                    password = json.loads(sources.cipher.decrypt(source.credential.encode()))[1]
                    password_kind = 'new' if password == NEW_PASSWORD else 'old' if password == OLD_PASSWORD else 'unexpected'
                except Exception:
                    password_kind = 'bad'
                state = {'name': db.get(Library, LIBRARY).name, 'enabled': source.enabled,
                         'generation': source.generation, 'password_kind': password_kind}
        cases.append({'name': name, 'body': body, 'initial': value, 'provider': mode, 'status': response.status_code,
                      'json': response.json(), 'provider_calls': provider_mode['count'], 'after': state})
    with factory() as db:
        db.query(ScanJob).delete()
        db.query(RemoteSource).delete()
        db.query(Library).delete()
        db.add(Library(id=LIBRARY, name='Synthetic source', root='navidrome:' + LIBRARY, root_identity=LIBRARY,
                       status='complete', last_scan='2026-10-06T00:00:00+00:00', scan_report={'status': 'complete', 'added': 2}))
        db.flush()
        db.add(RemoteSource(library_id=LIBRARY, url=URL, username=USERNAME, credential=sources.seal(LIBRARY, OLD_PASSWORD),
                            enabled=True, generation=3))
        db.commit()
    with TestClient(app) as client:
        listing = client.get('/api/sources').json()
    engine.dispose()
    return {'library_id': LIBRARY, 'secret': SECRET, 'url': URL, 'username': USERNAME,
            'old_password': OLD_PASSWORD, 'new_password': NEW_PASSWORD,
            'sealed_old_password': sources.seal(LIBRARY, OLD_PASSWORD), 'cases': cases, 'listing': listing}


if __name__ == '__main__':
    result = generate()
    destination = Path(__file__).resolve().parents[1] / 'source_registry_contract_fixture.json'
    destination.write_text(json.dumps(result, ensure_ascii=False, separators=(',', ':')) + '\n', encoding='utf-8')
    print('Actual Python source settings cases:', len(result['cases']))
