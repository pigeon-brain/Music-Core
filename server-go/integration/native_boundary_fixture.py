"""Original registered Core API boundaries, without private config or lifespan."""
import json
import hashlib
from pathlib import Path
import re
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
with tempfile.TemporaryDirectory(prefix='musiccore-boundary-') as tmp:
    with patch('core.models.create_engine', side_effect=lambda url, **kw: create_engine(url, poolclass=StaticPool, **kw)):
        app = create_app(Settings(database_url='sqlite:///:memory:', admin_token='synthetic-boundary-owner',
            allowed_roots=[], artwork_cache_dir=tmp+'/artwork', transcode_cache_dir=tmp+'/transcodes', artwork_precache=False))
    with app.state.factory() as db:
        db.execute(Base.metadata.tables['api_tokens'].insert(), dict(id='reader', user_id='reader',
            digest=hashlib.sha256(b'synthetic-boundary-reader').hexdigest(), library_ids=[], revoked=False))
        db.commit()
    client = TestClient(app, raise_server_exceptions=False)
    for route in json.loads((ROOT / 'api_routes_fixture.json').read_text()):
        if not route['path'].startswith('/api/'):
            continue
        path = re.sub(r'\{[^}]+\}', IDENT, route['path'])
        for method in route['methods']:
            for actor in ('absent', 'invalid'):
                headers = {'Content-Type': 'application/json'}
                if actor == 'invalid':
                    headers['Authorization'] = 'Bearer synthetic-boundary-invalid'
                raw = '{}' if method in ('POST', 'PUT', 'PATCH', 'DELETE') else ''
                response = client.request(method, path, content=raw.encode(), headers=headers)
                assert 400 <= response.status_code < 500, (method, path, response.status_code)
                cases.append(dict(method=method, path=path, raw=raw, actor=actor, status=response.status_code))
    targeted = [('POST', '/api/libraries'), ('PUT', '/api/sources/'+IDENT),
        ('PATCH', '/api/assets/'+IDENT+'/artwork-state'), ('POST', '/api/providers/navidrome/sync'),
        ('POST', '/api/playlist-files/preview'), ('POST', '/api/playlist-files/import'),
        ('POST', '/api/playlists/'+IDENT+'/export-m3u'), ('POST', '/api/source-playlists/list'),
        ('POST', '/api/source-playlists/preview'), ('POST', '/api/source-playlists/copy'),
        ('POST', '/api/source-playlists/links/'+IDENT), ('PUT', '/api/source-playlists/links/'+IDENT),
        ('POST', '/api/browse/artists/'+IDENT+'/info/search'), ('POST', '/api/browse/artists/'+IDENT+'/resolve/apply'),
        ('POST', '/api/browse/artists/'+IDENT+'/split'), ('PUT', '/api/assets/'+IDENT+'/artists'),
        ('DELETE', '/api/assets/'+IDENT+'/artist-evidence'), ('POST', '/api/offline/manifest'),
        ('POST', '/api/discovery/preview')]
    for method, path in targeted:
        for actor in ('owner', 'reader', 'invalid', 'absent'):
            for raw in ('{}', '{', 'null'):
                headers = {'Content-Type': 'application/json'}
                if actor != 'absent':
                    headers['Authorization'] = 'Bearer synthetic-boundary-' + actor
                response = client.request(method, path, content=raw.encode(), headers=headers)
                assert response.status_code in (401, 403, 422), (method, path, actor, raw, response.status_code)
                cases.append(dict(method=method, path=path, raw=raw, actor=actor, status=response.status_code))
    client.close()
    app.state.engine.dispose()
(ROOT / 'native_boundary_fixture.json').write_text(json.dumps(cases, indent=2) + '\n')
print(len(cases), 'original registered Core API auth boundaries')
