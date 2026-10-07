"""Actual collection HTTP results over the existing synthetic source catalog."""
import json
from pathlib import Path
import runpy
from types import SimpleNamespace
from unittest.mock import patch

from fastapi import FastAPI, Header
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, delete
from sqlalchemy.engine import Engine
from sqlalchemy.orm import Session
from sqlalchemy.pool import StaticPool

from core.collections import install_collection_routes
from core.models import FileAsset

ROOT = Path(__file__).resolve().parents[1]
# Reuse the reference catalog without rewriting its frozen existing fixture.
with patch('sqlalchemy.create_engine', side_effect=lambda url, **kw: create_engine(url, poolclass=StaticPool, connect_args={'check_same_thread': False}, **kw)), patch.object(Path, 'write_text', return_value=0), patch.object(Session, 'close'), patch.object(Engine, 'dispose'):
    original = runpy.run_path(str(ROOT / 'integration/playback_sources_fixture.py'))
db, engine = original['db'], original['engine']
db.execute(delete(FileAsset).where(FileAsset.library_id == original['BULK']))
db.commit()
app = FastAPI()

def auth(authorization: str = Header(default='regular')):
    return SimpleNamespace(**original['actors'][authorization])

install_collection_routes(app, original['collections'], auth, lambda: db)
client = TestClient(app, raise_server_exceptions=False)
cases = []

def add(kind, ident, actor='regular', query=''):
    path = '/api/browse/collections/' + kind + '/' + ident + query
    response = client.get(path, headers={'Authorization': actor})
    assert response.status_code in (200, 404, 409, 422), (path, actor, response.status_code)
    cases.append(dict(path=path, actor=actor, status=response.status_code, body=response.json()))
    return response.json()

for actor in ('regular', 'narrow', 'empty', 'owner_name'):
    for kind, names in [('album', ('ALBUM', 'ALIAS', 'NUMBER_ALBUM')), ('playlist', ('STATIC', 'SMART', 'EMPTY', 'FOREIGN_PLAYLIST', 'BAD_REFS'))]:
        for name in names:
            ident = original[name]
            result = add(kind, ident, actor)
            if 'revision' in result:
                add(kind, ident, actor, '?offset=1&limit=1&expected_revision=' + result['revision'])
                add(kind, ident, actor, '?expected_revision=' + '0'*64)
for query in ('?offset=1.0', '?limit=1.0', '?offset=1_0', '?offset=-1', '?limit=0', '?limit=101',
              '?offset=bad', '?expected_revision=', '?expected_revision=bad', '?offset='+'9'*100):
    add('playlist', original['STATIC'], query=query)
client.close(); db.close(); engine.dispose()
(ROOT / 'collections_fixture.json').write_text(json.dumps(cases, ensure_ascii=True, indent=2) + '\n')
print(len(cases), 'original collection HTTP responses including full tracks, order and revision')
