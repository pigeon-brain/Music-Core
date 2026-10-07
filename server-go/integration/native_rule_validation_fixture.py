"""Original FastAPI rule-document HTTP error ordering; synthetic app without lifespan."""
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
with tempfile.TemporaryDirectory(prefix='musiccore-rule-validation-') as tmp:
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
        assert response.status_code in (401, 405, 422), (method, path, actor, response.status_code)
        cases.append(dict(method=method, path=path, raw=raw, actor=actor, status=response.status_code))

    for actor in ('owner', 'reader', 'invalid', 'revoked', 'absent'):
        for collection in ('/api/filter-presets/', '/api/mix/recipes/'):
            for ident in (IDENT, 'not-a-uuid'):
                for raw in ('{}', '{', ' ', 'null'):
                    add('PUT', collection + ident, raw, actor)
            add('POST', collection.rstrip('/'), '{}', actor)
            add('POST', collection + IDENT, '{}', actor)
        for raw in ('{}', '{', 'null'):
            add('DELETE', '/api/filter-presets/' + IDENT, raw, actor)
        for query in ('', '?expected_version=bad', '?expected_version=0', '?expected_version=1.5'):
            add('DELETE', '/api/mix/recipes/' + IDENT + query, actor=actor)
        for query in ('?limit=0', '?limit=101', '?offset=-1', '?offset=bad', '?q=' + 'x'*201):
            add('GET', '/api/filter-presets' + query, actor=actor)
        add('GET', '/api/filter-presets/not-a-uuid', actor=actor)
    client.close()
    app.state.engine.dispose()
(ROOT / 'native_rule_validation_fixture.json').write_text(json.dumps(cases, ensure_ascii=True, indent=2) + '\n')
print(len(cases), 'original rule-document HTTP status/auth contracts')
