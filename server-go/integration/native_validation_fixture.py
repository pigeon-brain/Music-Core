"""Original FastAPI HTTP validation/auth oracle using only synthetic settings."""
import hashlib
import json
import sys
import tempfile
from pathlib import Path
from unittest.mock import patch
from fastapi.testclient import TestClient
from sqlalchemy import create_engine
from sqlalchemy.pool import StaticPool

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))
from core.api import create_app
from core.models import Base
from core.settings import Settings

UUID = '12345678-1234-5678-abcd-1234567890ab'
owner = 'synthetic-validation-owner'
reader = 'synthetic-validation-reader'
routes = [('POST', '/api/tokens', 'tokens'),
          ('POST', '/api/playlists', 'playlists'),
          ('PUT', '/api/playlists/synthetic-list', 'playlists'),
          ('PATCH', '/api/assets/synthetic/preferences', 'preferences'),
          ('PATCH', '/api/browse/albums/'+UUID+'/preferences', 'preferences'),
          ('PUT', '/api/assets/synthetic/user-tags', 'tags'),
          ('POST', '/api/history', 'history'),
          ('POST', '/api/offline/history', 'offline')]
cases = []
with tempfile.TemporaryDirectory(prefix='musiccore-validation-oracle-') as tmp:
    with patch('core.models.create_engine', side_effect=lambda url, **kw: create_engine(url, poolclass=StaticPool, **kw)):
        app = create_app(Settings(database_url='sqlite:///:memory:', admin_token=owner,
            allowed_roots=[], artwork_cache_dir=tmp+'/artwork', transcode_cache_dir=tmp+'/transcodes', artwork_precache=False))
    with app.state.factory() as db:
        db.execute(Base.metadata.tables['api_tokens'].insert(), [dict(id='reader', user_id='reader',
            digest=hashlib.sha256(reader.encode()).hexdigest(), library_ids=[], revoked=False),
            dict(id='revoked', user_id='revoked', digest=hashlib.sha256(b'synthetic-validation-revoked').hexdigest(), library_ids=[], revoked=True)])
        db.commit()
    client = TestClient(app, raise_server_exceptions=False)
    def add(method, path, raw='', actor='owner', content='application/json'):
        auth = {'owner': owner, 'reader': reader, 'revoked': 'synthetic-validation-revoked', 'invalid': 'synthetic-invalid'}.get(actor)
        headers = {'Content-Type': content}
        if auth: headers['Authorization'] = 'Bearer '+auth
        response = client.request(method, path, content=raw.encode(), headers=headers)
        assert response.status_code in (400, 401, 403, 405, 422), (method, path, response.status_code)
        cases.append(dict(method=method, path=path, raw=raw, actor=actor, content=content,
            status=response.status_code, allow=response.headers.get('allow', '')))
    for method, path, kind in routes:
        # Exercise real HTTP ordering, not only the model validators already tested.
        for actor in ('owner', 'reader', 'invalid', 'revoked', 'absent'):
            for raw in ('{}', '{', ' ', 'null'):
                add(method, path, raw, actor)
        add(method, path, '{}', content='text/plain')
        add('DELETE' if method != 'DELETE' else 'PATCH', path, '{}', 'absent')
        if kind in ('tokens', 'playlists'):
            values = json.loads((ROOT/'server-go'/f'{kind}_input_fixture.json').read_text())
        elif kind == 'preferences':
            values = json.loads((ROOT/'server-go/preferences_input_fixture.json').read_text())['cases']
        else:
            values = [v for v in json.loads((ROOT/'server-go/user_data_input_fixture.json').read_text()) if v['kind'] == kind]
        # Common invalid model inputs; exotic wire encodings remain a separate gate.
        invalid = [v for v in values if not v['valid'] and 'raw_b64' not in v]
        for value in invalid[:20]:
            add(method, path, value.get('raw', json.dumps(value.get('input'), ensure_ascii=True)))
    for actor in ('owner', 'invalid', 'absent'):
        for query in ('', '?expected_version=bad', '?expected_version=1.5'):
            add('DELETE', '/api/playlists/synthetic-list'+query, actor=actor)
        add('PATCH', '/api/browse/albums/not-a-uuid/preferences', '{}', actor)
        add('PATCH', '/api/browse/albums/not-a-uuid/preferences', '{', actor)
        add('POST', '/api/tokens', '{"user_id":"bad","library_ids":[NaN]}', actor)
    add('GET', '/api/tokens', actor='absent')
    add('POST', '/api/playlists/synthetic-list/items', actor='absent')
    client.close()
    app.state.engine.dispose()
(ROOT/'server-go/native_validation_fixture.json').write_text(json.dumps(cases, ensure_ascii=True, indent=2)+'\n')
print(f'{len(cases)} original FastAPI HTTP validation/auth/method contracts')
