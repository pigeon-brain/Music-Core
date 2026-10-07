"""Original mapping/durable playlist HTTP contracts without lifespan or private config."""
import hashlib
import json
from pathlib import Path
import tempfile
from unittest.mock import patch

from fastapi.testclient import TestClient
from sqlalchemy import create_engine
from sqlalchemy.pool import StaticPool

from core.api import create_app
from core.models import Base
from core.settings import Settings

ROOT = Path(__file__).resolve().parents[1]
IDENT = '12345678-1234-5678-abcd-1234567890ab'
cases = []
with tempfile.TemporaryDirectory(prefix='musiccore-library-validation-') as tmp:
    with patch('core.models.create_engine', side_effect=lambda url, **kw: create_engine(url, poolclass=StaticPool, **kw)):
        app = create_app(Settings(database_url='sqlite:///:memory:', admin_token='synthetic-validation-owner',
            allowed_roots=[], artwork_cache_dir=tmp+'/artwork', transcode_cache_dir=tmp+'/transcodes', artwork_precache=False))
    with app.state.factory() as db:
        db.execute(Base.metadata.tables['api_tokens'].insert(), [dict(id=user, user_id=user,
            digest=hashlib.sha256(('synthetic-validation-' + user).encode()).hexdigest(), library_ids=[], revoked=user == 'revoked')
            for user in ('reader', 'revoked')])
        db.commit()
    client = TestClient(app, raise_server_exceptions=False)

    def add(method, path, raw='', actor='owner'):
        headers = {'Content-Type': 'application/json'}
        if actor != 'absent':
            headers['Authorization'] = 'Bearer synthetic-validation-' + actor
        response = client.request(method, path, content=raw.encode(), headers=headers)
        assert response.status_code in (401, 403, 404, 405, 422), (method, path, actor, response.status_code)
        cases.append(dict(method=method, path=path, raw=raw, actor=actor, status=response.status_code))

    for actor in ('owner', 'reader', 'invalid', 'revoked', 'absent'):
        for raw in ('', '{}', '{', ' ', 'null', '[]', '{"instance":"","external_id":"x","asset_id":"x"}',
                    '{"instance":"x","external_id":"x","asset_id":"missing"}'):
            add('POST', '/api/provider-mappings', raw, actor)
        add('GET', '/api/provider-mappings', actor=actor)
        add('POST', '/api/assets/' + IDENT + '/provenance', '{}', actor)
        add('GET', '/api/assets/' + IDENT + '/provenance', actor=actor)
        for ident in (IDENT, 'not-a-uuid'):
            path = '/api/offline/playlists/' + ident + '/commit'
            for raw in ('', '{}', '{', ' ', 'null', '[]',
                        json.dumps(dict(operation_id=IDENT, user_id='reader', expected_version=0, name='   '))):
                add('POST', path, raw, actor)
            add('GET', path, actor=actor)
        # A valid document with an invalid path isolates UUID validation after auth.
        add('POST', '/api/offline/playlists/not-a-uuid/commit', json.dumps(dict(
            operation_id=IDENT, user_id='reader', expected_version=0, name='Synthetic draft')), actor)
        for provider in ('musicbee', 'navidrome'):
            path = '/api/imports/' + provider + '/preview'
            for raw in ('', '{}', '{', ' ', 'null', '[]'):
                add('POST', path, raw, actor)
            add('GET', path, actor=actor)
        for ident in (IDENT, 'not-a-uuid'):
            path = '/api/imports/' + ident
            for query in ('?offset=-1', '?offset=bad', '?show=invalid'):
                add('GET', path + query, actor=actor)
            for raw in ('{}', '{', 'null'):
                add('POST', path + '/apply', raw, actor)
            add('GET', path + '/apply', actor=actor)
            add('POST', path, '{}', actor)
        add('POST', '/api/imports/not-a-uuid/apply', json.dumps(dict(revision='0'*64)), actor)
        add('POST', '/api/import-options', '{}', actor)
        add('POST', '/api/imports/status', '{}', actor)
    client.close()
    app.state.engine.dispose()
(ROOT / 'native_library_validation_fixture.json').write_text(json.dumps(cases, ensure_ascii=True, indent=2) + '\n')
print(len(cases), 'original library-document HTTP status/auth contracts')
